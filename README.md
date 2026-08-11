# jsmap — JavaScript Source Map Extractor

Downloads all JS files from a URL, extracts their **source maps**, recursively
downloads original source files, and saves everything to an organized output directory.

## Features

- **HTML parsing** — finds all `<script src="...">` tags on a page
- **JS file detection** — also handles `.mjs` and `.cjs` extensions
- **Source map extraction** — supports external `.map` files and inline `data:` URIs
- **Source file recovery** — parses `sources` + `sourcesContent` from v3 source maps
- **Recursive JS imports** — optionally follows `import`/`import()` statements to
  discover additional JS modules
- **Concurrent downloads** — configurable worker pool (default: 8)
- **Deduplication** — same URL is never downloaded twice
- **Organized output** — files saved under `output/<domain>/<path>/` mirroring the
  server's URL structure

## Install

```bash
git clone <repo> && cd jsmap
go mod tidy
go build -o jsmap .
```

Or run directly:

```bash
go run . https://example.com
```

## Usage

```
jsmap [flags] <url>

Flags:
  -c int      Number of concurrent download workers (default 8)
  -o string   Output directory (default "output")
  -r          Recursively follow JS imports (default true)
  -t duration HTTP request timeout (default 30s)
  -v          Verbose logging
```

### Examples

```bash
# Basic: extract everything from a website
jsmap https://example.com

# Point at a specific JS bundle
jsmap https://cdn.example.com/assets/bundle.js

# Custom output dir, 16 workers, no import recursion
jsmap -o ./extracted -c 16 -r=false https://example.com

# Verbose mode to see every download
jsmap -v https://example.com
```

## Output structure

```
output/
└── example.com/
    ├── assets/
    │   ├── app.js          # original bundled JS
    │   ├── app.js.map      # source map (if external)
    │   └── src/
    │       ├── index.js    # original source from map
    │       └── utils.js
    └── static/
        └── vendor.js
```

## How it works

1. Fetch the seed URL and parse HTML for `<script>` tags
2. Download each JS file and scan for `//# sourceMappingURL=...`
3. If a source map is found (external or inline), download/parse it
4. Extract the `sources` array from the map JSON and download each original file
5. Optionally scan JS for `import` statements to find more modules

## License

MIT
