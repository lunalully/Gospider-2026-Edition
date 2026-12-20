package main

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Flag group names shown in --help, in display order.
const (
	groupTarget      = "Target Configuration"
	groupCrawling    = "Crawling Behavior"
	groupConcurrency = "Concurrency"
	groupHTTP        = "HTTP Configuration"
	groupAuth        = "Authentication"
	groupFiltering   = "Filtering"
	groupJS          = "JavaScript Discovery"
	groupOutput      = "Output"
	groupDebug       = "Debugging"
)

var groupOrder = []string{
	groupTarget, groupCrawling, groupConcurrency, groupHTTP, groupAuth,
	groupFiltering, groupJS, groupOutput, groupDebug,
}

// cliOptions holds every CLI flag value. Legacy GoSpider v1 flags keep their
// names, shorthands and defaults.
type cliOptions struct {
	// Target Configuration.
	site      string
	sitesFile string

	// Crawling Behavior.
	depth              int
	base               bool
	sitemap            bool
	robots             bool
	respectRobots      bool
	subs               bool
	wellKnown          bool
	otherSource        bool
	includeSubs        bool
	includeOtherSource bool
	otherSourceLimit   int
	noRedirect         bool
	maxRedirects       int
	maxRequests        int

	// Concurrency.
	threads     int
	concurrent  int
	delay       int
	randomDelay int
	rateLimit   float64
	queueSize   int

	// HTTP Configuration.
	proxy       string
	userAgent   string
	timeout     int
	retries     int
	insecure    bool
	tlsMin      string
	dnsServer   string
	maxBodySize int64

	// Authentication.
	cookie  string
	headers []string
	burp    string

	// Filtering.
	blacklist          []string
	whitelist          []string
	whitelistDomain    []string
	excludeExt         []string
	includeExt         []string
	excludeContentType []string
	includeContentType []string
	discoverExternal   bool
	crawlExternal      bool
	filterLength       string

	// JavaScript Discovery.
	js         bool
	css        bool
	sourcemaps bool

	// Output.
	output        string
	outputFile    string
	format        string
	json          bool
	quiet         bool
	length        bool
	raw           bool
	deterministic bool

	// Debugging.
	debug   bool
	verbose bool
	stats   bool
	version bool
}

