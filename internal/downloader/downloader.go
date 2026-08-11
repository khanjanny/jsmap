package downloader

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"jsmap/internal/extractor"
	"jsmap/internal/fetcher"
	"jsmap/internal/resolver"
)

// Config holds options for the download session.
type Config struct {
	Client      *http.Client
	OutputDir   string
	Concurrency int
	RecurseJS   bool
	Verbose     bool
}

// Session manages state across one extraction run.
type Session struct {
	cfg    Config
	mu     sync.Mutex
	seen   map[string]bool

	// Set during Run()
	client    *http.Client
	workCh    chan downloadTask
	taskWg    sync.WaitGroup // tracks in-flight + queued tasks
	workersWg sync.WaitGroup // tracks running worker goroutines
}

// NewSession creates a new download session.
func NewSession(cfg Config) *Session {
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 8
	}
	return &Session{
		cfg:  cfg,
		seen: make(map[string]bool),
	}
}

// Run starts the extraction from a seed URL.
func (s *Session) Run(seedURL string) error {
	if err := os.MkdirAll(s.cfg.OutputDir, 0755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	s.client = s.cfg.Client

	var jsURLs []string

	// If the seed URL is a .map file, handle it directly
	if resolver.IsMap(seedURL) {
		log.Printf("[*] Seed URL is a source map, downloading directly: %s", seedURL)
		s.startWorkers()
		s.enqueue(downloadTask{url: seedURL, kind: "map", referrer: seedURL})
		s.drainAndClose()
		s.printSummary()
		return nil
	}

	// If the seed URL itself is a JS file, download it directly.
	if resolver.IsJS(seedURL) {
		log.Printf("[*] Seed URL is a JS file, downloading directly: %s", seedURL)
		jsURLs = append(jsURLs, seedURL)
	} else {
		log.Printf("[*] Fetching seed page: %s", seedURL)
		htmlBody, err := fetcher.FetchBody(s.client, seedURL)
		if err != nil {
			return fmt.Errorf("fetch seed page: %w", err)
		}

		scriptSrcs := fetcher.ExtractScriptSrcs(htmlBody)
		log.Printf("[+] Found %d <script> tags in HTML", len(scriptSrcs))

		for _, src := range scriptSrcs {
			resolved, err := resolver.ResolveURL(seedURL, src)
			if err != nil {
				log.Printf("[!] Skipping unparseable src %q: %v", src, err)
				continue
			}
			if resolver.IsJS(resolved) {
				jsURLs = append(jsURLs, resolved)
			}
		}
		log.Printf("[+] %d are JS files", len(jsURLs))
	}

	s.startWorkers()

	for _, js := range jsURLs {
		s.enqueue(downloadTask{url: js, kind: "js", referrer: seedURL})
	}

	s.drainAndClose()
	s.printSummary()
	return nil
}

// printSummary logs a count of files saved.
func (s *Session) printSummary() {
	fileCount := 0
	filepath.Walk(s.cfg.OutputDir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			fileCount++
		}
		return nil
	})
	log.Printf("[✓] Done — %d files saved to %s", fileCount, s.cfg.OutputDir)
}

// startWorkers spins up the worker pool.
func (s *Session) startWorkers() {
	s.workCh = make(chan downloadTask, 4096)
	for i := 0; i < s.cfg.Concurrency; i++ {
		s.workersWg.Add(1)
		go func() {
			defer s.workersWg.Done()
			for t := range s.workCh {
				s.processTask(t)
				s.taskWg.Done()
			}
		}()
	}
}

// drainAndClose waits for all queued work to finish, closes the channel,
// and waits for workers to exit.
func (s *Session) drainAndClose() {
	s.taskWg.Wait()
	close(s.workCh)
	s.workersWg.Wait()
}

type downloadTask struct {
	url      string
	kind     string // "js", "map", "source"
	referrer string
}

func (s *Session) normKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Fragment = ""
	return u.String()
}

// enqueue adds a task. wg.Add(1) before sending guarantees the drain goroutine
// will not close the channel prematurely.
func (s *Session) enqueue(t downloadTask) bool {
	key := s.normKey(t.url)
	s.mu.Lock()
	if s.seen[key] {
		s.mu.Unlock()
		return false
	}
	s.seen[key] = true
	s.mu.Unlock()

	s.taskWg.Add(1)
	s.workCh <- t
	return true
}

