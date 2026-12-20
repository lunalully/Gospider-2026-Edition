package passive

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Wayback queries the Internet Archive CDX API. BaseURL defaults to
// https://web.archive.org.
type Wayback struct {
	BaseURL string
}

// Name implements Provider.
func (Wayback) Name() string { return "wayback" }

// Fetch implements Provider.
func (w Wayback) Fetch(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int) ([]string, error) {
	base := trimBase(w.BaseURL, "https://web.archive.org")
	wildcard := ""
	if includeSubs {
		wildcard = "*."
	}
	q := url.Values{}
	q.Set("url", wildcard+domain+"/*")
	q.Set("output", "json")
	q.Set("collapse", "urlkey")
	q.Set("fl", "original,timestamp")
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	endpoint := base + "/cdx/search/cdx?" + q.Encode()
	body, code, err := httpGet(ctx, client, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("wayback: %w", err)
	}
	if code != http.StatusOK {
		return nil, statusError("wayback", code)
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, nil
	}
	var rows [][]string
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("wayback: decode CDX JSON: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		u := strings.TrimSpace(row[0])
		if u == "" || u == "original" { // header row when fl includes original
			continue
		}
		out = append(out, u)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}
