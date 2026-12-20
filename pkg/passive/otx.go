package passive

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	otxPageSize = 50
	otxMaxPages = 200
)

// OTX queries AlienVault OTX's hostname URL list. BaseURL defaults to
// https://otx.alienvault.com.
type OTX struct {
	BaseURL string
}

// Name implements Provider.
func (OTX) Name() string { return "otx" }

// Fetch implements Provider.
func (o OTX) Fetch(ctx context.Context, client *http.Client, domain string, _ bool, limit int) ([]string, error) {
	base := trimBase(o.BaseURL, "https://otx.alienvault.com")
	var out []string
	seen := make(map[string]struct{})
	for page := 0; page < otxMaxPages; page++ {
		endpoint := fmt.Sprintf("%s/api/v1/indicators/hostname/%s/url_list?limit=%d&page=%d",
			base, url.PathEscape(domain), otxPageSize, page)
		body, code, err := httpGet(ctx, client, endpoint, nil)
		if err != nil {
			return out, fmt.Errorf("otx: %w", err)
		}
		if code == http.StatusNotFound {
			return out, nil
		}
		if code != http.StatusOK {
			return out, statusError("otx", code)
		}
		var wrapper struct {
			HasNext bool `json:"has_next"`
			URLList []struct {
				URL string `json:"url"`
			} `json:"url_list"`
		}
		if err := json.Unmarshal(body, &wrapper); err != nil {
			return out, fmt.Errorf("otx: decode page %d: %w", page, err)
		}
		for _, entry := range wrapper.URLList {
			u := strings.TrimSpace(entry.URL)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			out = append(out, u)
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
		// Stop when the server says there is no next page or returns an empty
		// page (guards against a broken has_next loop).
		if !wrapper.HasNext || len(wrapper.URLList) == 0 {
			break
		}
	}
	return out, nil
}
