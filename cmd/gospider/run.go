package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/lunalully/gospider-2026/pkg/crawler"
	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/httpx"
	"github.com/lunalully/gospider-2026/pkg/logging"
	"github.com/lunalully/gospider-2026/pkg/output"
	"github.com/lunalully/gospider-2026/pkg/passive"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
	"github.com/lunalully/gospider-2026/pkg/version"
)

// Hooks overridden in tests to avoid real third-party providers/environment.
var (
	newPassiveProviders = passive.DefaultProviders
	getenv              = os.Getenv
)

func run(cmd *cobra.Command, opts *cliOptions, args []string) error {
	stdout := cmd.OutOrStdout()
	stderr := cmd.ErrOrStderr()

	if opts.version {
		fmt.Fprintln(stdout, version.String())
		return nil
	}

	logger := logging.New(stderr, logging.LevelFromFlags(opts.debug, opts.verbose))
	cfg, err := prepareConfig(cmd, opts, args, logger)
	if err != nil {
		return err
	}
	defer cfg.stack.Close()
	defer cfg.passiveStack.Close()

	return executeCrawl(cmd, opts, cfg, logger)
}

type runConfig struct {
	targets          []string
	format           string
	timeout          time.Duration
	includePatterns  []*regexp.Regexp
	excludePatterns  []*regexp.Regexp
	whitelistDomains []string
	filterLengths    []int
	headers          http.Header
	stack            *httpx.Stack
	passiveStack     *httpx.Stack
	passiveClient    *http.Client
	providers        []passive.Provider
	mgr              *output.Manager
}

