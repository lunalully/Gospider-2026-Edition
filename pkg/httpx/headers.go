package httpx

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// skipBurpHeaders are headers from raw Burp requests that must not be replayed:
// hop-by-hop/framing headers break Go's client, Accept-Encoding would disable
// transparent gzip decompression, and conditional validators can turn pages
// into body-less 304 responses.
var skipBurpHeaders = map[string]struct{}{
	"Host":                {},
	"Content-Length":      {},
	"Transfer-Encoding":   {},
	"Connection":          {},
	"Proxy-Connection":    {},
	"Keep-Alive":          {},
	"Te":                  {},
	"Trailer":             {},
	"Upgrade":             {},
	"Accept-Encoding":     {},
	"If-None-Match":       {},
	"If-Modified-Since":   {},
	"If-Match":            {},
	"If-Unmodified-Since": {},
	"If-Range":            {},
	"Range":               {},
}

// ParseHeaders parses "Key: Value" header flags. Later entries override earlier
// ones with the same name. Invalid names/values are rejected with the flag
// value in the error message instead of panicking.
func ParseHeaders(list []string) (http.Header, error) {
	h := make(http.Header)
	for _, entry := range list {
		idx := strings.IndexByte(entry, ':')
		if idx < 0 {
			return nil, fmt.Errorf("invalid header %q: expected 'Name: value'", entry)
		}
		key := strings.TrimSpace(entry[:idx])
		val := strings.TrimSpace(entry[idx+1:])
		if key == "" {
			return nil, fmt.Errorf("invalid header %q: empty header name", entry)
		}
		if !httpguts.ValidHeaderFieldName(key) {
			return nil, fmt.Errorf("invalid header name %q", key)
		}
		if !httpguts.ValidHeaderFieldValue(val) {
			return nil, fmt.Errorf("invalid header value for %q: contains control characters", key)
		}
		h.Set(key, val)
	}
	return h, nil
}

// BurpRequest is the parsed subset of a raw HTTP request captured from a proxy.
type BurpRequest struct {
	Method     string
	RequestURI string
	Host       string
	Header     http.Header // replayable headers, Cookie included
	Cookies    []*http.Cookie
}

// ParseBurpRequest parses a raw HTTP request (request line + headers, optional
// body) as produced by Burp Suite / browser devtools. Hop-by-hop, framing,
// Accept-Encoding and conditional headers are stripped so the request can be
// replayed safely by Go's HTTP client.
func ParseBurpRequest(r io.Reader) (*BurpRequest, error) {
	if r == nil {
		return nil, fmt.Errorf("parse burp request: nil reader")
	}
	br := bufio.NewReader(r)
	req, err := http.ReadRequest(br)
	if err != nil {
		return nil, fmt.Errorf("parse burp request: %w", err)
	}
	headers := make(http.Header)
	for k, vals := range req.Header {
		key := http.CanonicalHeaderKey(k)
		if _, skip := skipBurpHeaders[key]; skip {
			continue
		}
		for _, v := range vals {
			if !httpguts.ValidHeaderFieldValue(v) {
				continue
			}
			headers.Add(key, strings.TrimSpace(v))
		}
	}
	return &BurpRequest{
		Method:     req.Method,
		RequestURI: req.RequestURI,
		Host:       req.Host,
		Header:     headers,
		Cookies:    req.Cookies(),
	}, nil
}

// RawCookie formats cookies as a Cookie header value.
func RawCookie(cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}