// processTask downloads and handles one URL.
func (s *Session) processTask(t downloadTask) {
	if s.cfg.Verbose {
		log.Printf("  [↓] %s  (%s)", t.url, t.kind)
	}

	body, err := fetcher.FetchBody(s.client, t.url)
	if err != nil {
		log.Printf("[!] Failed to download %s: %v", t.url, err)
		return
	}

	s.saveFile(t.url, t.kind, body)

	switch t.kind {
	case "js":
		s.handleJS(t.url, body)
	case "map":
		s.handleMap(t.url, body)
	}
}

// saveFile writes body to the output tree.  Structure:
//
//	output/
//	├── js/<domain>/<path>        — downloaded JS bundles
//	├── maps/<domain>/<path>      — downloaded source maps
//	└── sources/<normalised-path> — extracted original sources
//	    └── _placeholders/...     — sources referenced but without content
func (s *Session) saveFile(rawURL, kind string, body []byte) string {
	var relDir string
	var fileName string

	switch kind {
	case "js":
		relDir = filepath.Join("js", resolver.DomainPath(rawURL))
		fileName = cleanFileName(rawURL)
		if fileName == "" || !strings.Contains(fileName, ".") {
			fileName = "index.js"
		}

	case "map":
		relDir = filepath.Join("maps", resolver.DomainPath(rawURL))
		fileName = cleanFileName(rawURL)
		if fileName == "" || !strings.Contains(fileName, ".") {
			fileName = "source.map"
		}

	case "source":
		// rawURL is either a normalised virtual path or a full http URL.
		// Convert http URLs to their domain+path form; virtual paths stay as-is.
		var norm string
		if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
			norm = resolver.DomainPath(rawURL) + "/" + cleanFileName(rawURL)
		} else {
			norm = rawURL
		}
		// If the body is a placeholder (starts with /* Source:), nest under _placeholders
		if len(body) >= 10 && string(body[:10]) == "/* Source:" {
			relDir = filepath.Join("sources", "_placeholders", filepath.Dir(norm))
		} else {
			relDir = filepath.Join("sources", filepath.Dir(norm))
		}
		fileName = filepath.Base(norm)
		if fileName == "" || fileName == "." {
			fileName = "source"
		}

	default:
		relDir = resolver.DomainPath(rawURL)
		fileName = cleanFileName(rawURL)
	}

	fullDir := filepath.Join(s.cfg.OutputDir, filepath.FromSlash(relDir))
	os.MkdirAll(fullDir, 0755)

	fullPath := uniquePath(filepath.Join(fullDir, fileName))
	if err := os.WriteFile(fullPath, body, 0644); err != nil {
		log.Printf("[!] Failed to write %s: %v", fullPath, err)
	}
	return fullPath
}

// cleanFileName strips query and fragment from a URL and returns the base name.
func cleanFileName(rawURL string) string {
	clean := rawURL
	if idx := strings.Index(clean, "?"); idx >= 0 {
		clean = clean[:idx]
	}
	if idx := strings.Index(clean, "#"); idx >= 0 {
		clean = clean[:idx]
	}
	return filepath.Base(clean)
}

// handleJS scans a JS file for source mapping URLs, imports, and webpack chunks.
func (s *Session) handleJS(jsURL string, body []byte) {
	mapRef, inline := extractor.FindSourceMappingURL(body)
	hasExplicitMap := mapRef != ""

	if hasExplicitMap {
		if inline {
			mapBody, err := extractor.DecodeInlineMap(mapRef)
			if err != nil {
				log.Printf("[!] Failed to decode inline map in %s: %v", jsURL, err)
			} else {
				mapURL := strings.TrimSuffix(jsURL, "?") + ".map"
				s.saveFile(mapURL, "map", mapBody)
				s.handleMap(jsURL, mapBody)
			}
		} else {
			resolved, err := resolver.ResolveURL(jsURL, mapRef)
			if err != nil {
				log.Printf("[!] Cannot resolve map ref %q: %v", mapRef, err)
			} else {
				s.enqueue(downloadTask{url: resolved, kind: "map", referrer: jsURL})
			}
		}
	} else {
		conventional := jsURL + ".map"
		if s.cfg.Verbose {
			log.Printf("  [?] No sourceMappingURL in %s, trying %s", jsURL, conventional)
		}
		s.enqueue(downloadTask{url: conventional, kind: "map", referrer: jsURL})
	}

	// Discover webpack chunks from runtime code
	s.discoverWebpackChunks(jsURL, body)

	if s.cfg.RecurseJS {
		for _, imp := range extractor.ExtractJSImports(body) {
			// Skip import specifiers that are clearly not real URLs/paths
			if !isPlausibleImport(imp) {
				continue
			}
			resolved, err := resolver.ResolveURL(jsURL, imp)
			if err != nil {
				continue
			}
			s.enqueue(downloadTask{url: resolved, kind: "js", referrer: jsURL})
		}
	}
}

