// Package result defines the unified finding model emitted by GoSpider.
//
// Every output format (text, JSON, JSON Lines, CSV) is rendered from a Result.
// The struct keeps the legacy GoSpider JSON keys (input, source, type, output,
// status, length) for backward compatibility and adds modern reconnaissance
// fields (method, verified, content_type, redirect, depth, domain, timestamp,
// error).
package result

// Finding types (JSON "type"). Legacy values used by GoSpider v1 are preserved.
const (
	TypeURL         = "url"           // verified HTTP response
	TypeHref        = "href"          // reference found in an HTML attribute / Link header
	TypeForm        = "form"          // HTML form action
	TypeUploadForm  = "upload-form"   // HTML form containing a file input
	TypeJavaScript  = "javascript"    // JavaScript asset reference
	TypeCSS         = "css"           // URL extracted from CSS
	TypeLinkFinder  = "linkfinder"    // URL / path extracted from JavaScript, JSON or XML
	TypeGraphQL     = "graphql"       // GraphQL endpoint reference
	TypeWebSocket   = "websocket"     // ws:// or wss:// endpoint reference
	TypeSourceMap   = "sourcemap"     // source map reference or embedded source path
	TypeSubdomain   = "subdomain"     // subdomain found in a response body
	TypeAWS         = "aws"           // AWS S3 reference found in a response body
	TypeRobots      = "robots"        // entry parsed from robots.txt
	TypeSitemap     = "sitemap"       // entry parsed from a sitemap
	TypeOtherSource = "other-sources" // URL from a third-party passive provider
)

// Discovery methods (JSON "method") describe precisely how a finding was found.
const (
	MethodSeed           = "seed"
	MethodRedirect       = "redirect"
	MethodWellKnown      = "well-known"
	MethodRobotsAllow    = "robots-allow"
	MethodRobotsDisallow = "robots-disallow"
	MethodRobotsSitemap  = "robots-sitemap"
	MethodSitemap        = "sitemap"
	MethodSitemapIndex   = "sitemap-index"
	MethodWayback        = "wayback"
	MethodCommonCrawl    = "commoncrawl"
	MethodOTX            = "otx"
	MethodVirusTotal     = "virustotal"

	// HTML extraction methods.
	MethodHref              = "a-href"
	MethodAreaHref          = "area-href"
	MethodLinkHref          = "link-href"
	MethodLinkStylesheet    = "link-stylesheet"
	MethodLinkIcon          = "link-icon"
	MethodLinkManifest      = "link-manifest"
	MethodLinkCanonical     = "link-canonical"
	MethodLinkAlternate     = "link-alternate"
	MethodLinkPreload       = "link-preload"
	MethodLinkModulePreload = "link-modulepreload"
	MethodLinkPreconnect    = "link-preconnect"
	MethodScriptSrc         = "script-src"
	MethodIframeSrc         = "iframe-src"
	MethodFrameSrc          = "frame-src"
	MethodImgSrc            = "img-src"
	MethodImgSrcset         = "img-srcset"
	MethodSourceSrc         = "source-src"
	MethodSourceSrcset      = "source-srcset"
	MethodVideoSrc          = "video-src"
	MethodVideoPoster       = "video-poster"
	MethodAudioSrc          = "audio-src"
	MethodTrackSrc          = "track-src"
	MethodEmbedSrc          = "embed-src"
	MethodObjectData        = "object-data"
	MethodInputSrc          = "input-src"
	MethodFormAction        = "form-action"
	MethodFormUpload        = "form-upload"
	MethodFileInput         = "file-input"
	MethodMetaRefresh       = "meta-refresh"
	MethodLinkHeader        = "link-header"
	MethodRefreshHeader     = "refresh-header"

	// JavaScript / CSS / source map methods.
	MethodJSURL           = "js-url"
	MethodJSPath          = "js-path"
	MethodJSAPI           = "js-api"
	MethodJSEventSource   = "js-eventsource"
	MethodJSGraphQL       = "js-graphql"
	MethodJSWebSocket     = "js-websocket"
	MethodJSSourceMap     = "js-sourcemap"
	MethodSourceMapSource = "sourcemap-source"
	MethodCSSURL          = "css-url"
	MethodCSSImport       = "css-import"
	MethodCSSSourceMap    = "css-sourcemap"

	// Body grep methods.
	MethodGrepSubdomain = "grep-subdomain"
	MethodGrepAWSS3     = "grep-aws-s3"
)

// Result is a single finding emitted by the crawler.
//
// JSON keys are stable; the first six fields are the legacy GoSpider v1 keys.
type Result struct {
	// Legacy-compatible fields.
	Input      string `json:"input"`  // seed / target the finding belongs to
	Source     string `json:"source"` // seed URL, referring URL, provider token or source file URL
	Type       string `json:"type"`   // finding kind (see Type* constants)
	Output     string `json:"output"` // discovered URL or value
	StatusCode int    `json:"status"` // HTTP status code (0 when not verified)
	Length     int    `json:"length"` // response body size in bytes (0 when not verified)

	// Modern fields.
	Method      string `json:"method"`                 // precise discovery method
	Verified    bool   `json:"verified"`               // true when an HTTP request produced this URL
	ContentType string `json:"content_type,omitempty"` // normalized MIME type (verified results)
	Redirect    string `json:"redirect,omitempty"`     // Location target for 3xx responses
	Depth       int    `json:"depth"`                  // crawl depth (seed = 1)
	Domain      string `json:"domain"`                 // associated domain
	Timestamp   string `json:"timestamp"`              // RFC3339 UTC creation time
	Error       string `json:"error,omitempty"`        // reserved for error notes

	// RawBody carries the decoded response body for --raw text output.
	// It is never serialized.
	RawBody string `json:"-"`
}

// IsVerifiedURL reports whether the result represents a fetched HTTP response.
func (r *Result) IsVerifiedURL() bool {
	return r != nil && r.Verified && r.Type == TypeURL
}

// CSVColumns returns the CSV header columns in the same order used by output.CSV.
func CSVColumns() []string {
	return []string{
		"input", "source", "type", "output", "status", "length",
		"method", "verified", "content_type", "redirect", "depth", "domain",
		"timestamp", "error",
	}
}

// CSVRow returns the CSV record values matching CSVColumns.
func (r *Result) CSVRow() []string {
	return []string{
		r.Input, r.Source, r.Type, r.Output,
		itoa(r.StatusCode), itoa(r.Length),
		r.Method, boolString(r.Verified), r.ContentType, r.Redirect,
		itoa(r.Depth), r.Domain, r.Timestamp, r.Error,
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
