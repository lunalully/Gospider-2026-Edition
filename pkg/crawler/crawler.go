package crawler

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lunalully/gospider-2026/pkg/extract"
	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

type task struct {
	u         *url.URL
	depth     int
	role      filter.Role
	method    string
	source    string
	redirects int
}

type refItem struct {
	u      *url.URL
	typ    string
	method string
	source string
	role   filter.Role
	depth  int
}

type taskOutcome struct {
	task     task
	verified *result.Result
	refs     []refItem
	findings []*result.Result
	redirect *task
}

type auxOutcome struct {
	refs  []refItem
	seeds []task
}

// Run executes the crawl until the queue drains or ctx is canceled. Results are
// delivered sequentially through Options.OnResult. On cancellation Run stops
// workers, waits for them, and returns ctx.Err().
func (c *Crawler) Run(ctx context.Context) error {
	start := time.Now()
	defer func() { c.stats.durationNs.Store(int64(time.Since(start))) }()
	if c.ownStack {
		defer c.stack.Close()
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	c.client = c.stack.Client()
	c.limiter = newLimiter(c.opts.Delay, c.opts.RandomDelay, c.opts.RateLimit, uint64(start.UnixNano()))

	s := &scheduler{
		c:       c,
		seen:    make(map[string]struct{}),
		emitted: make(map[string]struct{}),
	}

	// robots.txt prelude: synchronous so rules and Sitemap directives are known
	// before any candidate is scheduled.
	var robotsSitemaps []string
	if c.opts.Robots || c.opts.RespectRobots {
		refs, sitemaps := c.preludeRobots(runCtx)
		robotsSitemaps = sitemaps
		for _, ref := range refs {
			s.considerRef(ref)
		}
	}
	if err := runCtx.Err(); err != nil {
		return err
	}

	// --well-known endpoints are verified probes, not unverified references.
	if c.opts.WellKnown {
		origin := urlutil.BaseOrigin(c.seed)
		for _, p := range wellKnownPaths {
			if u, err := urlutil.Resolve(origin, p); err == nil {
				s.scheduleSeed(task{u: u, depth: 1, role: filter.RolePage, method: result.MethodWellKnown, source: "well-known"})
			}
		}
	}

	// The seed is always requested regardless of URL filters and depth (the
	// user explicitly asked for it). It counts toward MaxRequests.
	s.seen[c.seedStr] = struct{}{}
	s.ready = append(s.ready, task{u: c.seed, depth: 1, role: filter.RolePage, method: result.MethodSeed, source: c.seedStr})
	s.pending++

	auxCh := make(chan auxOutcome, 4)
	var auxWG sync.WaitGroup
	auxCount := 0
	if c.opts.Sitemap {
		auxCount++
		auxWG.Add(1)
		go func() {
			defer auxWG.Done()
			out := c.jobSitemap(runCtx, robotsSitemaps)
			select {
			case auxCh <- out:
			case <-runCtx.Done():
			}
		}()
	}
	if c.opts.OtherSource && len(c.opts.Providers) > 0 {
		auxCount++
		auxWG.Add(1)
		go func() {
			defer auxWG.Done()
			out := c.jobOtherSources(runCtx)
			select {
			case auxCh <- out:
			case <-runCtx.Done():
			}
		}()
	}
	s.pending += auxCount

	return s.run(runCtx, auxCh, &auxWG)
}

func (c *Crawler) safeProcess(ctx context.Context, t task) (out *taskOutcome) {
	defer func() {
		if r := recover(); r != nil {
			c.logger.Error("panic while processing task", "url", t.u.String(), "panic", fmt.Sprint(r))
			out = &taskOutcome{task: t}
		}
	}()
	return c.processTask(ctx, t)
}

func (c *Crawler) processTask(ctx context.Context, t task) *taskOutcome {
	out := &taskOutcome{task: t}
	c.stats.tasks.Add(1)
	rawURL := t.u.String()
	resp, err := c.fetch(ctx, c.client, rawURL)
	if err != nil {
		if ctx.Err() == nil {
			c.stats.errors.Add(1)
			if t.method == result.MethodSeed {
				c.logger.Warn("request failed", "url", rawURL, "err", err)
			} else {
				c.logger.Debug("request failed", "url", rawURL, "err", err)
			}
		}
		return out
	}

	res := &result.Result{
		Input:       c.seedStr,
		Source:      t.source,
		Type:        result.TypeURL,
		Output:      rawURL,
		StatusCode:  resp.status,
		Length:      len(resp.body),
		Method:      t.method,
		Verified:    true,
		ContentType: resp.contentType,
		Redirect:    resp.redirectTo,
		Depth:       t.depth,
		Domain:      urlutil.RegistrableDomain(t.u.Hostname()),
		Timestamp:   c.nowString(),
	}

	if isRedirectStatus(resp.status) && resp.redirectTo != "" {
		if c.opts.Raw {
			res.RawBody = string(resp.body)
		}
		out.verified = res
		if c.opts.MaxRedirects > 0 && t.redirects < c.opts.MaxRedirects {
			if u, err := urlutil.Normalize(resp.redirectTo); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
				out.redirect = &task{
					u:         u,
					depth:     t.depth,
					role:      t.role,
					method:    result.MethodRedirect,
					source:    rawURL,
					redirects: t.redirects + 1,
				}
			}
		}
		return out
	}

	if !c.opts.Filter.AllowContentType(resp.contentType) {
		c.logger.Debug("content-type filtered", "url", rawURL, "content_type", resp.contentType)
		return out
	}
	if _, hit := c.filterLengths[len(resp.body)]; hit {
		c.logger.Debug("length filtered", "url", rawURL, "length", len(resp.body))
		return out
	}
	if c.opts.Raw {
		res.RawBody = string(resp.body)
	}
	out.verified = res

	kind := extract.DetectKind(resp.contentType, t.u, resp.body)
	ctxEx := extract.Context{
		SourceURL:        t.u,
		BaseURL:          t.u,
		SiteRoot:         urlutil.BaseOrigin(t.u),
		EnableJS:         c.opts.EnableJS,
		EnableCSS:        c.opts.EnableCSS,
		EnableSourceMaps: c.opts.EnableSourceMaps && c.opts.EnableJS,
	}
	var refs []extract.Reference
	switch kind {
	case extract.KindHTML:
		refs = c.extractRefs(kind, ctxEx, resp.body, resp.header)
	case extract.KindJS, extract.KindJSONXML:
		if c.opts.EnableJS {
			refs = c.extractRefs(kind, ctxEx, resp.body, resp.header)
		}
	case extract.KindSourceMap:
		if c.opts.EnableJS && c.opts.EnableSourceMaps {
			refs = c.extractRefs(kind, ctxEx, resp.body, resp.header)
		}
	case extract.KindCSS:
		if c.opts.EnableCSS {
			refs = c.extractRefs(kind, ctxEx, resp.body, resp.header)
		}
	case extract.KindOther:
		// Only universal extractors (Link / Refresh headers) apply.
		refs = c.extractRefs(kind, ctxEx, resp.body, resp.header)
	}
	out.refs = c.buildRefItems(t, refs)

	if c.shouldGrep(kind, resp.contentType) && len(resp.body) > 0 {
		c.collectGrep(t, resp.body, out)
	}
	return out
}