func prepareConfig(cmd *cobra.Command, opts *cliOptions, args []string, logger *slog.Logger) (*runConfig, error) {
	// ---- numeric/flag validation ----
	if opts.depth < 0 {
		return nil, usageErrf("invalid --depth %d: must be >= 0", opts.depth)
	}
	if opts.concurrent < 1 {
		return nil, usageErrf("invalid --concurrent %d: must be >= 1", opts.concurrent)
	}
	if opts.threads < 1 {
		return nil, usageErrf("invalid --threads %d: must be >= 1", opts.threads)
	}
	if opts.timeout < 0 {
		return nil, usageErrf("invalid --timeout %d: must be >= 0", opts.timeout)
	}
	if opts.retries < 0 {
		return nil, usageErrf("invalid --retries %d: must be >= 0", opts.retries)
	}
	if opts.maxBodySize < 0 {
		return nil, usageErrf("invalid --max-body-size %d: must be >= 0", opts.maxBodySize)
	}
	if opts.delay < 0 || opts.randomDelay < 0 {
		return nil, usageErrf("invalid delay: --delay and --random-delay must be >= 0")
	}
	if opts.rateLimit < 0 {
		return nil, usageErrf("invalid --rate-limit %v: must be >= 0", opts.rateLimit)
	}
	if opts.queueSize < 1 {
		return nil, usageErrf("invalid --queue-size %d: must be >= 1", opts.queueSize)
	}
	if opts.maxRequests < 0 {
		return nil, usageErrf("invalid --max-requests %d: must be >= 0", opts.maxRequests)
	}
	if opts.maxRedirects < 0 {
		return nil, usageErrf("invalid --max-redirects %d: must be >= 0", opts.maxRedirects)
	}
	if opts.otherSourceLimit < 0 {
		return nil, usageErrf("invalid --other-source-limit %d: must be >= 0", opts.otherSourceLimit)
	}
	timeoutSec := opts.timeout
	if timeoutSec == 0 {
		// Legacy compatible: 0 falls back to the 10 second default.
		timeoutSec = 10
	}

	// ---- base mode disables every discovery extra ----
	if opts.base {
		opts.js = false
		opts.css = false
		opts.sourcemaps = false
		opts.robots = false
		opts.respectRobots = false
		opts.sitemap = false
		opts.wellKnown = false
		opts.otherSource = false
		opts.includeOtherSource = false
		opts.includeSubs = false
	}

	// ---- output format combinations ----
	format := strings.ToLower(strings.TrimSpace(opts.format))
	if format == "" {
		format = output.FormatText
	}
	if opts.json {
		if cmd.Flags().Changed("format") && format != output.FormatJSONL {
			return nil, usageErrf("use either --json or --format, not both")
		}
		format = output.FormatJSONL
	}
	switch format {
	case output.FormatText, output.FormatJSON, output.FormatJSONL, output.FormatCSV:
	default:
		return nil, usageErrf("invalid --format %q: choose text, json, jsonl or csv", opts.format)
	}
	if opts.quiet {
		if format != output.FormatText {
			return nil, usageErrf("--quiet can only be used with text output; drop --quiet or use --format without it")
		}
		if opts.raw {
			return nil, usageErrf("--quiet cannot be combined with --raw")
		}
	}
	if opts.raw && format != output.FormatText {
		return nil, usageErrf("--raw is only supported with text output")
	}

	// ---- regex filters ----
	includePatterns, err := compileRegexes(opts.whitelist, "--whitelist")
	if err != nil {
		return nil, err
	}
	excludePatterns, err := compileRegexes(opts.blacklist, "--blacklist")
	if err != nil {
		return nil, err
	}

	// ---- whitelist domains ----
	var whitelistDomains []string
	for _, raw := range opts.whitelistDomain {
		for _, part := range strings.Split(raw, ",") {
			d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(part), "."))
			if d == "" {
				continue
			}
			if strings.ContainsAny(d, ":/?#@ ") {
				return nil, usageErrf("invalid --whitelist-domain %q: expected a hostname such as example.com", part)
			}
			whitelistDomains = append(whitelistDomains, d)
		}
	}

	// ---- legacy --filter-length ----
	var filterLengths []int
	if s := strings.TrimSpace(opts.filterLength); s != "" {
		for _, part := range strings.Split(s, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			n, err := strconv.Atoi(part)
			if err != nil || n < 0 {
				return nil, usageErrf("invalid --filter-length value %q: expected comma-separated non-negative byte lengths", part)
			}
			filterLengths = append(filterLengths, n)
		}
	}

	// ---- headers, burp request, cookie, user-agent ----
	flagHeaders, err := httpx.ParseHeaders(opts.headers)
	if err != nil {
		return nil, usageError{err: err}
	}
	headers := make(http.Header)
	if opts.burp != "" {
		f, err := os.Open(expandHome(opts.burp))
		if err != nil {
			return nil, usageErrf("cannot open --burp file: %v", err)
		}
		br, perr := httpx.ParseBurpRequest(f)
		_ = f.Close()
		if perr != nil {
			return nil, usageErrf("%v", perr)
		}
		for k, vals := range br.Header {
			for _, v := range vals {
				headers.Add(k, v)
			}
		}
	}
	// Precedence: defaults < --burp < explicit --user-agent < --header < --cookie.
	if headers.Get("User-Agent") == "" || cmd.Flags().Changed("user-agent") {
		headers.Set("User-Agent", httpx.ResolveUserAgent(opts.userAgent))
	}
	for k, vals := range flagHeaders {
		headers.Del(k)
		for _, v := range vals {
			headers.Add(k, v)
		}
	}
	if strings.TrimSpace(opts.cookie) != "" {
		headers.Set("Cookie", strings.TrimSpace(opts.cookie))
	}
	if headers.Get("Accept") == "" {
		headers.Set("Accept", "*/*")
	}

	// ---- targets ----
	rawTargets := make([]string, 0, 4)
	if s := strings.TrimSpace(opts.site); s != "" {
		rawTargets = append(rawTargets, s)
	}
	if opts.sitesFile != "" {
		lines, err := readLinesFile(expandHome(opts.sitesFile), true)
		if err != nil {
			return nil, usageErrf("cannot read --sites file: %v", err)
		}
		rawTargets = append(rawTargets, lines...)
	}
	rawTargets = append(rawTargets, args...)
	stdinLines, err := readStdinTargets(cmd.InOrStdin())
	if err != nil {
		return nil, usageErrf("cannot read stdin: %v", err)
	}
	rawTargets = append(rawTargets, stdinLines...)
	if len(rawTargets) == 0 {
		return nil, usageErrf("no targets: use --site/-s, --sites/-S, positional targets, or pipe targets on stdin")
	}
	targets := make([]string, 0, len(rawTargets))
	seenTargets := make(map[string]struct{}, len(rawTargets))
	for _, raw := range rawTargets {
		raw = strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		norm, err := urlutil.NormalizeTarget(raw)
		if err != nil {
			return nil, usageErrf("invalid target %q: %v", raw, err)
		}
		if _, dup := seenTargets[norm]; dup {
			continue
		}
		seenTargets[norm] = struct{}{}
		targets = append(targets, norm)
	}
	if len(targets) == 0 {
		return nil, usageErrf("no valid targets found")
	}

	// ---- TLS / proxy validation and shared stacks ----
	tlsMin, err := httpx.ParseTLSVersion(opts.tlsMin)
	if err != nil {
		return nil, usageError{err: err}
	}
	stack, err := httpx.New(httpx.Options{
		Proxy:         opts.proxy,
		Insecure:      opts.insecure,
		TLSMinVersion: tlsMin,
		DNSServer:     opts.dnsServer,
		Headers:       headers,
	})
	if err != nil {
		return nil, usageError{err: err}
	}
	passiveHeaders := make(http.Header)
	passiveHeaders.Set("User-Agent", httpx.DefaultUserAgent())
	passiveHeaders.Set("Accept", "*/*")
	passiveStack, err := httpx.New(httpx.Options{
		Proxy:         opts.proxy,
		Insecure:      opts.insecure,
		TLSMinVersion: tlsMin,
		DNSServer:     opts.dnsServer,
		Headers:       passiveHeaders,
	})
	if err != nil {
		stack.Close()
		return nil, usageError{err: err}
	}
	timeout := time.Duration(timeoutSec) * time.Second
	passiveTimeout := timeout
	if passiveTimeout < 30*time.Second {
		passiveTimeout = 30 * time.Second
	}
	passiveClient := passiveStack.Client()
	passiveClient.Timeout = passiveTimeout

	// ---- passive providers ----
	var providers []passive.Provider
	if opts.otherSource {
		vtKey := getenv("VT_API_KEY")
		providers = newPassiveProviders(vtKey)
		if vtKey == "" {
			logger.Info("VT_API_KEY is not set; VirusTotal provider disabled")
		}
	}

	// ---- output manager ----
	mgr := output.New(stdoutOf(cmd), output.Options{
		Format:        format,
		Quiet:         opts.quiet,
		Length:        opts.length,
		Raw:           opts.raw,
		Deterministic: opts.deterministic,
	}, logger)
	if opts.output != "" {
		if err := mgr.SetFolder(expandHome(opts.output)); err != nil {
			stack.Close()
			passiveStack.Close()
			return nil, err
		}
	}
	if opts.outputFile != "" {
		if err := mgr.SetOutputFile(expandHome(opts.outputFile)); err != nil {
			stack.Close()
			passiveStack.Close()
			return nil, err
		}
	}

	if opts.insecure {
		logger.Info("TLS certificate verification disabled (--insecure)")
	}
	if opts.base {
		logger.Debug("base mode: JavaScript, CSS, source maps, robots, sitemap, well-known and passive discovery disabled")
	}
	if opts.crawlExternal {
		logger.Info("crawling external domains is enabled (--crawl-external)")
	}

	return &runConfig{
		targets:          targets,
		format:           format,
		timeout:          timeout,
		includePatterns:  includePatterns,
		excludePatterns:  excludePatterns,
		whitelistDomains: whitelistDomains,
		filterLengths:    filterLengths,
		headers:          headers,
		stack:            stack,
		passiveStack:     passiveStack,
		passiveClient:    passiveClient,
		providers:        providers,
		mgr:              mgr,
	}, nil
}