func (o *cliOptions) bindFlags(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.SortFlags = false

	setGroup := func(name, group string) {
		f := fs.Lookup(name)
		if f == nil {
			return
		}
		if f.Annotations == nil {
			f.Annotations = map[string][]string{}
		}
		f.Annotations["group"] = []string{group}
	}

	// --- Target Configuration ---
	fs.StringVarP(&o.site, "site", "s", "", "Site to crawl")
	setGroup("site", groupTarget)
	fs.StringVarP(&o.sitesFile, "sites", "S", "", "File containing sites to crawl (one per line, # comments allowed)")
	setGroup("sites", groupTarget)

	// --- Crawling Behavior ---
	fs.IntVarP(&o.depth, "depth", "d", 1, "Maximum crawl depth (seed = 1, each page link +1; 0 = unlimited)")
	setGroup("depth", groupCrawling)
	fs.BoolVarP(&o.base, "base", "B", false, "Disable all discovery extras and only crawl HTML content")
	setGroup("base", groupCrawling)
	fs.BoolVar(&o.sitemap, "sitemap", false, "Probe common sitemap paths and robots.txt Sitemap directives")
	setGroup("sitemap", groupCrawling)
	fs.BoolVar(&o.robots, "robots", true, "Fetch robots.txt and discover Allow/Disallow/Sitemap entries")
	setGroup("robots", groupCrawling)
	fs.BoolVar(&o.respectRobots, "respect-robots", false, "Do not crawl paths disallowed by robots.txt for 'gospider'")
	setGroup("respect-robots", groupCrawling)
	fs.BoolVarP(&o.subs, "subs", "", false, "Include subdomains of the target's registrable domain in crawl scope")
	setGroup("subs", groupCrawling)
	fs.BoolVar(&o.wellKnown, "well-known", false, "Probe common /.well-known/ endpoints")
	setGroup("well-known", groupCrawling)
	fs.BoolVarP(&o.otherSource, "other-source", "a", false, "Find URLs from passive sources (Wayback, Common Crawl, OTX, VirusTotal)")
	setGroup("other-source", groupCrawling)
	fs.BoolVarP(&o.includeSubs, "include-subs", "w", false, "Query passive sources for subdomains too (wildcard)")
	setGroup("include-subs", groupCrawling)
	fs.BoolVarP(&o.includeOtherSource, "include-other-source", "r", false, "Also emit passive-source URLs as unverified references")
	setGroup("include-other-source", groupCrawling)
	fs.IntVar(&o.otherSourceLimit, "other-source-limit", 5000, "Maximum URLs per passive provider (0 = unlimited)")
	setGroup("other-source-limit", groupCrawling)
	fs.BoolVar(&o.noRedirect, "no-redirect", false, "Do not follow HTTP redirects (redirect locations are still reported)")
	setGroup("no-redirect", groupCrawling)
	fs.IntVar(&o.maxRedirects, "max-redirects", 10, "Maximum redirects followed per chain")
	setGroup("max-redirects", groupCrawling)
	fs.IntVar(&o.maxRequests, "max-requests", 0, "Maximum crawl requests per target, including the seed (0 = unlimited)")
	setGroup("max-requests", groupCrawling)

	// --- Concurrency ---
	fs.IntVarP(&o.threads, "threads", "t", 1, "Number of targets crawled in parallel")
	setGroup("threads", groupConcurrency)
	fs.IntVarP(&o.concurrent, "concurrent", "c", 5, "Maximum concurrent requests per target (worker pool size)")
	setGroup("concurrent", groupConcurrency)
	fs.IntVarP(&o.delay, "delay", "k", 0, "Delay in seconds between request starts per target")
	setGroup("delay", groupConcurrency)
	fs.IntVarP(&o.randomDelay, "random-delay", "K", 0, "Extra random delay (0..N seconds) added to --delay per request")
	setGroup("random-delay", groupConcurrency)
	fs.Float64Var(&o.rateLimit, "rate-limit", 0, "Maximum requests per second per target (0 = unlimited)")
	setGroup("rate-limit", groupConcurrency)
	fs.IntVar(&o.queueSize, "queue-size", 256, "Bounded ready-queue capacity and scheduler backpressure watermark")
	setGroup("queue-size", groupConcurrency)

	// --- HTTP Configuration ---
	fs.StringVarP(&o.proxy, "proxy", "p", "", "Proxy URL: http://, https://, socks5:// or socks5h://")
	setGroup("proxy", groupHTTP)
	fs.StringVarP(&o.userAgent, "user-agent", "u", "web", "User-Agent: web (random desktop), mobi (random mobile) or a custom literal")
	setGroup("user-agent", groupHTTP)
	fs.IntVarP(&o.timeout, "timeout", "m", 10, "Request timeout per attempt in seconds (0 uses the default 10s)")
	setGroup("timeout", groupHTTP)
	fs.IntVar(&o.retries, "retries", 1, "Retries for transient errors, 429 and 5xx responses")
	setGroup("retries", groupHTTP)
	fs.BoolVar(&o.insecure, "insecure", false, "Disable TLS certificate verification (verification is on by default)")
	setGroup("insecure", groupHTTP)
	fs.StringVar(&o.tlsMin, "tls-min", "1.2", "Minimum TLS version: 1.0, 1.1, 1.2 or 1.3")
	setGroup("tls-min", groupHTTP)
	fs.StringVar(&o.dnsServer, "dns-server", "", "Custom DNS resolver (host or host:port, port 53 default)")
	setGroup("dns-server", groupHTTP)
	fs.Int64Var(&o.maxBodySize, "max-body-size", 10*1024*1024, "Maximum response body bytes read/processed (0 = unlimited)")
	setGroup("max-body-size", groupHTTP)

	// --- Authentication ---
	fs.StringVar(&o.cookie, "cookie", "", "Cookie header value (e.g. 'session=abc; theme=dark')")
	setGroup("cookie", groupAuth)
	fs.StringArrayVarP(&o.headers, "header", "H", nil, "Request header 'Name: value' (repeatable; later values override)")
	setGroup("header", groupAuth)
	fs.StringVar(&o.burp, "burp", "", "Load headers and cookies from a raw Burp Suite request file")
	setGroup("burp", groupAuth)

	// --- Filtering ---
	fs.StringArrayVar(&o.blacklist, "blacklist", nil, "Exclude URLs matching this regex (repeatable)")
	setGroup("blacklist", groupFiltering)
	fs.StringArrayVar(&o.whitelist, "whitelist", nil, "Only allow URLs matching this regex (repeatable; any match passes)")
	setGroup("whitelist", groupFiltering)
	fs.StringArrayVar(&o.whitelistDomain, "whitelist-domain", nil, "Additional domain allowed for crawling, including its subdomains (repeatable)")
	setGroup("whitelist-domain", groupFiltering)
	fs.StringSliceVar(&o.excludeExt, "exclude-ext", nil, "Comma-separated file extensions to exclude from output and crawling (e.g. pdf,zip)")
	setGroup("exclude-ext", groupFiltering)
	fs.StringSliceVar(&o.includeExt, "include-ext", nil, "Only crawl/emit URLs with these extensions (extensionless URLs are always allowed)")
	setGroup("include-ext", groupFiltering)
	fs.StringSliceVar(&o.excludeContentType, "exclude-content-type", nil, "Comma-separated Content-Type prefixes to drop (e.g. image/,video/)")
	setGroup("exclude-content-type", groupFiltering)
	fs.StringSliceVar(&o.includeContentType, "include-content-type", nil, "Only process responses with these Content-Type prefixes")
	setGroup("include-content-type", groupFiltering)
	fs.BoolVar(&o.discoverExternal, "discover-external", true, "Emit out-of-scope URLs as unverified references (never requests them)")
	setGroup("discover-external", groupFiltering)
	fs.BoolVar(&o.crawlExternal, "crawl-external", false, "Explicitly allow crawling out-of-scope hosts (expands scope)")
	setGroup("crawl-external", groupFiltering)
	fs.StringVarP(&o.filterLength, "filter-length", "L", "", "Suppress responses whose body length matches any listed byte count (e.g. 6871,24432)")
	setGroup("filter-length", groupFiltering)

	// --- JavaScript Discovery ---
	fs.BoolVar(&o.js, "js", true, "Fetch JavaScript/JSON/XML assets and extract endpoints, GraphQL, WebSocket and source maps")
	setGroup("js", groupJS)
	fs.BoolVar(&o.css, "css", true, "Fetch stylesheets and extract url()/@import references")
	setGroup("css", groupJS)
	fs.BoolVar(&o.sourcemaps, "sourcemaps", true, "Detect source map references and extract embedded sources (with --js)")
	setGroup("sourcemaps", groupJS)

	// --- Output ---
	fs.StringVarP(&o.output, "output", "o", "", "Output folder; writes one append-mode file per target host")
	setGroup("output", groupOutput)
	fs.StringVar(&o.outputFile, "output-file", "", "Write all results to a single file (created/truncated)")
	setGroup("output-file", groupOutput)
	fs.StringVar(&o.format, "format", "text", "Output format: text, json, jsonl or csv")
	setGroup("format", groupOutput)
	fs.BoolVar(&o.json, "json", false, "Legacy alias for --format jsonl (one JSON object per line)")
	setGroup("json", groupOutput)
	fs.BoolVarP(&o.quiet, "quiet", "q", false, "Only print verified fetched URLs, one per line (text mode)")
	setGroup("quiet", groupOutput)
	fs.BoolVarP(&o.length, "length", "l", false, "Include [len_N] response body length in text output")
	setGroup("length", groupOutput)
	fs.BoolVarP(&o.raw, "raw", "R", false, "Append raw response bodies to text output (disables quiet)")
	setGroup("raw", groupOutput)
	fs.BoolVar(&o.deterministic, "deterministic", false, "Buffer and sort results before writing for deterministic output order")
	setGroup("deterministic", groupOutput)

	// --- Debugging ---
	fs.BoolVar(&o.debug, "debug", false, "Enable debug logging on stderr")
	setGroup("debug", groupDebug)
	fs.BoolVarP(&o.verbose, "verbose", "v", false, "Enable info logging on stderr")
	setGroup("verbose", groupDebug)
	fs.BoolVar(&o.stats, "stats", false, "Print crawl statistics per target to stderr at the end")
	setGroup("stats", groupDebug)
	fs.BoolVar(&o.version, "version", false, "Print version and exit")
	setGroup("version", groupDebug)
}

// flagsForGroup returns flags in registration order grouped by annotation.
// Flags without a group annotation (cobra's automatic -h/--help) go to Debugging.
func flagsForGroup(fs *pflag.FlagSet) map[string][]*pflag.Flag {
	groups := make(map[string][]*pflag.Flag, len(groupOrder))
	fs.VisitAll(func(f *pflag.Flag) {
		group := groupDebug
		if f.Annotations != nil {
			if vals := f.Annotations["group"]; len(vals) > 0 && vals[0] != "" {
				group = vals[0]
			}
		}
		groups[group] = append(groups[group], f)
	})
	return groups
}
