package httpx

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseHeaders(t *testing.T) {
	h, err := ParseHeaders([]string{
		"Authorization: Bearer a:b:c",
		"X-Test:   one  ",
		"x-test: two",
		"Accept: application/json",
	})
	if err != nil {
		t.Fatalf("ParseHeaders: %v", err)
	}
	if got := h.Get("Authorization"); got != "Bearer a:b:c" {
		t.Errorf("Authorization = %q", got)
	}
	if got := h.Get("X-Test"); got != "two" {
		t.Errorf("later header should override: %q", got)
	}
	if got := h.Get("Accept"); got != "application/json" {
		t.Errorf("Accept = %q", got)
	}
	bad := [][]string{
		{"NoColon"},
		{": empty-name"},
		{"Bad Name: v"},
		{"X-Test: bad\r\nInjected: yes"},
	}
	for _, list := range bad {
		if _, err := ParseHeaders(list); err == nil {
			t.Errorf("ParseHeaders(%q) should fail", list)
		}
	}
}

func TestParseBurpRequest(t *testing.T) {
	raw := "POST /login HTTP/1.1\r\n" +
		"Host: example.com\r\n" +
		"User-Agent: CustomUA/1.0\r\n" +
		"Cookie: session=abc; theme=dark\r\n" +
		"Authorization: Bearer tok\r\n" +
		"Content-Type: application/x-www-form-urlencoded\r\n" +
		"Content-Length: 3\r\n" +
		"Accept-Encoding: gzip, br\r\n" +
		"Connection: close\r\n" +
		"If-None-Match: \"etag\"\r\n" +
		"X-Multi: one\r\n" +
		"X-Multi: two\r\n" +
		"\r\n" +
		"a=1"
	br, err := ParseBurpRequest(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseBurpRequest: %v", err)
	}
	if br.Method != "POST" || br.RequestURI != "/login" || br.Host != "example.com" {
		t.Errorf("unexpected request metadata: %+v", br)
	}
	for k, want := range map[string]string{
		"User-Agent":    "CustomUA/1.0",
		"Cookie":        "session=abc; theme=dark",
		"Authorization": "Bearer tok",
		"Content-Type":  "application/x-www-form-urlencoded",
	} {
		if got := br.Header.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if vals := br.Header.Values("X-Multi"); len(vals) != 2 || vals[0] != "one" || vals[1] != "two" {
		t.Errorf("multi-value header lost: %v", vals)
	}
	for _, skipped := range []string{"Host", "Content-Length", "Accept-Encoding", "Connection", "If-None-Match"} {
		if got := br.Header.Get(skipped); got != "" {
			t.Errorf("header %s should be stripped, got %q", skipped, got)
		}
	}
	if len(br.Cookies) != 2 || br.Cookies[0].Name != "session" || br.Cookies[1].Value != "dark" {
		t.Errorf("cookies = %+v", br.Cookies)
	}
	if got := RawCookie(br.Cookies); got != "session=abc; theme=dark" {
		t.Errorf("RawCookie = %q", got)
	}
	// LF-only request lines are accepted.
	lf := "GET / HTTP/1.1\nHost: x\nX-A: 1\n\n"
	if br, err := ParseBurpRequest(strings.NewReader(lf)); err != nil || br.Header.Get("X-A") != "1" {
		t.Errorf("LF request failed: %v %+v", err, br)
	}
	if _, err := ParseBurpRequest(strings.NewReader("not a request")); err == nil {
		t.Error("garbage burp input should fail")
	}
	if _, err := ParseBurpRequest(nil); err == nil {
		t.Error("nil reader should fail")
	}
}

func TestUserAgents(t *testing.T) {
	web, mobile := UserAgentPresets()
	if len(web) < 3 || len(mobile) < 2 {
		t.Fatalf("presets too small: %d/%d", len(web), len(mobile))
	}
	custom := "MyAgent/1.0 (CaseSensitive; X11)"
	if got := ResolveUserAgent(custom); got != custom {
		t.Errorf("custom UA must preserve case: got %q", got)
	}
	inList := func(list []string, v string) bool {
		for _, s := range list {
			if s == v {
				return true
			}
		}
		return false
	}
	for i := 0; i < 20; i++ {
		if got := ResolveUserAgent("web"); !inList(web, got) {
			t.Fatalf("web UA not in preset list: %q", got)
		}
		if got := ResolveUserAgent("mobi"); !inList(mobile, got) {
			t.Fatalf("mobi UA not in preset list: %q", got)
		}
	}
	if got := ResolveUserAgent("MOBI"); !inList(mobile, got) {
		t.Errorf("MOBI should map to mobile preset, got %q", got)
	}
	if got := ResolveUserAgent(""); !inList(web, got) {
		t.Errorf("empty UA should map to web preset, got %q", got)
	}
}

func TestNewStackTLSDefaults(t *testing.T) {
	s, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	tc := s.Transport.TLSClientConfig
	if tc == nil {
		t.Fatal("TLSClientConfig is nil")
	}
	if tc.InsecureSkipVerify {
		t.Error("TLS verification must be enabled by default")
	}
	if tc.MinVersion != tls.VersionTLS12 {
		t.Errorf("default MinVersion = %x, want TLS 1.2", tc.MinVersion)
	}
	if !s.Transport.ForceAttemptHTTP2 {
		t.Error("HTTP/2 should be attempted")
	}
	if s.Transport.MaxIdleConnsPerHost <= 0 || s.Transport.IdleConnTimeout <= 0 {
		t.Error("connection pooling defaults missing")
	}

	sInsecure, err := New(Options{Insecure: true, TLSMinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatalf("New insecure: %v", err)
	}
	defer sInsecure.Close()
	if !sInsecure.Transport.TLSClientConfig.InsecureSkipVerify {
		t.Error("--insecure must set InsecureSkipVerify")
	}
	if sInsecure.Transport.TLSClientConfig.MinVersion != tls.VersionTLS13 {
		t.Error("TLS min version not applied")
	}
	if _, err := New(Options{TLSMinVersion: 0x0300}); err == nil {
		t.Error("invalid TLS version should fail")
	}
}

func TestProxyAndDNSValidation(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8080", "https://proxy.test:8443", "socks5://127.0.0.1:1080", "socks5h://u:p@127.0.0.1:1080"} {
		s, err := New(Options{Proxy: raw})
		if err != nil {
			t.Errorf("proxy %q should be accepted: %v", raw, err)
			continue
		}
		if strings.HasPrefix(raw, "http") {
			req, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)
			if s.Transport.Proxy == nil {
				t.Errorf("proxy function missing for %q", raw)
			} else if u, err := s.Transport.Proxy(req); err != nil || u == nil {
				t.Errorf("proxy resolve failed for %q: %v %v", raw, u, err)
			}
		}
		s.Close()
	}
	for _, raw := range []string{"ftp://127.0.0.1:21", "://bad", "http://", "127.0.0.1:8080"} {
		if _, err := New(Options{Proxy: raw}); err == nil {
			t.Errorf("proxy %q should be rejected", raw)
		}
	}
	for _, raw := range []string{"1.1.1.1", "1.1.1.1:5353", "udp://9.9.9.9", "dns.example:53", "[::1]:53"} {
		if _, err := New(Options{DNSServer: raw}); err != nil {
			t.Errorf("dns server %q should be accepted: %v", raw, err)
		}
	}
	for _, raw := range []string{"bad server", "1.1.1.1:notaport", "udp://"} {
		if _, err := New(Options{DNSServer: raw}); err == nil {
			t.Errorf("dns server %q should be rejected", raw)
		}
	}
	if _, err := normalizeDNSServer("1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := normalizeDNSServer("1.1.1.1"); got != "1.1.1.1:53" {
		t.Errorf("normalizeDNSServer default port = %q", got)
	}
	if got, _ := ParseTLSVersion("1.3"); got != tls.VersionTLS13 {
		t.Errorf("ParseTLSVersion(1.3) = %x", got)
	}
	if _, err := ParseTLSVersion("SSL3"); err == nil {
		t.Error("ParseTLSVersion should reject SSL3")
	}
}

