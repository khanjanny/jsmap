package resolver

import (
	"net/url"
	"path"
	"strings"
)

// ResolveURL resolves a potentially relative href/src against a base URL.
func ResolveURL(base, ref string) (string, error) {
	baseURL, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	refURL, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return baseURL.ResolveReference(refURL).String(), nil
}

// IsJS checks whether a URL path likely points to a JavaScript file.
func IsJS(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".mjs") || strings.HasSuffix(p, ".cjs")
}

// IsMap checks whether a URL path likely points to a source map file.
func IsMap(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(u.Path), ".map")
}

// IsDownloadable checks whether a URL uses a protocol we can HTTP-fetch.
func IsDownloadable(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https":
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// Source-map source name normalisation
// ---------------------------------------------------------------------------

// NormaliseSourceName converts a raw source-map "sources" entry into a clean
// relative path suitable for saving to disk.  It strips virtual protocols
// (webpack://, file://, etc.) and normalises absolute paths.
//
// Examples:
//
//	webpack://@gameforge/src/index.ts  →  @gameforge/src/index.ts
//	webpack:///src/foo.ts              →  src/foo.ts
//	file:///home/user/project/bar.ts   →  home/user/project/bar.ts
//	/src/absolute.ts                   →  src/absolute.ts
//	../relative.ts   (vs map URL)      →  resolved relative to map dir
func NormaliseSourceName(mapURL, sourceName string) string {
	// 1. If it's a real http(s) URL, resolve and return the path+host portion.
	if strings.HasPrefix(sourceName, "http://") || strings.HasPrefix(sourceName, "https://") {
		resolved, err := ResolveURL(mapURL, sourceName)
		if err != nil {
			return sourceName
		}
		return urlToRelPath(resolved)
	}

	// 2. Strip virtual protocols (webpack://, file://, etc.)
	cleaned := stripVirtualProtocol(sourceName)

	// 3. If the result looks like an absolute path, make it relative.
	cleaned = strings.TrimPrefix(cleaned, "/")

	// 4. If it starts with ./ or ../ it's relative to the map's directory.
	if strings.HasPrefix(cleaned, "./") || strings.HasPrefix(cleaned, "../") {
		mapDir := mapDirPath(mapURL)
		cleaned = path.Join(mapDir, cleaned)
	}

	// 5. Clean the path (resolve . and ..)
	cleaned = path.Clean(cleaned)

	// 6. If empty after cleaning, use a fallback
	if cleaned == "" || cleaned == "." {
		return "source"
	}

	return cleaned
}

// BaseForSource returns the absolute download URL for a source file referenced
// in a source map.  For http/https sources this is a real URL; for virtual
// protocols we return the normalised path (not a URL).
func BaseForSource(mapURL, sourceName string) string {
	// If already a real URL, resolve against map.
	if strings.HasPrefix(sourceName, "http://") || strings.HasPrefix(sourceName, "https://") {
		resolved, err := ResolveURL(mapURL, sourceName)
		if err != nil {
			return sourceName
		}
		return resolved
	}

	// For virtual/webpack/file schemes, try to resolve relative to map's
	// directory (in case it's a relative path) then strip the protocol.
	parsed, err := url.Parse(mapURL)
	if err != nil {
		return NormaliseSourceName(mapURL, sourceName)
	}

	parsed.Path = path.Dir(parsed.Path) + "/"
	parsed.RawQuery = ""
	parsed.Fragment = ""

	// Resolve sourceName against map's directory
	resolved, err := ResolveURL(parsed.String(), sourceName)
	if err != nil {
		return NormaliseSourceName(mapURL, sourceName)
	}

	// If resolution turned it into http(s), return as-is (downloadable).
	if IsDownloadable(resolved) {
		return resolved
	}

	// Otherwise normalise the result.
	return NormaliseSourceName(mapURL, resolved)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// urlToRelPath converts an absolute http(s) URL to a domain/path relative form.
// e.g. https://example.com/assets/app.js → example.com/assets/app.js
func urlToRelPath(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	p := strings.TrimPrefix(u.Path, "/")
	if p == "" {
		p = "index"
	}
	return path.Join(u.Host, p)
}

// mapDirPath returns the directory portion of a map URL for resolving relatives.
// e.g. https://example.com/js/bundle.js.map → /js
func mapDirPath(mapURL string) string {
	u, err := url.Parse(mapURL)
	if err != nil {
		return ""
	}
	return path.Dir(u.Path)
}

// stripVirtualProtocol removes known virtual/stub protocols from a URL-like string.
//   webpack://host/path  →  host/path
//   webpack:///path      →  path
//   file:///path         →  path
//   anything://host/path →  host/path
func stripVirtualProtocol(raw string) string {
	// Only strip if it has a scheme
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return raw
	}
	scheme := raw[:idx]
	rest := raw[idx+3:]

	switch scheme {
	case "webpack":
		// webpack://host/path  or  webpack:///path (empty host)
		if strings.HasPrefix(rest, "/") {
			// webpack:///path → rest is "/path"
			return strings.TrimPrefix(rest, "/")
		}
		return rest // webpack://host/path → host/path
	case "file":
		// file:///absolute/path → rest is "/absolute/path"
		return strings.TrimPrefix(rest, "/")
	default:
		// Unknown virtual protocol — strip scheme, keep host+path
		if strings.HasPrefix(rest, "/") {
			return strings.TrimPrefix(rest, "/")
		}
		return rest
	}
}

// DomainPath returns a sanitised directory name from a URL.  For http(s) URLs
// it returns "host/path/to/dir".  For already-normalised paths it returns the
// directory portion as-is.
func DomainPath(rawURL string) string {
	// If it's a real URL, parse and return host+dir
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		u, err := url.Parse(rawURL)
		if err == nil {
			dir := path.Dir(u.Path)
			return path.Join(u.Host, dir)
		}
	}
	// Already-normalised path — just return the directory part
	dir := path.Dir(rawURL)
	if dir == "." {
		return rawURL
	}
	return dir
}
