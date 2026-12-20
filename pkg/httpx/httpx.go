// Package httpx builds GoSpider's HTTP clients: a single reusable transport
// with connection pooling, TLS verification enabled by default, optional proxy
// (HTTP/HTTPS/SOCKS5), optional custom DNS resolver, cookie jars and manual
// redirect handling.
package httpx

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// Defaults for the pooled transport.
const (
	DefaultMaxIdleConns        = 256
	DefaultMaxIdleConnsPerHost = 64
	DefaultIdleConnTimeout     = 90 * time.Second
	DefaultTLSHandshakeTimeout = 10 * time.Second
	defaultDialTimeout         = 10 * time.Second
	defaultKeepAlive           = 30 * time.Second
)

// Options configures a Stack.
type Options struct {
	// Proxy is an optional proxy URL: http://, https://, socks5:// or socks5h://.
	Proxy string
	// Insecure disables TLS certificate verification. Verification is enabled
	// by default and must only be disabled explicitly (--insecure).
	Insecure bool
	// TLSMinVersion is the minimum accepted TLS version (default TLS 1.2 when 0).
	TLSMinVersion uint16
	// DNSServer optionally overrides DNS resolution (host or host:port, port 53 default).
	DNSServer string
	// Headers are applied to every request made through this Stack.
	Headers http.Header

	// Optional transport tuning; zero values use defaults.
	MaxIdleConns        int
	MaxIdleConnsPerHost int
	MaxConnsPerHost     int
	IdleConnTimeout     time.Duration
	TLSHandshakeTimeout time.Duration
}

// Stack owns a reusable *http.Transport and base headers. Create one Stack per
// process and share it across targets: each Client() reuses pooled connections.
type Stack struct {
	Transport *http.Transport
	headers   http.Header
}

// New validates opts and builds the transport.
func New(opts Options) (*Stack, error) {
	minVersion := opts.TLSMinVersion
	if minVersion == 0 {
		minVersion = tls.VersionTLS12
	}
	if !validTLSVersion(minVersion) {
		return nil, fmt.Errorf("httpx: unsupported TLS minimum version %#x", minVersion)
	}

	dialer := &net.Dialer{
		Timeout:   defaultDialTimeout,
		KeepAlive: defaultKeepAlive,
	}

	if opts.DNSServer != "" {
		dnsAddr, err := normalizeDNSServer(opts.DNSServer)
		if err != nil {
			return nil, err
		}
		dialer.Resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				d := &net.Dialer{Timeout: 5 * time.Second}
				return d.DialContext(ctx, network, dnsAddr)
			},
		}
	}

	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          defaultInt(opts.MaxIdleConns, DefaultMaxIdleConns),
		MaxIdleConnsPerHost:   defaultInt(opts.MaxIdleConnsPerHost, DefaultMaxIdleConnsPerHost),
		MaxConnsPerHost:       opts.MaxConnsPerHost,
		IdleConnTimeout:       defaultDuration(opts.IdleConnTimeout, DefaultIdleConnTimeout),
		TLSHandshakeTimeout:   defaultDuration(opts.TLSHandshakeTimeout, DefaultTLSHandshakeTimeout),
		ExpectContinueTimeout: time.Second,
		DisableCompression:    false, // transparent gzip when Go sets Accept-Encoding
		DisableKeepAlives:     false,
		TLSClientConfig: &tls.Config{
			MinVersion:         minVersion,
			InsecureSkipVerify: opts.Insecure, //nolint:gosec // explicit opt-in via --insecure
		},
	}

	if opts.Proxy != "" {
		proxyURL, err := parseProxyURL(opts.Proxy)
		if err != nil {
			return nil, err
		}
		switch proxyURL.Scheme {
		case "http", "https":
			tr.Proxy = http.ProxyURL(proxyURL)
		case "socks5", "socks5h":
			var auth *proxy.Auth
			if proxyURL.User != nil {
				pass, _ := proxyURL.User.Password()
				auth = &proxy.Auth{User: proxyURL.User.Username(), Password: pass}
			}
			host := proxyURL.Host
			if proxyURL.Port() == "" {
				host = net.JoinHostPort(proxyURL.Hostname(), "1080")
			}
			socksDialer, err := proxy.SOCKS5("tcp", host, auth, dialer)
			if err != nil {
				return nil, fmt.Errorf("httpx: socks5 proxy: %w", err)
			}
			if cd, ok := socksDialer.(proxy.ContextDialer); ok {
				tr.DialContext = cd.DialContext
			} else {
				tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
					return socksDialer.Dial(network, addr)
				}
			}
		default:
			return nil, fmt.Errorf("httpx: unsupported proxy scheme %q (use http, https, socks5 or socks5h)", proxyURL.Scheme)
		}
	}

	return &Stack{
		Transport: tr,
		headers:   normalizeHeaderMap(opts.Headers),
	}, nil
}

