package crawler

import (
	"context"
	"net/url"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/passive"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/robots"
	"github.com/lunalully/gospider-2026/pkg/sitemap"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

const (
	maxSitemapFiles   = 20
	maxSitemapEntries = 10000
	sitemapBodyLimit  = 64 << 20
)

// wellKnownPaths are probed (depth 1, verified) when --well-known is enabled.
var wellKnownPaths = []string{
	"/.well-known/security.txt",
	"/.well-known/change-password",
	"/.well-known/openid-configuration",
	"/.well-known/assetlinks.json",
	"/.well-known/apple-app-site-association",
	"/.well-known/webfinger",
	"/.well-known/nodeinfo",
	"/.well-known/host-meta",
	"/.well-known/mta-sts.txt",
	"/.well-known/gpc.json",
}

// sitemapProbePaths are tried (depth 1, verified) when --sitemap is enabled.
// The first twelve match GoSpider v1; gzip variants and modern names are added.
var sitemapProbePaths = []string{
	"/sitemap.xml",
	"/sitemap_news.xml",
	"/sitemap_index.xml",
	"/sitemap-index.xml",
	"/sitemapindex.xml",
	"/sitemap-news.xml",
	"/post-sitemap.xml",
	"/page-sitemap.xml",
	"/portfolio-sitemap.xml",
	"/home_slider-sitemap.xml",
	"/category-sitemap.xml",
	"/author-sitemap.xml",
	"/sitemap.xml.gz",
	"/sitemap_index.xml.gz",
}

// preludeRobots fetches and parses robots.txt synchronously so Sitemap
// directives and the optional politeness matcher are known before scheduling.
func (c *Crawler) preludeRobots(ctx context.Context) ([]refItem, []string) {
	origin := urlutil.BaseOrigin(c.seed)
	robotsURL := origin.String() + "/robots.txt"
	resp, err := c.fetch(ctx, c.client, robotsURL)
	if err != nil {
		if ctx.Err() == nil {
			c.logger.Debug("robots.txt fetch failed", "url", robotsURL, "err", err)
		}
		return nil, nil
	}
	if resp.status != 200 {
		c.logger.Debug("robots.txt not found", "url", robotsURL, "status", resp.status)
		return nil, nil
	}
	parsed, err := robots.ParseBytes(resp.body)
	if err != nil {
		c.logger.Debug("robots.txt parse failed", "url", robotsURL, "err", err)
		return nil, nil
	}
	if c.opts.RespectRobots {
		c.robotsMatcher = parsed.Matcher("gospider")
	}
	if !c.opts.Robots {
		return nil, nil
	}

	rootBase := &url.URL{Scheme: origin.Scheme, Host: origin.Host, Path: "/"}
	var refs []refItem
	var sitemaps []string
	for _, rule := range parsed.Entries() {
		raw := strings.TrimSpace(rule.Path)
		if raw == "" {
			continue
		}
		u, err := urlutil.Resolve(rootBase, raw)
		if err != nil {
			c.logger.Debug("robots: skipping unparsable rule", "rule", raw, "err", err)
			continue
		}
		method := result.MethodRobotsAllow
		if !rule.Allow {
			method = result.MethodRobotsDisallow
		}
		role := filter.RolePage
		if strings.ContainsAny(raw, "*$") {
			// Wildcard / anchored rules are reported but cannot be requested.
			role = filter.RoleRef
		}
		refs = append(refs, refItem{u: u, typ: result.TypeRobots, method: method, source: robotsURL, role: role, depth: 1})
	}
	for _, sm := range parsed.Sitemaps {
		u, err := urlutil.Resolve(rootBase, sm)
		if err != nil {
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		s := u.String()
		sitemaps = append(sitemaps, s)
		refs = append(refs, refItem{u: u, typ: result.TypeRobots, method: result.MethodRobotsSitemap, source: robotsURL, role: filter.RoleRef, depth: 1})
	}
	return refs, sitemaps
}

func (c *Crawler) robotsAllowed(u *url.URL) bool {
	if c.robotsMatcher == nil {
		return true
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	return c.robotsMatcher.Allowed(p)
}

// jobSitemap probes common sitemap locations plus robots Sitemap directives.
// Sitemap index documents are followed (bounded), URL entries are emitted as
// sitemap references and scheduled at depth 1 like GoSpider v1.
func (c *Crawler) jobSitemap(ctx context.Context, fromRobots []string) auxOutcome {
	var out auxOutcome
	origin := urlutil.BaseOrigin(c.seed)
	rootBase := &url.URL{Scheme: origin.Scheme, Host: origin.Host, Path: "/"}
	rootStr := origin.String()

	queue := make([]string, 0, len(sitemapProbePaths)+len(fromRobots))
	queued := make(map[string]struct{})
	add := func(raw string) {
		u, err := urlutil.Resolve(rootBase, raw)
		if err != nil {
			return
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return
		}
		// Strict scope: sitemap documents (including robots Sitemap directives
		// and nested sitemap index entries) are only fetched when the URL is
		// allowed by the target filter. External sitemap URLs are still emitted
		// as unverified references by the caller.
		if !c.opts.Filter.AllowCrawl(u, 1, filter.RolePage) {
			return
		}
		s := u.String()
		if _, dup := queued[s]; dup {
			return
		}
		queued[s] = struct{}{}
		queue = append(queue, s)
	}
	for _, p := range sitemapProbePaths {
		add(rootStr + p)
	}
	for _, s := range fromRobots {
		add(s)
	}

	fetched, entries := 0, 0
	for len(queue) > 0 && fetched < maxSitemapFiles && entries < maxSitemapEntries {
		if ctx.Err() != nil {
			break
		}
		rawURL := queue[0]
		queue = queue[1:]
		baseU, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		if !c.robotsAllowed(baseU) {
			c.logger.Debug("sitemap: skipped by robots rules", "url", rawURL)
			continue
		}
		resp, err := c.fetch(ctx, c.client, rawURL)
		if err != nil {
			if ctx.Err() == nil {
				c.logger.Debug("sitemap: fetch failed", "url", rawURL, "err", err)
			}
			continue
		}
		if resp.status != 200 {
			c.logger.Debug("sitemap: not found", "url", rawURL, "status", resp.status)
			continue
		}
		limit := c.opts.MaxBodySize
		if limit <= 0 {
			limit = sitemapBodyLimit
		}
		data, err := sitemap.DecompressIfGzip(resp.body, limit)
		if err != nil {
			c.logger.Debug("sitemap: decompress failed", "url", rawURL, "err", err)
			continue
		}
		doc, err := sitemap.ParseBytes(data)
		if err != nil {
			c.logger.Debug("sitemap: parse failed", "url", rawURL, "err", err)
			continue
		}
		fetched++
		if doc.IsIndex {
			for _, loc := range doc.Sitemaps {
				if entries >= maxSitemapEntries {
					break
				}
				u, err := urlutil.Resolve(baseU, loc)
				if err != nil {
					continue
				}
				if u.Scheme != "http" && u.Scheme != "https" {
					continue
				}
				out.refs = append(out.refs, refItem{u: u, typ: result.TypeSitemap, method: result.MethodSitemapIndex, source: rawURL, role: filter.RoleRef, depth: 1})
				if fetched+len(queue) < maxSitemapFiles {
					add(u.String())
				}
			}
			continue
		}
		c.logger.Debug("sitemap: parsed", "url", rawURL, "entries", len(doc.URLs))
		for _, entry := range doc.URLs {
			if entries >= maxSitemapEntries {
				break
			}
			u, err := urlutil.Resolve(baseU, entry.Loc)
			if err != nil {
				continue
			}
			if u.Scheme != "http" && u.Scheme != "https" {
				continue
			}
			out.refs = append(out.refs, refItem{u: u, typ: result.TypeSitemap, method: result.MethodSitemap, source: rawURL, role: filter.RolePage, depth: 1})
			entries++
		}
	}
	return out
}

// jobOtherSources queries passive providers and turns results into references
// (-r) and/or crawl seeds (GoSpider v1 crawled them even without -r).
func (c *Crawler) jobOtherSources(ctx context.Context) auxOutcome {
	var out auxOutcome
	queryDomain := strings.ToLower(c.seed.Hostname())
	if c.opts.OtherSourceIncludeSubs {
		if d := c.opts.Filter.TargetDomain(); d != "" {
			queryDomain = d
		}
	}
	res := passive.FetchAll(ctx, c.passiveClient, queryDomain, c.opts.OtherSourceIncludeSubs, c.opts.OtherSourceLimit, c.opts.Providers)
	for _, e := range res.Errors {
		c.logger.Info("passive provider failed", "provider", e.Provider, "err", e.Err)
	}
	for _, raw := range res.URLs {
		u, err := urlutil.Normalize(raw)
		if err != nil {
			c.logger.Debug("passive: skipping invalid URL", "url", raw, "err", err)
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		provider := res.Sources[raw]
		if provider == "" {
			provider = "other-source"
		}
		if c.opts.IncludeOtherSourceResults {
			out.refs = append(out.refs, refItem{u: u, typ: result.TypeOtherSource, method: provider, source: "other-sources", role: filter.RolePage, depth: 1})
		} else {
			out.seeds = append(out.seeds, task{u: u, depth: 1, role: filter.RolePage, method: provider, source: "other-sources"})
		}
	}
	return out
}
