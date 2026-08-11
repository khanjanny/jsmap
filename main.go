package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"jsmap/internal/downloader"
)

func main() {
	var (
		outputDir   = flag.String("o", "output", "Output directory for extracted files")
		concurrency = flag.Int("c", 8, "Number of concurrent download workers")
		recurse     = flag.Bool("r", true, "Recursively follow JS imports to discover more files")
		timeout     = flag.Duration("t", 30*time.Second, "HTTP request timeout")
		verbose     = flag.Bool("v", false, "Verbose logging (show every download)")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `jsmap — JavaScript source map extractor

Downloads all JS files from a URL, extracts their source maps, and saves
all original sources to an output directory.

Usage:
  jsmap [flags] <url>

Flags:
`)
		flag.PrintDefaults()
		fmt.Fprintln(os.Stderr, `
Examples:
  jsmap https://example.com
  jsmap -o ./extracted -c 16 https://example.com/app.js
  jsmap -r=false https://example.com           # don't follow JS imports
`)
	}
	flag.Parse()

	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(1)
	}
	seedURL := flag.Arg(0)

	client := &http.Client{
		Timeout: *timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}

	cfg := downloader.Config{
		Client:      client,
		OutputDir:   *outputDir,
		Concurrency: *concurrency,
		RecurseJS:   *recurse,
		Verbose:     *verbose,
	}

	session := downloader.NewSession(cfg)
	log.Printf("[*] Output directory: %s", cfg.OutputDir)
	log.Printf("[*] Workers: %d | Recurse JS: %v", cfg.Concurrency, cfg.RecurseJS)
	log.Printf("[*] Starting extraction from %s", seedURL)

	if err := session.Run(seedURL); err != nil {
		log.Fatalf("[✗] %v", err)
	}
}