// Client returns a new *http.Client sharing the Stack's transport but with its
// own cookie jar. Redirects are not followed automatically: the crawler handles
// them manually so Location targets can be emitted and scope-checked.
func (s *Stack) Client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Transport: s.Transport,
		Jar:       jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// NewRequest builds a GET request with ctx and applies the Stack's base headers.
func (s *Stack) NewRequest(ctx context.Context, rawurl string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	s.ApplyHeaders(req)
	return req, nil
}

// ApplyHeaders replaces req's headers with a clone of the Stack's base headers.
func (s *Stack) ApplyHeaders(req *http.Request) {
	if s == nil || req == nil {
		return
	}
	req.Header = s.headers.Clone()
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	// Go ignores Header["Host"]; map it to req.Host so -H "Host: vhost" works.
	if host := req.Header.Get("Host"); host != "" {
		req.Host = host
		req.Header.Del("Host")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", DefaultUserAgent())
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "*/*")
	}
}

// Headers returns a clone of the base headers.
func (s *Stack) Headers() http.Header {
	if s == nil {
		return nil
	}
	return s.headers.Clone()
}

// Close releases idle connections held by the transport.
func (s *Stack) Close() {
	if s != nil && s.Transport != nil {
		s.Transport.CloseIdleConnections()
	}
}

// ParseTLSVersion parses "1.0", "1.1", "1.2" or "1.3" into a crypto/tls version.
func ParseTLSVersion(s string) (uint16, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "1.2", "tls1.2", "tls12":
		return tls.VersionTLS12, nil
	case "1.0", "tls1.0", "tls10":
		return tls.VersionTLS10, nil
	case "1.1", "tls1.1", "tls11":
		return tls.VersionTLS11, nil
	case "1.3", "tls1.3", "tls13":
		return tls.VersionTLS13, nil
	default:
		return 0, fmt.Errorf("httpx: invalid TLS minimum version %q (use 1.0, 1.1, 1.2 or 1.3)", s)
	}
}

func validTLSVersion(v uint16) bool {
	switch v {
	case tls.VersionTLS10, tls.VersionTLS11, tls.VersionTLS12, tls.VersionTLS13:
		return true
	}
	return false
}

func parseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("httpx: invalid proxy URL: %w", err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Host == "" {
		return nil, fmt.Errorf("httpx: invalid proxy URL %q: missing host", raw)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return u, nil
	default:
		return nil, fmt.Errorf("httpx: unsupported proxy scheme %q (use http, https, socks5 or socks5h)", u.Scheme)
	}
}

func normalizeDNSServer(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("httpx: empty DNS server")
	}
	// Strip an optional scheme prefix such as udp:// or tcp://.
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		p, perr := strconv.Atoi(port)
		if perr != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("httpx: invalid DNS server %q: invalid port", raw)
		}
		return net.JoinHostPort(host, strconv.Itoa(p)), nil
	}
	// Bare hostname or IP (possibly IPv6 in brackets).
	host := strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	if host == "" || strings.ContainsAny(host, " /\\") {
		return "", fmt.Errorf("httpx: invalid DNS server %q", raw)
	}
	return net.JoinHostPort(host, "53"), nil
}

func normalizeHeaderMap(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, vals := range h {
		key := http.CanonicalHeaderKey(strings.TrimSpace(k))
		if key == "" {
			continue
		}
		for _, v := range vals {
			out.Add(key, v)
		}
	}
	return out
}

func defaultInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func defaultDuration(v, def time.Duration) time.Duration {
	if v <= 0 {
		return def
	}
	return v
}