func stdoutOf(cmd *cobra.Command) io.Writer {
	return cmd.OutOrStdout()
}

func executeCrawl(cmd *cobra.Command, opts *cliOptions, cfg *runConfig, logger *slog.Logger) error {
	stderr := cmd.ErrOrStderr()

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runCtx, cancel := context.WithCancel(sigCtx)
	defer cancel()
	// After the first signal (or output error), restore default signal handling
	// so a second Ctrl-C terminates immediately.
	go func() {
		<-runCtx.Done()
		stop()
	}()

	resultsCh := make(chan *result.Result, 1024)
	var outErr error
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		for res := range resultsCh {
			if outErr != nil {
				continue
			}
			if err := cfg.mgr.Handle(res); err != nil {
				outErr = err
				cancel()
			}
		}
		if err := cfg.mgr.Close(); err != nil && outErr == nil {
			outErr = err
		}
	}()

	type targetJob struct {
		idx  int
		seed string
	}
	jobs := make(chan targetJob)
	statsList := make([]crawler.Stats, len(cfg.targets))
	started := make([]bool, len(cfg.targets))

	var wg sync.WaitGroup
	workerCount := opts.threads
	if workerCount > len(cfg.targets) {
		workerCount = len(cfg.targets)
	}
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if runCtx.Err() != nil {
					return
				}
				started[j.idx] = true
				runTarget(runCtx, j.seed, opts, cfg, logger, resultsCh, &statsList[j.idx])
			}
		}()
	}

