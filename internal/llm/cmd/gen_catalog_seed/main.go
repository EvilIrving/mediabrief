package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/EvilIrving/mediabrief/internal/llm"
)

func main() {
	urlFlag := flag.String("url", llm.DefaultModelsDevURL, "models.dev API JSON endpoint")
	inFlag := flag.String("in", "", "optional local models.dev JSON path instead of network fetch")
	outFlag := flag.String("out", "catalog_seed.json", "output seed JSON path")
	nowFlag := flag.String("now", "2026-12-19", "reference YYYY-MM-DD date for reproducible 2-year cutoff")
	flag.Parse()

	refNow, err := time.Parse("2006-01-02", strings.TrimSpace(*nowFlag))
	if err != nil {
		fatalf("invalid -now %q: %v", *nowFlag, err)
	}
	refNow = refNow.UTC()

	var (
		rawBody []byte
		etag    string
	)
	if strings.TrimSpace(*inFlag) != "" {
		rawBody, err = os.ReadFile(strings.TrimSpace(*inFlag))
		if err != nil {
			fatalf("read -in %s: %v", *inFlag, err)
		}
	} else {
		client := &http.Client{Timeout: 45 * time.Second}
		req, err := http.NewRequest(http.MethodGet, strings.TrimSpace(*urlFlag), nil)
		if err != nil {
			fatalf("build request: %v", err)
		}
		req.Header.Set("User-Agent", "MediaBrief/2.0")
		req.Header.Set("Accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			fatalf("fetch %s: %v", *urlFlag, err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			fatalf("fetch %s returned HTTP %d: %s", *urlFlag, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		etag = strings.TrimSpace(resp.Header.Get("ETag"))
		rawBody, err = io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
		if err != nil {
			fatalf("read response: %v", err)
		}
	}

	if len(rawBody) >= 2 && rawBody[0] == 0x1f && rawBody[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(rawBody))
		if err != nil {
			fatalf("gunzip response: %v", err)
		}
		rawBody, err = io.ReadAll(zr)
		_ = zr.Close()
		if err != nil {
			fatalf("read gunzipped body: %v", err)
		}
	}

	snap, err := llm.ParseModelsDevJSON(rawBody, refNow)
	if err != nil {
		fatalf("parse models.dev JSON: %v", err)
	}
	snap.ETag = etag
	snap.FetchedAt = refNow

	encoded, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		fatalf("marshal seed snapshot: %v", err)
	}
	encoded = append(encoded, '\n')

	if err := os.WriteFile(*outFlag, encoded, 0o644); err != nil {
		fatalf("write %s: %v", *outFlag, err)
	}
	fmt.Printf(
		"wrote %s (%d bytes): %d providers, %d active models, %d excluded IDs\n",
		*outFlag,
		len(encoded),
		len(snap.ProviderModels),
		len(snap.ByModelID),
		len(snap.ExcludedIDs),
	)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen_catalog_seed: "+format+"\n", args...)
	os.Exit(1)
}
