package crawler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

// httpResponse is the bounded result of a single logical HTTP GET (after
// retries, without following redirects).
type httpResponse struct {
	status      int
	header      http.Header
	body        []byte
	contentType string
	truncated   bool
	redirectTo  string // normalized absolute Location for 3xx responses
}

const (
	retryBaseBackoff = 200 * time.Millisecond
	retryMaxBackoff  = 2 * time.Second
	retryAfterCap    = 30 * time.Second
)

// fetch performs one logical request with pacing, per-attempt timeout, bounded
// body reading and retries for transport errors and retryable statuses.
func (c *Crawler) fetch(ctx context.Context, client *http.Client, rawurl string) (*httpResponse, error) {
	attempts := c.opts.Retries + 1
	var lastErr error
	var retryAfter time.Duration

	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			c.stats.retries.Add(1)
			if err := sleepCtx(ctx, retryDelay(attempt-1, retryAfter)); err != nil {
				return nil, err
			}
		}
		if err := c.limiter.wait(ctx); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		reqCtx := ctx
		var cancel context.CancelFunc
		if c.opts.Timeout > 0 {
			reqCtx, cancel = context.WithTimeout(ctx, c.opts.Timeout)
		} else {
			reqCtx, cancel = context.WithCancel(ctx)
		}
		req, err := c.stack.NewRequest(reqCtx, rawurl)
		if err != nil {
			cancel()
			return nil, err
		}
		c.stats.requests.Add(1)
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt+1 < attempts && !errors.Is(err, context.Canceled) {
				retryAfter = 0
				continue
			}
			return nil, err
		}

		if isRetryableStatus(resp.StatusCode) && attempt+1 < attempts {
			retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			cancel()
			lastErr = fmt.Errorf("retryable HTTP status %d", resp.StatusCode)
			continue
		}

		body, truncated, readErr := readBody(resp.Body, c.opts.MaxBodySize)
		resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = readErr
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt+1 < attempts {
				retryAfter = 0
				continue
			}
			return nil, readErr
		}

		c.stats.bytesRead.Add(int64(len(body)))
		c.stats.recordStatus(resp.StatusCode)
		hr := &httpResponse{
			status:      resp.StatusCode,
			header:      resp.Header,
			body:        body,
			contentType: detectContentType(resp.Header.Get("Content-Type"), body),
			truncated:   truncated,
		}
		if isRedirectStatus(resp.StatusCode) {
			if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" {
				hr.redirectTo = resolveLocation(rawurl, loc)
			}
		}
		return hr, nil
	}
	if lastErr == nil {
		lastErr = errors.New("request failed")
	}
	return nil, lastErr
}

func readBody(r io.Reader, maxBody int64) ([]byte, bool, error) {
	if maxBody <= 0 {
		b, err := io.ReadAll(r)
		return b, false, err
	}
	b, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(b)) > maxBody {
		return b[:maxBody], true, nil
	}
	return b, false, nil
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// retryDelay returns the wait before retry number attempt+1 (0-based attempt).
func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > retryAfterCap {
			return retryAfterCap
		}
		return retryAfter
	}
	d := retryBaseBackoff << uint(attempt)
	if d > retryMaxBackoff || d <= 0 {
		return retryMaxBackoff
	}
	return d
}

// parseRetryAfter parses Retry-After as delay-seconds or an HTTP date. Returns 0
// when absent/invalid and caps the value at retryAfterCap.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		d := time.Duration(secs) * time.Second
		if d > retryAfterCap {
			d = retryAfterCap
		}
		return d
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d <= 0 {
			return 0
		}
		if d > retryAfterCap {
			d = retryAfterCap
		}
		return d.Round(time.Millisecond)
	}
	return 0
}

// detectContentType returns the normalized media type: the Content-Type header
// when present, otherwise sniffed from the body.
func detectContentType(headerValue string, body []byte) string {
	if ct := strings.TrimSpace(headerValue); ct != "" {
		if mt, _, err := mime.ParseMediaType(ct); err == nil {
			return strings.ToLower(mt)
		}
		if i := strings.IndexByte(ct, ';'); i >= 0 {
			ct = ct[:i]
		}
		return strings.ToLower(strings.TrimSpace(ct))
	}
	if len(body) == 0 {
		return ""
	}
	sniff := http.DetectContentType(body)
	if mt, _, err := mime.ParseMediaType(sniff); err == nil {
		return strings.ToLower(mt)
	}
	return strings.ToLower(sniff)
}

// resolveLocation resolves a Location header against the request URL and
// returns a normalized absolute http(s) URL, or "" when it is unusable or uses
// another scheme.
func resolveLocation(reqURL, location string) string {
	base, err := url.Parse(reqURL)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(strings.TrimSpace(location))
	if err != nil {
		return ""
	}
	out := base.ResolveReference(ref)
	u, err := urlutil.Normalize(out.String())
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}
