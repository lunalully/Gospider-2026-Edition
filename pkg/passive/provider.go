// Package passive retrieves historical URLs from third-party passive sources:
// the Wayback Machine CDX API, the Common Crawl index, AlienVault OTX and
// VirusTotal API v3.
//
// All providers accept an injectable BaseURL so tests can run against local
// mock servers. Requests are context-aware, size-limited and never carry the
// target's cookies or authentication headers (the caller supplies a dedicated
// passive HTTP client).
package passive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrNoAPIKey is returned by providers that require an API key when none is set.
var ErrNoAPIKey = errors.New("passive: no API key configured")

const (
	defaultBodyLimit = 64 << 20 // 64 MiB safety cap per response
	passiveUserAgent = "gospider/2.0 (passive-recon)"
)

// Provider is implemented by passive URL sources.
type Provider interface {
	// Name is the short provider identifier emitted as result.Method.
	Name() string
	// Fetch returns historical URLs for domain. includeSubs asks the provider
	// to include subdomains; limit <= 0 means no provider-side limit.
	Fetch(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int) ([]string, error)
}

// ProviderError associates an error with a provider name. ErrNoAPIKey errors
// are omitted from Results.
type ProviderError struct {
	Provider string
	Err      error
}

func (e ProviderError) Error() string {
	return fmt.Sprintf("%s: %v", e.Provider, e.Err)
}

func (e ProviderError) Unwrap() error { return e.Err }

// Result holds the merged, deduplicated provider URLs and non-fatal errors.
// Sources maps each URL to the name of the provider that returned it first.
type Result struct {
	URLs    []string
	Sources map[string]string
	Errors  []ProviderError
}

// FetchAll queries all providers concurrently. URLs are returned in provider
// order, then provider-returned order, deduplicated. A failing provider never
// prevents other providers from contributing results.
func FetchAll(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int, providers []Provider) Result {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	domain = strings.TrimSpace(domain)
	var res Result
	if domain == "" || len(providers) == 0 {
		return res
	}

	type providerResult struct {
		urls []string
		err  error
	}
	results := make([]providerResult, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		if p == nil {
			continue
		}
		wg.Add(1)
		go func(idx int, prov Provider) {
			defer wg.Done()
			urls, err := prov.Fetch(ctx, client, domain, includeSubs, limit)
			results[idx] = providerResult{urls: urls, err: err}
		}(i, p)
	}
	wg.Wait()

	seen := make(map[string]struct{})
	res.Sources = make(map[string]string)
	for i, p := range providers {
		if p == nil {
			continue
		}
		pr := results[i]
		if pr.err != nil {
			if !errors.Is(pr.err, ErrNoAPIKey) {
				res.Errors = append(res.Errors, ProviderError{Provider: p.Name(), Err: pr.err})
			}
			continue
		}
		for _, u := range pr.urls {
			u = strings.TrimSpace(u)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			res.URLs = append(res.URLs, u)
			res.Sources[u] = p.Name()
		}
	}
	return res
}

// httpGet performs a GET request with context, optional headers and a response
// size limit, returning the body and status code. Non-2xx statuses are returned
// to the caller without error so providers can handle 404 semantics.
func httpGet(ctx context.Context, client *http.Client, rawurl string, headers map[string]string) ([]byte, int, error) {
	resp, err := doGet(ctx, client, rawurl, headers)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, defaultBodyLimit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(body)) > defaultBodyLimit {
		return nil, resp.StatusCode, fmt.Errorf("response exceeds %d bytes", defaultBodyLimit)
	}
	return body, resp.StatusCode, nil
}

func doGet(ctx context.Context, client *http.Client, rawurl string, headers map[string]string) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", passiveUserAgent)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "*/*")
	}
	return client.Do(req)
}

func trimBase(base, def string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return def
	}
	return strings.TrimRight(base, "/")
}

func statusError(provider string, code int) error {
	return fmt.Errorf("%s: unexpected HTTP status %d", provider, code)
}
