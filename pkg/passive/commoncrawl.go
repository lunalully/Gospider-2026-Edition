package passive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	commonCrawlIndexLimit = 4 << 20 // collinfo.json cap
	commonCrawlLineLimit  = 1 << 20
)

// CommonCrawl queries the Common Crawl URL index. Unlike GoSpider v1 (which
// hard-coded CC-MAIN-2019-51), it resolves the newest available index from
// collinfo.json. BaseURL defaults to https://index.commoncrawl.org.
type CommonCrawl struct {
	BaseURL string
}

// Name implements Provider.
func (CommonCrawl) Name() string { return "commoncrawl" }

// Fetch implements Provider.
func (c CommonCrawl) Fetch(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int) ([]string, error) {
	base := trimBase(c.BaseURL, "https://index.commoncrawl.org")
	indexID, err := LatestCommonCrawlIndex(ctx, client, base)
	if err != nil {
		return nil, err
	}
	wildcard := ""
	if includeSubs {
		wildcard = "*."
	}
	q := url.Values{}
	q.Set("url", wildcard+domain+"/*")
	q.Set("output", "json")
	q.Set("fl", "url,timestamp")
	endpoint := base + "/" + url.PathEscape(indexID) + "-index?" + q.Encode()

	resp, err := doGet(ctx, client, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("commoncrawl: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		// The index answers 404 with "No Captures found" for domains without data.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError("commoncrawl", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), commonCrawlLineLimit)
	var out []string
	seen := make(map[string]struct{})
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var wrapper struct {
			URL       string `json:"url"`
			Timestamp string `json:"timestamp"`
		}
		if err := json.Unmarshal([]byte(line), &wrapper); err != nil {
			continue
		}
		u := strings.TrimSpace(wrapper.URL)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("commoncrawl: read: %w", err)
	}
	return out, nil
}

// LatestCommonCrawlIndex fetches collinfo.json and returns the newest index ID
// (lexicographically greatest, e.g. "CC-MAIN-2025-30").
func LatestCommonCrawlIndex(ctx context.Context, client *http.Client, base string) (string, error) {
	base = strings.TrimRight(base, "/")
	resp, err := doGet(ctx, client, base+"/collinfo.json", nil)
	if err != nil {
		return "", fmt.Errorf("commoncrawl: index list: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", statusError("commoncrawl", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, commonCrawlIndexLimit+1))
	if err != nil {
		return "", fmt.Errorf("commoncrawl: index list: %w", err)
	}
	if int64(len(body)) > commonCrawlIndexLimit {
		return "", fmt.Errorf("commoncrawl: collinfo.json exceeds %d bytes", commonCrawlIndexLimit)
	}
	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return "", fmt.Errorf("commoncrawl: decode collinfo.json: %w", err)
	}
	best := ""
	for _, item := range list {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strings.TrimSpace(item.Name)
		}
		if id != "" && id > best {
			best = id
		}
	}
	if best == "" {
		return "", errors.New("commoncrawl: no index found in collinfo.json")
	}
	return best, nil
}