// extractRefs runs registered extractors and converts a panic in a custom
// extractor into a logged error so one malformed page never crashes the crawl.
func (c *Crawler) extractRefs(kind extract.Kind, ctx extract.Context, body []byte, header http.Header) (refs []extract.Reference) {
	defer func() {
		if r := recover(); r != nil {
			c.logger.Error("panic in extractor", "kind", kind.String(), "url", ctx.SourceURL.String(), "panic", fmt.Sprint(r))
			refs = nil
		}
	}()
	return c.registry.Extract(kind, ctx, body, header)
}

func (c *Crawler) shouldGrep(kind extract.Kind, contentType string) bool {
	if kind != extract.KindOther {
		return true
	}
	return strings.HasPrefix(contentType, "text/")
}

func (c *Crawler) collectGrep(t task, body []byte, out *taskOutcome) {
	source := t.u.String()
	for _, sub := range extract.ExtractSubdomains(body, c.opts.Filter.TargetDomain()) {
		out.findings = append(out.findings, &result.Result{
			Input:     c.seedStr,
			Source:    source,
			Type:      result.TypeSubdomain,
			Output:    sub,
			Method:    result.MethodGrepSubdomain,
			Depth:     t.depth,
			Domain:    sub,
			Timestamp: c.nowString(),
		})
	}
	for _, aws := range extract.ExtractAWSS3(body) {
		out.findings = append(out.findings, &result.Result{
			Input:     c.seedStr,
			Source:    source,
			Type:      result.TypeAWS,
			Output:    aws,
			Method:    result.MethodGrepAWSS3,
			Depth:     t.depth,
			Domain:    awsDomain(aws),
			Timestamp: c.nowString(),
		})
	}
}

