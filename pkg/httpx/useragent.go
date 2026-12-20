package httpx

import (
	"math/rand/v2"
	"strings"
)

// User-agent presets. "web" and "mobi" select a random value per client;
// any other value is used verbatim (case preserved).
var (
	webUserAgents = []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0",
		"Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
	}
	mobileUserAgents = []string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (Linux; Android 14; SM-S928B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1",
	}
)

// DefaultUserAgent returns a random desktop web user-agent.
func DefaultUserAgent() string {
	return RandomUserAgent("web")
}

// RandomUserAgent returns a random user-agent for mode ("web" or "mobi").
// Unknown modes return a web user-agent.
func RandomUserAgent(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "mobi", "mobile":
		return mobileUserAgents[rand.IntN(len(mobileUserAgents))]
	default:
		return webUserAgents[rand.IntN(len(webUserAgents))]
	}
}

// ResolveUserAgent maps the --user-agent value to the literal header value.
// "web" (also empty) and "mobi"/"mobile" pick a random preset; anything else is
// returned unchanged so custom casing is preserved.
func ResolveUserAgent(spec string) string {
	s := strings.TrimSpace(spec)
	switch strings.ToLower(s) {
	case "", "web":
		return RandomUserAgent("web")
	case "mobi", "mobile":
		return RandomUserAgent("mobi")
	default:
		return s
	}
}

// UserAgentPresets returns copies of the preset lists (useful in tests/docs).
func UserAgentPresets() (web, mobile []string) {
	return append([]string(nil), webUserAgents...), append([]string(nil), mobileUserAgents...)
}