feed:
	for i, t := range cfg.targets {
		select {
		case jobs <- targetJob{idx: i, seed: t}:
		case <-runCtx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	close(resultsCh)
	<-outDone

	if opts.stats {
		printStats(stderr, statsList, started)
	}
	if outErr != nil {
		if errors.Is(outErr, syscall.EPIPE) {
			return nil
		}
		return outErr
	}
	if sigCtx.Err() != nil {
		return interruptedError{}
	}
	return nil
}

func runTarget(ctx context.Context, seed string, opts *cliOptions, cfg *runConfig, logger *slog.Logger, resultsCh chan<- *result.Result, stats *crawler.Stats) {
	u, err := url.Parse(seed)
	if err != nil {
		logger.Error("invalid target", "target", seed, "err", err)
		return
	}
	f, err := filter.New(filter.Config{
		RootHost:            u.Hostname(),
		RootDomain:          urlutil.RegistrableDomain(u.Hostname()),
		IncludeSubdomains:   opts.subs,
		WhitelistDomains:    cfg.whitelistDomains,
		IncludePatterns:     cfg.includePatterns,
		ExcludePatterns:     cfg.excludePatterns,
		IncludeExtensions:   opts.includeExt,
		ExcludeExtensions:   opts.excludeExt,
		ExcludeContentTypes: opts.excludeContentType,
		IncludeContentTypes: opts.includeContentType,
		DiscoverExternal:    opts.discoverExternal,
		CrawlExternal:       opts.crawlExternal,
		MaxDepth:            opts.depth,
	})
	if err != nil {
		logger.Error("invalid filter configuration", "target", seed, "err", err)
		return
	}
	maxRedirects := opts.maxRedirects
	if opts.noRedirect {
		maxRedirects = 0
	}
	c, err := crawler.New(crawler.Options{
		Seed:                      seed,
		Workers:                   opts.concurrent,
		QueueSize:                 opts.queueSize,
		MaxDepth:                  opts.depth,
		MaxRequests:               opts.maxRequests,
		MaxBodySize:               opts.maxBodySize,
		Delay:                     time.Duration(opts.delay) * time.Second,
		RandomDelay:               time.Duration(opts.randomDelay) * time.Second,
		RateLimit:                 opts.rateLimit,
		Timeout:                   cfg.timeout,
		Retries:                   opts.retries,
		MaxRedirects:              maxRedirects,
		EnableJS:                  opts.js,
		EnableCSS:                 opts.css,
		EnableSourceMaps:          opts.sourcemaps,
		Robots:                    opts.robots,
		RespectRobots:             opts.respectRobots,
		Sitemap:                   opts.sitemap,
		WellKnown:                 opts.wellKnown,
		OtherSource:               opts.otherSource,
		IncludeOtherSourceResults: opts.includeOtherSource,
		OtherSourceIncludeSubs:    opts.includeSubs,
		OtherSourceLimit:          opts.otherSourceLimit,
		Providers:                 cfg.providers,
		Filter:                    f,
		Stack:                     cfg.stack,
		PassiveClient:             cfg.passiveClient,
		Logger:                    logger,
		FilterLengths:             cfg.filterLengths,
		Raw:                       opts.raw,
		OnResult: func(res *result.Result) {
			resultsCh <- res
		},
	})
	if err != nil {
		logger.Error("cannot start crawler", "target", seed, "err", err)
		return
	}
	logger.Info("crawling", "target", seed, "workers", opts.concurrent, "depth", opts.depth)
	runErr := c.Run(ctx)
	st := c.Stats()
	*stats = st
	if runErr != nil && !errors.Is(runErr, context.Canceled) && !errors.Is(runErr, context.DeadlineExceeded) {
		logger.Error("crawl error", "target", seed, "err", runErr)
		return
	}
	logger.Info("crawl finished", "target", seed, "requests", st.Requests, "tasks", st.Tasks,
		"results", st.Results, "errors", st.Errors, "duration", st.Duration.Round(time.Millisecond).String())
}

func printStats(w io.Writer, list []crawler.Stats, started []bool) {
	var total crawler.Stats
	n := 0
	for i, st := range list {
		if !started[i] {
			continue
		}
		n++
		fmt.Fprintf(w, "target=%s requests=%d tasks=%d results=%d errors=%d retries=%d bytes=%d duration=%s rps=%.1f\n",
			st.Target, st.Requests, st.Tasks, st.Results, st.Errors, st.Retries, st.BytesRead,
			st.Duration.Round(time.Millisecond), st.RPS())
		total.Requests += st.Requests
		total.Tasks += st.Tasks
		total.Results += st.Results
		total.Errors += st.Errors
		total.Retries += st.Retries
		total.BytesRead += st.BytesRead
		total.Duration += st.Duration
	}
	if n > 1 {
		fmt.Fprintf(w, "total requests=%d tasks=%d results=%d errors=%d retries=%d bytes=%d duration=%s rps=%.1f\n",
			total.Requests, total.Tasks, total.Results, total.Errors, total.Retries, total.BytesRead,
			total.Duration.Round(time.Millisecond), total.RPS())
	}
}

func compileRegexes(list []string, flagName string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(list))
	for _, raw := range list {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		re, err := regexp.Compile(raw)
		if err != nil {
			return nil, usageErrf("invalid %s regex %q: %v", flagName, raw, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func readLinesFile(path string, skipComments bool) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || (skipComments && strings.HasPrefix(line, "#")) {
			continue
		}
		out = append(out, line)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// readStdinTargets reads piped targets. When stdin is an interactive terminal
// (character device) nothing is read so the command does not block.
func readStdinTargets(r io.Reader) ([]string, error) {
	if r == nil {
		return nil, nil
	}
	if f, ok := r.(*os.File); ok {
		st, err := f.Stat()
		if err != nil {
			return nil, nil
		}
		if st.Mode()&os.ModeCharDevice != 0 {
			return nil, nil
		}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var out []string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
