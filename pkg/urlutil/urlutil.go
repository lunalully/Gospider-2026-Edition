// Package urlutil implements canonical URL normalization, safe reference
// resolution, target parsing and domain helpers.
package urlutil

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

var (
	// ErrInvalidURL marks syntactically invalid or incomplete URLs.
	ErrInvalidURL = errors.New("invalid URL")
	// ErrUnsupportedScheme marks URLs whose scheme GoSpider does not handle.
	ErrUnsupportedScheme = errors.New("unsupported URL scheme")
)

const maxURLLength = 32768

// Normalize parses raw and returns its canonical form for deduplication and
// crawling:
//
//   - scheme and host are lower-cased;
//   - default ports (80/443 for http/https/ws/wss) are removed;
//   - a trailing dot on the hostname is removed;
//   - fragments are stripped;
//   - empty paths become "/";
//   - dot segments are resolved, duplicate slashes collapsed, trailing slash kept;
//   - percent-escapes of unreserved characters are decoded and remaining escapes
//     use upper-case hex digits;
//   - query strings are preserved verbatim (no parameter reordering).
//
// Supported schemes are http, https, ws and wss. Other schemes return
// ErrUnsupportedScheme.
func Normalize(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidURL)
	}
	if len(s) > maxURLLength {
		return nil, fmt.Errorf("%w: URL longer than %d bytes", ErrInvalidURL, maxURLLength)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return nil, fmt.Errorf("%w: control character", ErrInvalidURL)
		}
	}

	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedScheme, u.Scheme)
	}
	if u.Opaque != "" {
		return nil, fmt.Errorf("%w: opaque URL", ErrInvalidURL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
	}

	hostname := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if hostname == "" {
		return nil, fmt.Errorf("%w: empty hostname", ErrInvalidURL)
	}
	if strings.ContainsAny(hostname, " \t\r\n/\\?#@") {
		return nil, fmt.Errorf("%w: invalid hostname", ErrInvalidURL)
	}
	port := u.Port()
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ErrInvalidURL, port)
		}
		port = strconv.Itoa(p)
		if p == 80 && (u.Scheme == "http" || u.Scheme == "ws") {
			port = ""
		}
		if p == 443 && (u.Scheme == "https" || u.Scheme == "wss") {
			port = ""
		}
	}
	if port != "" {
		u.Host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		u.Host = "[" + hostname + "]"
	} else {
		u.Host = hostname
	}

	u.Fragment = ""
	u.RawFragment = ""

	ep := u.EscapedPath()
	if ep == "" {
		ep = "/"
	}
	ep = normalizeEscapes(ep)
	ep = cleanEscapedPath(ep)
	if dec, err := url.PathUnescape(ep); err == nil {
		u.Path = dec
		if strings.Contains(ep, "%") {
			u.RawPath = ep
		} else {
			u.RawPath = ""
		}
	}
	if u.RawQuery == "" {
		u.ForceQuery = false
	}
	return u, nil
}

// Resolve resolves ref against base (which may be nil only for absolute refs)
// and returns the normalized URL. Unsupported schemes (mailto:, javascript:,
// data:, tel:, blob: ...) return ErrUnsupportedScheme.
func Resolve(base *url.URL, ref string) (*url.URL, error) {
	r := strings.TrimSpace(ref)
	if r == "" {
		return nil, fmt.Errorf("%w: empty reference", ErrInvalidURL)
	}
	// Browsers ignore ASCII tabs and newlines inside attribute URLs.
	r = strings.Map(func(c rune) rune {
		if c == '\t' || c == '\r' || c == '\n' {
			return -1
		}
		return c
	}, r)
	ru, err := url.Parse(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	var out *url.URL
	if base != nil {
		out = base.ResolveReference(ru)
	} else {
		if ru.Scheme == "" {
			return nil, fmt.Errorf("%w: relative reference without base", ErrInvalidURL)
		}
		out = ru
	}
	return Normalize(out.String())
}

// NormalizeTarget validates and canonicalizes a scan target. Targets without a
// scheme are accepted: loopback/private/localhost hosts and :80 default to
// http://, everything else defaults to https://. Only http and https targets
// are accepted.
func NormalizeTarget(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: empty target", ErrInvalidURL)
	}
	if !strings.Contains(s, "://") {
		s = strings.TrimPrefix(s, "//")
		scheme := "https"
		if u, err := url.Parse("//" + s); err == nil {
			h := strings.ToLower(u.Hostname())
			port := u.Port()
			ip := net.ParseIP(h)
			local := h == "localhost" || strings.HasSuffix(h, ".localhost") ||
				strings.HasSuffix(h, ".local") ||
				(ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()))
			switch {
			case port == "80":
				scheme = "http"
			case port == "443":
				scheme = "https"
			case local:
				scheme = "http"
			}
		}
		s = scheme + "://" + s
	}
	u, err := Normalize(s)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("%w: target must use http or https (got %q)", ErrUnsupportedScheme, u.Scheme)
	}
	return u.String(), nil
}

// RegistrableDomain returns the eTLD+1 for host. IP addresses, localhost and
// single-label hosts are returned as-is so local labs work without public DNS.
func RegistrableDomain(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return host
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return host
	}
	return strings.ToLower(d)
}

// HostMatchesDomain reports whether host equals domain or is a subdomain of
// domain using label boundaries ("evil-example.com" does not match
// "example.com"; "a.example.com" does).
func HostMatchesDomain(host, domain string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if host == "" || domain == "" {
		return false
	}
	if host == domain {
		return true
	}
	return strings.HasSuffix(host, "."+domain)
}

// BaseOrigin returns scheme://host for u, dropping path, query and fragment.
func BaseOrigin(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	return &url.URL{Scheme: strings.ToLower(u.Scheme), Host: u.Host}
}

// DedupeStrings removes duplicates from in while preserving first-seen order.
func DedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func normalizeEscapes(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			v := unhex(s[i+1])<<4 | unhex(s[i+2])
			if isUnreserved(v) {
				b.WriteByte(v)
			} else {
				b.WriteByte('%')
				b.WriteByte(upperHex(s[i+1]))
				b.WriteByte(upperHex(s[i+2]))
			}
			i += 2
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func cleanEscapedPath(ep string) string {
	if ep == "" {
		return "/"
	}
	if !strings.HasPrefix(ep, "/") {
		ep = "/" + ep
	}
	trailing := strings.HasSuffix(ep, "/")
	clean := path.Clean(ep)
	if clean == "." {
		clean = "/"
	}
	if trailing && clean != "/" {
		clean += "/"
	}
	return clean
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

func upperHex(c byte) byte {
	if c >= 'a' && c <= 'f' {
		return c - 'a' + 'A'
	}
	return c
}

func isUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '-' || c == '.' || c == '_' || c == '~'
}