// webpackChunkFnRe finds the chunk filename template expression.
// Matches both forms (variable name may be minified):
//   Verbose:  n.u = (e) => { return "js/" + e + ".caf9.js"; }
//   Minified: n.u = e => "js/" + e + ".caf9.js"
var webpackChunkFnRe = regexp.MustCompile(`\.u\s*=\s*(?:\(?\w+\)?\s*=>\s*\{?\s*(?:return\s+)?)([^}]+)`)

// quotedStringRe extracts all quoted strings from a chunk of code.
var quotedStringRe = regexp.MustCompile(`"([^"]+)"`)

// webpackInstalledChunksRe matches installedChunks = { 255: 0, ... }
var webpackInstalledChunksRe = regexp.MustCompile(`installedChunks\s*=\s*\{([^}]+)\}`)

// discoverWebpackChunks extracts the chunk filename template and installed
// chunk IDs from webpack runtime code, then enqueues chunk JS files for
// download (which will in turn have their source maps extracted).
func (s *Session) discoverWebpackChunks(jsURL string, body []byte) {
	// Short-circuit if there's no chunk loading function (__webpack_require__.e).
	// Without it, webpack can't load chunks — this is a single-bundle build.
	if !bytes.Contains(body, []byte(".e=")) {
		if s.cfg.Verbose {
			log.Printf("  [@] Webpack: no chunk loader (.e) — single bundle, skipping chunk discovery")
		}
		return
	}

	// 1. Find the chunk filename expression.
	//    Minified: e=>"js/"+e+".caf9.js"
	//    Verbose:  (e)=>{return "js/"+e+".caf9.js"}
	match := webpackChunkFnRe.FindSubmatch(body)
	if match == nil {
		return
	}
	expr := string(match[1])

	// 2. Extract all quoted strings.
	//    "js/"  ".caf9.js"    (minified)
	//    "js/"  "."  "caf9"  ".js"  (verbose)
	quoted := quotedStringRe.FindAllStringSubmatch(expr, -1)
	if len(quoted) < 2 {
		return
	}
	prefix := quoted[0][1] // "js/"

	// Find the content hash — either a standalone hex string like "caf9"
	// or embedded in a combined string like ".caf9.js"
	hash := ""
	for i := len(quoted) - 1; i >= 0; i-- {
		s := quoted[i][1]
		if len(s) >= 4 && isHex(s) {
			hash = s
			break
		}
		// Check if it's a combined string like ".caf9.js" or ".caf9"
		if h := extractHexFromTemplate(s); h != "" {
			hash = h
			break
		}
	}
	if hash == "" {
		return
	}

	// 3. Find installed chunk IDs
	chunkIDs := []string{"255"}
	instMatch := webpackInstalledChunksRe.FindSubmatch(body)
	if instMatch != nil {
		ids := extractor.ExtractChunkIDs(string(instMatch[1]))
		if len(ids) > 0 {
			chunkIDs = ids
		}
	}

	// 4. Also try 0..31 to catch lazy chunks
	seen := map[string]bool{}
	for _, id := range chunkIDs {
		seen[id] = true
	}
	for i := 0; i <= 31; i++ {
		id := fmt.Sprintf("%d", i)
		if !seen[id] {
			seen[id] = true
			chunkIDs = append(chunkIDs, id)
		}
	}

	// Build base URL: webpack chunks are relative to publicPath + origin.
	// Extract publicPath from __webpack_require__.p = "..."
	publicPath := extractPublicPath(body)
	// Derive origin from jsURL (scheme + host)
	idx := strings.Index(jsURL[8:], "/") // find first / after https://
	if idx < 0 {
		idx = len(jsURL[8:])
	}
	origin := jsURL[:8+idx]
	baseURL := origin + publicPath

	if s.cfg.Verbose {
		log.Printf("  [@] Webpack chunks: %s{id}.%s.js (trying %d IDs)", prefix, hash, len(chunkIDs))
	}

	for _, id := range chunkIDs {
		chunkFile := prefix + id + "." + hash + ".js"
		chunkURL, err := resolver.ResolveURL(baseURL, chunkFile)
		if err != nil {
			continue
		}
		s.enqueue(downloadTask{url: chunkURL, kind: "js", referrer: jsURL})
	}
}

