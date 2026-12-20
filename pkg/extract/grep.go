package extract

import (
	"regexp"
	"strings"
)

var (
	// hostnameRe matches dotted hostname-like tokens (labels separated by dots).
	hostnameRe = regexp.MustCompile(`(?i)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+`)
	labelRe    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	// awsS3Re matches virtual-hosted, path-style and s3:// bucket references.
	awsS3Re = regexp.MustCompile(`(?i)[a-z0-9][a-z0-9.-]{1,61}\.s3(?:[.-](?:dualstack[.-])?(?:website[.-])?[a-z0-9-]+)?\.amazonaws\.com(?::\d+)?|s3(?:[.-](?:dualstack[.-])?(?:website[.-])?[a-z0-9-]+)?\.amazonaws\.com/[a-z0-9._/-]+|s3://[a-z0-9][a-z0-9.-]{1,61}`)
)

// ExtractSubdomains returns unique subdomains of domain found in source,
// preserving first-seen order. The apex domain itself is not returned.
// A label-boundary suffix check prevents "evil-example.com" from matching
// "example.com".
func ExtractSubdomains(source []byte, domain string) []string {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if domain == "" {
		return nil
	}
	suffix := "." + domain
	seen := make(map[string]struct{})
	var out []string
	for _, idx := range hostnameRe.FindAllIndex(source, -1) {
		host := strings.ToLower(strings.TrimSuffix(string(source[idx[0]:idx[1]]), "."))
		// Check the character preceding the match so labels joined by dots are
		// not split into false positives (e.g. "a.b.example.com" stays whole).
		if idx[0] > 0 && source[idx[0]-1] == '.' {
			continue
		}
		if len(host) <= len(suffix) || !strings.HasSuffix(host, suffix) {
			continue
		}
		sub := strings.TrimSuffix(host, suffix)
		if sub == "" {
			continue
		}
		valid := true
		for _, label := range strings.Split(host, ".") {
			if !labelRe.MatchString(label) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		if _, dup := seen[host]; dup {
			continue
		}
		// Also ensure the labels are not purely numeric (IP-like tokens such as
		// "1.2.3.example.com" are still valid subdomains, kept intentionally).
		seen[host] = struct{}{}
		out = append(out, host)
	}
	return out
}

// ExtractAWSS3 returns unique AWS S3 bucket/host references found in source.
func ExtractAWSS3(source []byte) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, idx := range awsS3Re.FindAllIndex(source, -1) {
		start, end := idx[0], idx[1]
		// Reject prefix matches inside a longer hostname (bucket.s3.amazonaws.com.evil.com).
		if end < len(source) {
			c := source[end]
			if c == '.' || c == '-' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
				// Allow numeric port continuation only when already consumed (regex includes port).
				continue
			}
		}
		// Path-style matches should not be cut right before a longer path; the
		// regex is greedy so this is the full path.
		match := strings.ToLower(string(source[start:end]))
		if _, dup := seen[match]; dup {
			continue
		}
		seen[match] = struct{}{}
		out = append(out, match)
	}
	return out
}
