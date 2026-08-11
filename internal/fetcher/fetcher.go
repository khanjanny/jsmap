package fetcher

import (
	"io"
	"net/http"
	"strings"

	"golang.org/x/net/html"
)

// FetchBody does an HTTP GET and returns the response body as a byte slice.
func FetchBody(client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "jsmap/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// ExtractScriptSrcs parses an HTML document and returns every <script src="...">
// found.  Inline scripts (without src) are ignored.
func ExtractScriptSrcs(body []byte) []string {
	var srcs []string
	seen := map[string]bool{}

	z := html.NewTokenizer(strings.NewReader(string(body)))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if string(name) != "script" {
			continue
		}
		for hasAttr {
			var key, val []byte
			key, val, hasAttr = z.TagAttr()
			if string(key) == "src" {
				src := string(val)
				if src != "" && !seen[src] {
					seen[src] = true
					srcs = append(srcs, src)
				}
			}
		}
	}
	return srcs
}