func (c *Crawler) buildRefItems(parent task, refs []extract.Reference) []refItem {
	if len(refs) == 0 {
		return nil
	}
	out := make([]refItem, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	parentURL := parent.u.String()
	for _, ref := range refs {
		u, err := url.Parse(ref.URL)
		if err != nil || u.Host == "" {
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss" {
			continue
		}
		key := ref.Type + "\x00" + ref.Method + "\x00" + u.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		depth := childDepth(parent, ref)
		out = append(out, refItem{
			u:      u,
			typ:    ref.Type,
			method: ref.Method,
			source: parentURL,
			role:   ref.Role,
			depth:  depth,
		})
	}
	return out
}

// childDepth implements GoSpider's depth model: seed is 1, anything referenced
// by an HTML page adds one hop except sub-resources (JS/CSS/source maps), which
// inherit the page depth. Anything extracted from JS/CSS/inline script/style
// content inherits depth so JS-discovered endpoints are fetched at the same
// depth as GoSpider v1.
func childDepth(parent task, ref extract.Reference) int {
	if ref.InheritDepth {
		return parent.depth
	}
	if parent.role == filter.RolePage &&
		ref.Role != filter.RoleJS && ref.Role != filter.RoleCSS && ref.Role != filter.RoleSourceMap {
		return parent.depth + 1
	}
	return parent.depth
}

func awsDomain(v string) string {
	s := v
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSuffix(strings.ToLower(s), ".")
	if s == "" {
		return ""
	}
	if d := urlutil.RegistrableDomain(s); d != "" {
		return d
	}
	return s
}

// scheduler owns the ready queue, dedupe maps and pending counter. All methods
// run on the single Run goroutine.
type scheduler struct {
	c       *Crawler
	ready   []task
	pending int
	seen    map[string]struct{} // canonical URLs already accepted as crawl tasks
	emitted map[string]struct{} // emitted reference dedupe keys
}

func (c *Crawler) emitDedup(res *result.Result, emitted map[string]struct{}) bool {
	if res == nil {
		return false
	}
	key := res.Type + "\x00" + res.Method + "\x00" + res.Output
	if _, dup := emitted[key]; dup {
		return false
	}
	emitted[key] = struct{}{}
	c.emit(res)
	return true
}

// considerRef emits a discovered reference when allowed and schedules it for
// crawling when it is crawlable in scope.
func (s *scheduler) considerRef(ref refItem) {
	if ref.u == nil {
		return
	}
	refAllowed := s.c.opts.Filter.AllowReference(ref.u)
	canCrawl := s.c.roleEnabled(ref.role) && s.c.opts.Filter.AllowCrawl(ref.u, ref.depth, ref.role) && s.c.robotsAllowed(ref.u)
	if !refAllowed && !canCrawl {
		return
	}
	if refAllowed {
		res := &result.Result{
			Input:     s.c.seedStr,
			Source:    ref.source,
			Type:      ref.typ,
			Output:    ref.u.String(),
			Method:    ref.method,
			Verified:  false,
			Depth:     ref.depth,
			Domain:    urlutil.RegistrableDomain(ref.u.Hostname()),
			Timestamp: s.c.nowString(),
		}
		s.c.emitDedup(res, s.emitted)
	}
	if canCrawl {
		s.scheduleTask(task{u: ref.u, depth: ref.depth, role: ref.role, method: ref.method, source: ref.source})
	}
}

// scheduleSeed schedules an explicit auxiliary task (redirect target, well-known
// probe, passive seed) subject to scope, depth, role, robots and request budget.
func (s *scheduler) scheduleSeed(t task) {
	if t.u == nil {
		return
	}
	if !s.c.roleEnabled(t.role) {
		return
	}
	if !s.c.opts.Filter.AllowCrawl(t.u, t.depth, t.role) {
		return
	}
	if !s.c.robotsAllowed(t.u) {
		return
	}
	s.scheduleTask(t)
}

func (s *scheduler) scheduleTask(t task) {
	key := t.u.String()
	if _, dup := s.seen[key]; dup {
		return
	}
	if s.c.opts.MaxRequests > 0 && len(s.seen) >= s.c.opts.MaxRequests {
		s.c.logger.Debug("max requests reached", "max_requests", s.c.opts.MaxRequests)
		return
	}
	s.seen[key] = struct{}{}
	s.ready = append(s.ready, t)
	s.pending++
}

func (s *scheduler) applyAux(ao auxOutcome) {
	for _, ref := range ao.refs {
		s.considerRef(ref)
	}
	for _, seed := range ao.seeds {
		s.scheduleSeed(seed)
	}
}

func (s *scheduler) handleOutcome(out *taskOutcome) {
	if out == nil {
		return
	}
	if out.verified != nil {
		s.c.emit(out.verified)
	}
	for _, f := range out.findings {
		s.c.emitDedup(f, s.emitted)
	}
	for _, ref := range out.refs {
		s.considerRef(ref)
	}
	if out.redirect != nil {
		s.scheduleSeed(*out.redirect)
	}
}

// run is the single-owner scheduler loop. It feeds a bounded task channel to a
// fixed pool of workers, receives task outcomes, and applies backpressure by
// pausing outcome/aux reads when the ready queue reaches QueueSize.
func (s *scheduler) run(ctx context.Context, auxCh <-chan auxOutcome, auxWG *sync.WaitGroup) error {
	c := s.c
	taskCh := make(chan task, c.opts.QueueSize)
	outcomeCh := make(chan *taskOutcome, c.opts.Workers*2)

	var workers sync.WaitGroup
	for i := 0; i < c.opts.Workers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case t, ok := <-taskCh:
					if !ok {
						return
					}
					out := c.safeProcess(ctx, t)
					select {
					case outcomeCh <- out:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}

	maxReady := c.opts.QueueSize
	if maxReady < 1 {
		maxReady = 1
	}

loop:
	for s.pending > 0 {
		// Backpressure: while the ready queue is at/above the watermark,
		// prioritise handing tasks to workers without blocking. If the task
		// channel is full, workers are saturated (possibly blocked sending
		// outcomes), so accept one outcome/aux result to guarantee progress
		// instead of deadlocking on a full task channel.
		if len(s.ready) >= maxReady {
			select {
			case taskCh <- s.ready[0]:
				s.ready = s.ready[1:]
				continue
			default:
			}
			select {
			case <-ctx.Done():
				break loop
			case out := <-outcomeCh:
				s.pending--
				s.handleOutcome(out)
			case ao := <-auxCh:
				s.pending--
				s.applyAux(ao)
			}
			continue
		}

		var taskSend chan<- task
		var next task
		if len(s.ready) > 0 {
			taskSend = taskCh
			next = s.ready[0]
		}
		select {
		case <-ctx.Done():
			break loop
		case taskSend <- next:
			s.ready = s.ready[1:]
		case out := <-outcomeCh:
			s.pending--
			s.handleOutcome(out)
		case ao := <-auxCh:
			s.pending--
			s.applyAux(ao)
		}
	}

	close(taskCh)
	workers.Wait()
	if auxWG != nil {
		auxWG.Wait()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}
