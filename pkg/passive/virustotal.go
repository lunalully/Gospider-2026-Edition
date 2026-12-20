package passive

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const vtMaxPages = 100

// VirusTotal queries VirusTotal API v3 (/api/v3/domains/{domain}/urls). The API
// key is sent in the x-apikey header (never in the URL query string).
// BaseURL defaults to https://www.virustotal.com.
type VirusTotal struct {
	BaseURL string
	APIKey  string
}

// Name implements Provider.
func (VirusTotal) Name() string { return "virustotal" }

// Fetch implements Provider.
func (v VirusTotal) Fetch(ctx context.Context, client *http.Client, domain string, _ bool, limit int) ([]string, error) {
	if strings.TrimSpace(v.APIKey) == "" {
		return nil, ErrNoAPIKey
	}
	base := trimBase(v.BaseURL, "https://www.virustotal.com")
	baseURL, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("virustotal: invalid base URL: %w", err)
	}
	next := base + "/api/v3/domains/" + url.PathEscape(domain) + "/urls?limit=40"
	headers := map[string]string{"x-apikey": v.APIKey}

	var out []string
	seen := make(map[string]struct{})
	for page := 0; page < vtMaxPages && next != ""; page++ {
		body, code, err := httpGet(ctx, client, next, headers)
		if err != nil {
			return out, fmt.Errorf("virustotal: %w", err)
		}
		if code != http.StatusOK {
			return out, statusError("virustotal", code)
		}
		var resp struct {
			Data []struct {
				ID         string `json:"id"`
				Attributes struct {
					URL string `json:"url"`
				} `json:"attributes"`
			} `json:"data"`
			Links struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return out, fmt.Errorf("virustotal: decode page %d: %w", page, err)
		}
		for _, item := range resp.Data {
			u := strings.TrimSpace(item.Attributes.URL)
			if u == "" && item.ID != "" {
				u = DecodeVirusTotalURLID(item.ID)
			}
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
		next = sanitizeNextLink(baseURL, resp.Links.Next)
	}
	return out, nil
}

// DecodeVirusTotalURLID decodes a VirusTotal URL object id (base64 of the URL).
// It returns "" when the id is not valid base64 or does not yield an HTTP URL.
func DecodeVirusTotalURLID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	encodings := []*base64.Encoding{
		base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding,
	}
	for _, enc := range encodings {
		if dec, err := enc.DecodeString(id); err == nil {
			s := string(dec)
			if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
				return s
			}
		}
	}
	return ""
}

// sanitizeNextLink only follows pagination links pointing to the same host as
// base so the API key header can never be sent to a foreign host.
func sanitizeNextLink(base *url.URL, next string) string {
	next = strings.TrimSpace(next)
	if next == "" || base == nil {
		return ""
	}
	u, err := url.Parse(next)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	// Require the same scheme, hostname and effective port so the API key
	// header can never be sent to another host (or downgraded to plain HTTP).
	if !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Hostname(), base.Hostname()) {
		return ""
	}
	if effectivePort(u) != effectivePort(base) {
		return ""
	}
	return u.String()
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}