func TestClientBehavior(t *testing.T) {
	var gotUA, gotCookie, gotHost, gotAccept, gotCustom string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/set":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "xyz", Path: "/"})
			gotUA, gotCookie, gotHost, gotAccept, gotCustom = r.UserAgent(), r.Header.Get("Cookie"), r.Host, r.Header.Get("Accept"), r.Header.Get("X-Custom")
			w.WriteHeader(200)
			_, _ = io.WriteString(w, "ok")
		case "/echo-cookie":
			_, _ = io.WriteString(w, r.Header.Get("Cookie"))
		case "/redirect":
			w.Header().Set("Location", "/target")
			w.WriteHeader(302)
		default:
			_, _ = io.WriteString(w, "target")
		}
	}))
	defer srv.Close()

	headers := make(http.Header)
	headers.Set("User-Agent", "MyAgent/1.0 (Case)")
	headers.Set("X-Custom", "yes")
	headers.Set("Host", "vhost.internal")
	headers.Set("Accept", "text/html")
	s, err := New(Options{Headers: headers})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	client := s.Client()

	req, err := s.NewRequest(context.Background(), srv.URL+"/set")
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()
	if gotUA != "MyAgent/1.0 (Case)" || gotCustom != "yes" || gotHost != "vhost.internal" || gotAccept != "text/html" {
		t.Errorf("headers not applied: ua=%q custom=%q host=%q accept=%q", gotUA, gotCustom, gotHost, gotAccept)
	}
	if gotCookie != "" {
		t.Errorf("unexpected cookie on first request: %q", gotCookie)
	}

	// Cookie jar persists server-set cookies on the same client.
	req2, _ := s.NewRequest(context.Background(), srv.URL+"/echo-cookie")
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("Do 2: %v", err)
	}
	body, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.Contains(string(body), "sid=xyz") {
		t.Errorf("cookie jar did not persist cookie: %q", body)
	}

	// Redirects are not followed automatically.
	req3, _ := s.NewRequest(context.Background(), srv.URL+"/redirect")
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatalf("Do redirect: %v", err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusFound {
		t.Errorf("expected 302 returned to caller, got %d", resp3.StatusCode)
	}
	if loc := resp3.Header.Get("Location"); loc != "/target" {
		t.Errorf("Location = %q", loc)
	}

	// Canceled context aborts the request.
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Nanosecond)
	defer cancel()
	req4, _ := s.NewRequest(ctx, srv.URL+"/set")
	if _, err := client.Do(req4); err == nil {
		t.Error("expected error for already-expired context")
	}
}

func TestApplyHeadersDefaultsAndNilSafety(t *testing.T) {
	s, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)
	s.ApplyHeaders(req)
	if req.Header.Get("User-Agent") == "" || req.Header.Get("Accept") != "*/*" {
		t.Errorf("defaults missing: %v", req.Header)
	}
	var nilStack *Stack
	nilStack.ApplyHeaders(req)
	nilStack.Close()
	if nilStack.Headers() != nil {
		t.Error("nil stack Headers should be nil")
	}
	// Headers() returns a clone: mutating it must not affect the stack.
	h := s.Headers()
	h.Set("X-Mut", "1")
	req2, _ := s.NewRequest(context.Background(), "http://example.com/")
	if req2.Header.Get("X-Mut") != "" {
		t.Error("Headers() must return a clone")
	}
}
