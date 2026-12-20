// Package robots parses robots.txt files and evaluates Allow/Disallow rules
// using longest-match precedence with * and $ wildcard support.
package robots

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Rule is a single Allow or Disallow directive.
type Rule struct {
	Allow bool
	Path  string
}

// Group is a set of user-agent tokens with their rules.
type Group struct {
	UserAgents []string
	Rules      []Rule
}

// Robots is the parsed representation of a robots.txt file.
type Robots struct {
	Groups   []Group
	Sitemaps []string
}

// Parse reads and parses a robots.txt stream. It is intentionally tolerant:
// unknown directives and malformed lines are ignored, as specified by RFC 9309.
func Parse(r io.Reader) (*Robots, error) {
	if r == nil {
		return nil, errors.New("robots: nil reader")
	}
	res := &Robots{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	seenSitemap := make(map[string]struct{})
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		field := strings.ToLower(strings.TrimSpace(line[:idx]))
		value := strings.TrimSpace(line[idx+1:])
		switch field {
		case "user-agent":
			if value == "" {
				continue
			}
			if len(res.Groups) == 0 || len(res.Groups[len(res.Groups)-1].Rules) > 0 {
				res.Groups = append(res.Groups, Group{})
			}
			g := &res.Groups[len(res.Groups)-1]
			g.UserAgents = append(g.UserAgents, strings.ToLower(value))
		case "allow", "disallow":
			if value == "" {
				// Empty Disallow means "allow everything"; empty Allow is a no-op.
				continue
			}
			if len(res.Groups) == 0 {
				res.Groups = append(res.Groups, Group{UserAgents: []string{"*"}})
			}
			g := &res.Groups[len(res.Groups)-1]
			g.Rules = append(g.Rules, Rule{Allow: field == "allow", Path: value})
		case "sitemap":
			if value == "" {
				continue
			}
			if _, dup := seenSitemap[value]; dup {
				continue
			}
			seenSitemap[value] = struct{}{}
			res.Sitemaps = append(res.Sitemaps, value)
		default:
			// crawl-delay, host, request-rate, clean-param, ... are ignored.
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("robots: read: %w", err)
	}
	return res, nil
}

// ParseBytes parses robots.txt content from a byte slice.
func ParseBytes(b []byte) (*Robots, error) {
	return Parse(bytes.NewReader(b))
}

// Entries returns every Allow/Disallow rule across all groups in file order,
// deduplicated by (allow, path).
func (r *Robots) Entries() []Rule {
	if r == nil {
		return nil
	}
	type key struct {
		allow bool
		path  string
	}
	seen := make(map[key]struct{})
	var out []Rule
	for _, g := range r.Groups {
		for _, rule := range g.Rules {
			k := key{rule.Allow, rule.Path}
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			out = append(out, rule)
		}
	}
	return out
}

// Matcher evaluates a compiled set of rules against URL paths.
type Matcher struct {
	rules []compiledRule
}

type compiledRule struct {
	allow  bool
	re     *regexp.Regexp
	length int
}

// Matcher selects the rules that apply to userAgent ("gospider" by default in
// the crawler). Groups naming a matching product token take precedence over the
// "*" group. Rules with the longest matching pattern win; on a tie Allow wins.
func (r *Robots) Matcher(userAgent string) *Matcher {
	if r == nil {
		return &Matcher{}
	}
	ua := strings.ToLower(strings.TrimSpace(userAgent))
	var specific, wildcard []Group
	for _, g := range r.Groups {
		isSpecific, isWild := false, false
		for _, token := range g.UserAgents {
			t := strings.ToLower(strings.TrimSpace(token))
			if t == "" {
				continue
			}
			if t == "*" {
				isWild = true
				continue
			}
			if ua == t || strings.HasPrefix(ua, t+"/") || strings.HasPrefix(ua, t+" ") {
				isSpecific = true
			}
		}
		if isSpecific {
			specific = append(specific, g)
		} else if isWild {
			wildcard = append(wildcard, g)
		}
	}
	chosen := specific
	if len(chosen) == 0 {
		chosen = wildcard
	}
	m := &Matcher{}
	for _, g := range chosen {
		for _, rule := range g.Rules {
			if re, length, ok := compileRule(rule.Path); ok {
				m.rules = append(m.rules, compiledRule{allow: rule.Allow, re: re, length: length})
			}
		}
	}
	return m
}

// Allowed reports whether path is allowed by the compiled rules. An empty
// Matcher allows everything.
func (m *Matcher) Allowed(path string) bool {
	if m == nil || len(m.rules) == 0 {
		return true
	}
	if path == "" {
		path = "/"
	}
	bestLen := -1
	allowed := true
	for _, r := range m.rules {
		if !r.re.MatchString(path) {
			continue
		}
		if r.length > bestLen || (r.length == bestLen && r.allow) {
			bestLen = r.length
			allowed = r.allow
		}
	}
	return allowed
}

// compileRule converts a robots path pattern (supporting * and a trailing $)
// to an anchored regular expression. The returned length is the original
// pattern length used for longest-match precedence.
func compileRule(pattern string) (*regexp.Regexp, int, bool) {
	if pattern == "" {
		return nil, 0, false
	}
	p := pattern
	anchored := strings.HasSuffix(p, "$")
	if anchored {
		p = strings.TrimSuffix(p, "$")
	}
	parts := strings.Split(p, "*")
	var b strings.Builder
	b.WriteByte('^')
	for i, part := range parts {
		if i > 0 {
			b.WriteString(".*")
		}
		b.WriteString(regexp.QuoteMeta(part))
	}
	if anchored {
		b.WriteByte('$')
	} else {
		b.WriteString(".*")
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, 0, false
	}
	return re, len(pattern), true
}
