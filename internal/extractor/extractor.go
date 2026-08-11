package extractor

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

// SourceMap represents the relevant fields of a v3 source map.
type SourceMap struct {
	Version        int      `json:"version"`
	Sources        []string `json:"sources"`
	SourcesContent []string `json:"sourcesContent"`
	File           string   `json:"file"`
}

// sourceMappingRegex matches both forms:
//
//	//# sourceMappingURL=foo.js.map
//	//@ sourceMappingURL=foo.js.map
var sourceMappingRegex = regexp.MustCompile(`(?m)^//[#@]\s*sourceMappingURL\s*=\s*(.+?)\s*$`)

// importRegex matches ES module static imports (for recursive JS discovery).
//
//	import ... from 'url'
//	import 'url'
var importRegex = regexp.MustCompile(`(?:import\s*(?:[^;]*?\s+from\s*)?['"]([^'"]+)['"]|import\s*\(['"]([^'"]+)['"]\))`)

// FindSourceMappingURL scans JS content and returns the external URL or inline
// data URI, plus whether it's inline (base64-encoded map embedded directly).
func FindSourceMappingURL(js []byte) (ref string, inline bool) {
	match := sourceMappingRegex.FindSubmatch(js)
	if match == nil {
		// Also try with a more lenient pattern — some minifiers omit the comment prefix.
		// But stick to spec for now.
		return "", false
	}
	ref = strings.TrimSpace(string(match[1]))
	if strings.HasPrefix(ref, "data:") {
		return ref, true
	}
	return ref, false
}

// ParseMap parses a JSON source map body.
func ParseMap(data []byte) (*SourceMap, error) {
	var sm SourceMap
	if err := json.Unmarshal(data, &sm); err != nil {
		return nil, err
	}
	return &sm, nil
}

// DecodeInlineMap extracts the base64-decoded source map from a data URI.
// Expected format: data:application/json;base64,<b64>
func DecodeInlineMap(dataURI string) ([]byte, error) {
	// Strip "data:application/json;base64,"
	idx := strings.Index(dataURI, "base64,")
	if idx < 0 {
		// Try without base64 prefix
		idx = strings.Index(dataURI, ",")
		if idx < 0 {
			return []byte(dataURI), nil
		}
		return []byte(dataURI[idx+1:]), nil
	}
	b64 := dataURI[idx+7:] // after "base64,"
	return base64.StdEncoding.DecodeString(b64)
}

// ExtractChunkIDs extracts numeric webpack chunk IDs from a string like
// " 255: 0, 10: 0 " (the body of installedChunks = { ... }).
func ExtractChunkIDs(s string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, m := range chunkIDRe.FindAllStringSubmatch(s, -1) {
		id := m[1]
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

var chunkIDRe = regexp.MustCompile(`(\d+)\s*:`)

// ExtractJSImports scans JS content for static and dynamic imports. Returns
// the imported module specifier strings (not resolved).
func ExtractJSImports(js []byte) []string {
	var out []string
	seen := map[string]bool{}

	matches := importRegex.FindAllSubmatch(js, -1)
	for _, m := range matches {
		// Capturing groups 1 (static) and 2 (dynamic)
		for _, g := range m[1:] {
			spec := strings.TrimSpace(string(g))
			if spec == "" || seen[spec] {
				continue
			}
			seen[spec] = true
			out = append(out, spec)
		}
	}
	return out
}