// extractPublicPath extracts the webpack public path from runtime code.
// Matches: __webpack_require__.p = "/"  or  __webpack_require__.p = "https://..."
func extractPublicPath(body []byte) string {
	re := regexp.MustCompile(`__webpack_require__\.p\s*=\s*"([^"]*)"`)
	m := re.FindSubmatch(body)
	if m != nil {
		return string(m[1])
	}
	// Also try minified: n.p = "/" or r.p = "/"
	re2 := regexp.MustCompile(`\.p\s*=\s*"([^"]*)"`)
	m2 := re2.FindSubmatch(body)
	if m2 != nil && len(m2[1]) <= 200 {
		return string(m2[1])
	}
	return "/"
}

// isHex returns true if s consists only of hex digits.
func isHex(s string) bool {
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// extractHexFromTemplate extracts a hex content hash from a combined template
// string like ".caf9.js" or ".a1b2c3d4" → returns "caf9" or "a1b2c3d4".
func extractHexFromTemplate(s string) string {
	// Strip leading dot and trailing .js or .css etc
	s = strings.TrimPrefix(s, ".")
	if idx := strings.LastIndex(s, "."); idx >= 0 {
		s = s[:idx]
	}
	if len(s) >= 4 && isHex(s) {
		return s
	}
	return ""
}

// handleMap parses a .map file and saves/enqueues its source contents.
func (s *Session) handleMap(mapURL string, body []byte) {
	sm, err := extractor.ParseMap(body)
	if err != nil {
		log.Printf("[!] Failed to parse map %s: %v", mapURL, err)
		return
	}

	for i, src := range sm.Sources {
		// Embedded content takes priority
		if i < len(sm.SourcesContent) && sm.SourcesContent[i] != "" {
			fullURL := resolver.BaseForSource(mapURL, src)
			s.saveFile(fullURL, "source", []byte(sm.SourcesContent[i]))
			continue
		}

		fullURL := resolver.BaseForSource(mapURL, src)

		// Virtual protocol (webpack://, file://) without sourcesContent —
		// save a placeholder so the source is still represented on disk.
		if !resolver.IsDownloadable(fullURL) {
			placeholder := fmt.Sprintf("/* Source: %s */\n// This file was referenced in the source map but no content was embedded.\n", src)
			s.saveFile(fullURL, "source", []byte(placeholder))
			if s.cfg.Verbose {
				log.Printf("  [·] Placeholder for virtual source: %s", fullURL)
			}
			continue
		}

		s.enqueue(downloadTask{url: fullURL, kind: "source", referrer: mapURL})
	}
}

// isPlausibleImport returns true if the import specifier looks like a real
// module path, not a minified-code artifact (backtick templates, URLs with
// encoded chars, etc.).
func isPlausibleImport(spec string) bool {
	if len(spec) > 200 {
		return false
	}
	// Skip specs with encoded characters (%xx)
	if strings.Contains(spec, "%") {
		return false
	}
	// Skip specs with backticks
	if strings.Contains(spec, "`") {
		return false
	}
	// Skip specs that look like code fragments
	if strings.Contains(spec, "return") || strings.Contains(spec, "function") {
		return false
	}
	return true
}

// uniquePath returns a non-existing path by appending a counter if needed.
func uniquePath(p string) string {
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 1; i < 10000; i++ {
		candidate := fmt.Sprintf("%s_%d%s", base, i, ext)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return p
}
