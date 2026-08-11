package fetcher

import (
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// FetchBody does an HTTP GET with retries and returns the response body.
func FetchBody(client *http.Client, rawURL string) ([]byte, error) {
	return FetchBodyWithRetries(client, rawURL, 3)
}

// FetchBodyWithRetries attempts to fetch a URL up to maxRetries times with
// exponential backoff.
func FetchBodyWithRetries(client *http.Client, rawURL string, maxRetries int) ([]byte, error) {
	var lastErr error

	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt)) * time.Second
			log.Printf("  [!] Retrying %s in %v (attempt %d/%d)…", rawURL, backoff, attempt+1, maxRetries)
			time.Sleep(backoff)
		}

		body, err := fetchOnce(client, rawURL)
		if err == nil {
			return body, nil
		}

		lastErr = err

		// Don't retry on 404 or other client errors
		if isClientError(err) {
			return nil, err
		}
	}

	return nil, fmt.Errorf("failed after %d attempts: %w", maxRetries, lastErr)
}

func fetchOnce(client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	req.Header.Set("User-Agent", "jsmap/1.0")
	req.Header.Set("Accept", "*/*")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed for %s: %w", rawURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, &HTTPError{
			Code: resp.StatusCode,
			URL:  rawURL,
			Body: string(body),
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading body of %s: %w", rawURL, err)
	}
	return body, nil
}

// HTTPError wraps a non-2xx HTTP response.
type HTTPError struct {
	Code int
	URL  string
	Body string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d from %s", e.Code, e.URL)
}

// IsHTTPError checks if an error is an HTTPError with the given status code.
func IsHTTPError(err error, code int) bool {
	if he, ok := err.(*HTTPError); ok {
		return he.Code == code
	}
	return false
}

func isClientError(err error) bool {
	if he, ok := err.(*HTTPError); ok {
		return he.Code >= 400 && he.Code < 500
	}
	return false
}

// NewHTTPClient creates a configured HTTP client with optional proxy and
// TLS settings.
func NewHTTPClient(timeout time.Duration, proxyURL string, insecure bool) *http.Client {
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: insecure,
		},
	}

	if proxyURL != "" {
		proxy, err := url.Parse(proxyURL)
		if err == nil {
			transport.Proxy = http.ProxyURL(proxy)
		}
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}
}

// ExtractScriptSrcs parses an HTML document and returns every <script src="...">
// found. Inline scripts (without src) are ignored.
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
