package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunalully/gospider-2026/pkg/passive"
	"github.com/lunalully/gospider-2026/pkg/version"
)

type execResult struct {
	code   int
	stdout string
	stderr string
}

func runCLI(args []string, stdin string) execResult {
	var out, errBuf bytes.Buffer
	code := Execute(args, strings.NewReader(stdin), &out, &errBuf)
	return execResult{code: code, stdout: out.String(), stderr: errBuf.String()}
}

func TestHelpOutput(t *testing.T) {
	res := runCLI([]string{"--help"}, "")
	if res.code != 0 {
		t.Fatalf("--help exit code = %d, stderr=%s", res.code, res.stderr)
	}
	if res.stderr != "" {
		t.Errorf("--help wrote to stderr: %q", res.stderr)
	}
	out := res.stdout
	if !strings.Contains(out, version.String()) {
		t.Errorf("help missing version %q", version.String())
	}
	// All nine logical flag groups appear in order.
	last := -1
	for _, group := range []string{
		"Target Configuration:", "Crawling Behavior:", "Concurrency:",
		"HTTP Configuration:", "Authentication:", "Filtering:",
		"JavaScript Discovery:", "Output:", "Debugging:",
	} {
		idx := strings.Index(out, group)
		if idx < 0 {
			t.Errorf("help missing group %q", group)
			continue
		}
		if idx <= last {
			t.Errorf("group %q is out of order", group)
		}
		last = idx
	}
	// Legacy flags are all present with the same names/shorthands.
	for _, legacy := range []string{
		"-s, --site", "-S, --sites", "-p, --proxy", "-o, --output", "-u, --user-agent",
		"--cookie", "-H, --header", "--burp", "--blacklist", "--whitelist", "--whitelist-domain",
		"-L, --filter-length", "-t, --threads", "-c, --concurrent", "-d, --depth", "-k, --delay",
		"-K, --random-delay", "-m, --timeout", "-B, --base", "--js", "--sitemap", "--robots",
		"-a, --other-source", "-w, --include-subs", "-r, --include-other-source", "--subs",
		"--debug", "--json", "-v, --verbose", "-q, --quiet", "--no-redirect", "--version",
		"-l, --length", "-R, --raw",
	} {
		if !strings.Contains(out, legacy) {
			t.Errorf("help missing legacy flag %q", legacy)
		}
	}
	// Modern flags.
	for _, modern := range []string{
		"--insecure", "--tls-min", "--dns-server", "--timeout", "--retries", "--rate-limit",
		"--queue-size", "--max-requests", "--max-redirects", "--max-body-size", "--well-known",
		"--respect-robots", "--other-source-limit", "--exclude-ext", "--include-ext",
		"--exclude-content-type", "--include-content-type", "--discover-external",
		"--crawl-external", "--css", "--sourcemaps", "--format", "--output-file", "--stats",
		"--deterministic", "-h, --help",
	} {
		if !strings.Contains(out, modern) {
			t.Errorf("help missing modern flag %q", modern)
		}
	}
	for _, part := range []string{"Examples:", "nuclei", "VT_API_KEY", "Only scan systems you are explicitly authorized"} {
		if !strings.Contains(out, part) {
			t.Errorf("help missing examples content %q", part)
		}
	}
}

func TestVersionFlag(t *testing.T) {
	res := runCLI([]string{"--version"}, "")
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("--version code=%d stderr=%q", res.code, res.stderr)
	}
	if res.stdout != version.String()+"\n" {
		t.Errorf("--version output = %q, want %q", res.stdout, version.String()+"\n")
	}
}

func TestLegacyFlagSurfaceParses(t *testing.T) {
	cmd := NewRootCommand()
	legacy := []string{
		"-s", "http://example.com/", "-S", "sites.txt", "-p", "http://127.0.0.1:8080", "-o", "out",
		"-u", "web", "--cookie", "a=b", "-H", "X-Test: 1", "--burp", "req.txt",
		"--blacklist", "logout", "--whitelist", "/api", "--whitelist-domain", "example.com",
		"-L", "10,20", "-t", "2", "-c", "3", "-d", "2", "-k", "1", "-K", "2", "-m", "15",
		"-B", "--js=false", "--sitemap", "--robots=false", "-a", "-w", "-r", "--subs",
		"--debug", "--json", "-v", "-q", "--no-redirect", "--version", "-l", "-R",
	}
	if err := cmd.ParseFlags(legacy); err != nil {
		t.Fatalf("legacy flags failed to parse: %v", err)
	}
	// New flags parse too (repeatable filters included).
	cmd2 := NewRootCommand()
	modern := []string{
		"-s", "https://example.com/", "--format", "jsonl", "--insecure", "--tls-min", "1.3",
		"--dns-server", "1.1.1.1", "--retries", "2", "--rate-limit", "5.5", "--queue-size", "128",
		"--max-requests", "50", "--max-redirects", "3", "--max-body-size", "2048", "--well-known",
		"--respect-robots", "--other-source-limit", "100", "--exclude-ext", "pdf,zip",
		"--include-ext", "json", "--exclude-content-type", "image/", "--include-content-type", "text/html",
		"--discover-external=false", "--crawl-external", "--css=false", "--sourcemaps=false",
		"--output-file", "out.jsonl", "--stats", "--deterministic",
		"--whitelist", "/api/", "--whitelist", "/v2/", "--blacklist", "logout", "--blacklist", "admin",
	}
	if err := cmd2.ParseFlags(modern); err != nil {
		t.Fatalf("modern flags failed to parse: %v", err)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"no targets", nil},
		{"invalid target scheme", []string{"-s", "ftp://example.com"}},
		{"invalid target spaces", []string{"-s", "http://exa mple.com"}},
		{"invalid whitelist regex", []string{"-s", "http://example.com/", "--whitelist", "["}},
		{"invalid blacklist regex", []string{"-s", "http://example.com/", "--blacklist", "("}},
		{"header without colon", []string{"-s", "http://example.com/", "-H", "NoColon"}},
		{"header empty name", []string{"-s", "http://example.com/", "-H", ": v"}},
		{"bad format", []string{"-s", "http://example.com/", "--format", "xml"}},
		{"quiet with json", []string{"-s", "http://example.com/", "-q", "--json"}},
		{"quiet with format", []string{"-s", "http://example.com/", "-q", "--format", "csv"}},
		{"quiet with raw", []string{"-s", "http://example.com/", "-q", "--raw"}},
		{"raw with csv", []string{"-s", "http://example.com/", "--raw", "--format", "csv"}},
		{"json with format", []string{"-s", "http://example.com/", "--json", "--format", "text"}},
		{"negative depth", []string{"-s", "http://example.com/", "-d", "-1"}},
		{"zero concurrent", []string{"-s", "http://example.com/", "-c", "0"}},
		{"zero threads", []string{"-s", "http://example.com/", "-t", "0"}},
		{"negative timeout", []string{"-s", "http://example.com/", "-m", "-5"}},
		{"negative retries", []string{"-s", "http://example.com/", "--retries", "-1"}},
		{"negative body size", []string{"-s", "http://example.com/", "--max-body-size", "-1"}},
		{"zero queue size", []string{"-s", "http://example.com/", "--queue-size", "0"}},
		{"negative rate", []string{"-s", "http://example.com/", "--rate-limit", "-1"}},
		{"negative delay", []string{"-s", "http://example.com/", "-k", "-1"}},
		{"negative max requests", []string{"-s", "http://example.com/", "--max-requests", "-1"}},
		{"negative max redirects", []string{"-s", "http://example.com/", "--max-redirects", "-1"}},
		{"negative other limit", []string{"-s", "http://example.com/", "--other-source-limit", "-1"}},
		{"bad tls min", []string{"-s", "http://example.com/", "--tls-min", "SSL3"}},
		{"bad proxy scheme", []string{"-s", "http://example.com/", "-p", "ftp://127.0.0.1:21"}},
		{"bad proxy url", []string{"-s", "http://example.com/", "-p", "://bad"}},
		{"whitelist-domain with scheme", []string{"-s", "http://example.com/", "--whitelist-domain", "http://example.com"}},
		{"invalid filter length", []string{"-s", "http://example.com/", "-L", "abc"}},
		{"missing burp file", []string{"-s", "http://example.com/", "--burp", "/nonexistent/burp.txt"}},
		{"missing sites file", []string{"-s", "http://example.com/", "-S", "/nonexistent/sites.txt"}},
		{"unknown flag", []string{"--does-not-exist"}},
		{"flag needs arg", []string{"-s"}},
	}
	for _, tc := range cases {
		res := runCLI(tc.args, "")
		if res.code != 2 {
			t.Errorf("%s: exit code = %d, want 2 (stdout=%q stderr=%q)", tc.name, res.code, res.stdout, res.stderr)
			continue
		}
		if !strings.Contains(res.stderr, "Error:") || !strings.Contains(res.stderr, "Run 'gospider --help' for usage.") {
			t.Errorf("%s: stderr missing error/hint: %q", tc.name, res.stderr)
		}
		if res.stdout != "" {
			t.Errorf("%s: validation error wrote to stdout: %q", tc.name, res.stdout)
		}
	}
}

// fixtureSite returns an httptest server hosting a small deterministic site.
func fixtureSite(t *testing.T) (*httptest.Server, *hitCounter) {
	t.Helper()
	hits := &hitCounter{counts: map[string]int{}}
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.inc(r.URL.Path)
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a href="/next">next</a><script src="/app.js"></script></body></html>`))
		case "/next":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>next</body></html>`))
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`fetch("/api/v1/x");`))
		case "/api/v1/x":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("ok"))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, hits
}

type hitCounter struct {
	mu     sync.Mutex
	counts map[string]int
}

func (h *hitCounter) inc(p string) {
	h.mu.Lock()
	h.counts[p]++
	h.mu.Unlock()
}

func (h *hitCounter) get(p string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.counts[p]
}

func (h *hitCounter) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, v := range h.counts {
		n += v
	}
	return n
}

func sortedLines(s string) []string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	// insertion sort (small inputs)
	for i := 1; i < len(lines); i++ {
		for j := i; j > 0 && lines[j] < lines[j-1]; j-- {
			lines[j], lines[j-1] = lines[j-1], lines[j]
		}
	}
	return lines
}

func TestE2EQuietBaseAndFullCrawl(t *testing.T) {
	srv, hits := fixtureSite(t)
	seed := srv.URL + "/"

	// --base -q: only the seed. Base disables robots/JS, default depth 1.
	res := runCLI([]string{"-s", seed, "-B", "-q"}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	if res.stdout != seed+"\n" {
		t.Errorf("quiet base stdout = %q, want seed only", res.stdout)
	}
	if res.stderr != "" {
		t.Errorf("successful default crawl wrote logs to stderr: %q", res.stderr)
	}
	if hits.get("/robots.txt") != 0 || hits.get("/app.js") != 0 || hits.get("/next") != 0 {
		t.Errorf("base mode made unexpected requests: %v", hits.counts)
	}

	// Default flags with depth 2: robots (404), seed, next, JS and JS endpoint.
	hits.counts = map[string]int{}
	res = runCLI([]string{"-s", seed, "-q", "-d", "2", "--timeout", "5"}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	if hits.get("/robots.txt") != 1 {
		t.Errorf("robots.txt should be requested by default once, got %d", hits.get("/robots.txt"))
	}
	wantLines := sortedLines(strings.Join([]string{
		seed, seed + "next", seed + "app.js", seed + "api/v1/x",
	}, "\n"))
	gotLines := sortedLines(res.stdout)
	if strings.Join(gotLines, "\n") != strings.Join(wantLines, "\n") {
		t.Errorf("quiet crawl URLs:\n got %v\nwant %v", gotLines, wantLines)
	}
}

func TestE2EStructuredOutputs(t *testing.T) {
	srv, _ := fixtureSite(t)
	seed := srv.URL + "/"

	// Legacy --json => JSON Lines with legacy + modern keys.
	// Base mode disables fetching JS/CSS but still reports element references:
	// seed verified + href ref /next + javascript ref /app.js = 3 lines.
	res := runCLI([]string{"-s", seed, "-B", "--json"}, "")
	if res.code != 0 {
		t.Fatalf("--json exit=%d stderr=%s", res.code, res.stderr)
	}
	lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
	if len(lines) != 3 {
		t.Fatalf("--json expected 3 lines (seed + href ref + script ref), got %d: %s", len(lines), res.stdout)
	}
	var seedObj map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &seedObj); err != nil {
		t.Fatalf("invalid JSONL: %v", err)
	}
	for _, key := range []string{"input", "source", "type", "output", "status", "length", "method", "verified", "content_type", "depth", "domain", "timestamp"} {
		if _, ok := seedObj[key]; !ok {
			t.Errorf("JSONL missing key %q: %s", key, lines[0])
		}
	}
	if seedObj["type"] != "url" || seedObj["verified"] != true || seedObj["status"].(float64) != 200 || seedObj["method"] != "seed" {
		t.Errorf("unexpected seed JSON: %v", seedObj)
	}
	var nextRef map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &nextRef); err != nil {
		t.Fatalf("invalid second JSONL line: %v", err)
	}
	if nextRef["type"] != "href" || nextRef["verified"] != false || nextRef["output"] != seed+"next" || nextRef["method"] != "a-href" {
		t.Errorf("unexpected reference JSON: %v", nextRef)
	}
	var jsRef map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &jsRef); err != nil {
		t.Fatalf("invalid third JSONL line: %v", err)
	}
	if jsRef["type"] != "javascript" || jsRef["verified"] != false || jsRef["output"] != seed+"app.js" || jsRef["depth"].(float64) != 1 {
		t.Errorf("unexpected script reference JSON: %v", jsRef)
	}

	// --format json => single valid JSON array.
	res = runCLI([]string{"-s", seed, "-B", "--format", "json"}, "")
	if res.code != 0 {
		t.Fatalf("--format json exit=%d stderr=%s", res.code, res.stderr)
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(res.stdout), &arr); err != nil {
		t.Fatalf("invalid JSON array: %v\n%s", err, res.stdout)
	}
	if len(arr) != 3 {
		t.Errorf("JSON array len = %d, want 3", len(arr))
	}

	// --format jsonl.
	res = runCLI([]string{"-s", seed, "-B", "--format", "jsonl"}, "")
	if res.code != 0 || len(strings.Split(strings.TrimSpace(res.stdout), "\n")) != 3 {
		t.Errorf("jsonl output wrong: code=%d out=%q", res.code, res.stdout)
	}

	// --format csv.
	res = runCLI([]string{"-s", seed, "-B", "--format", "csv"}, "")
	if res.code != 0 {
		t.Fatalf("csv exit=%d stderr=%s", res.code, res.stderr)
	}
	recs, err := csv.NewReader(strings.NewReader(res.stdout)).ReadAll()
	if err != nil {
		t.Fatalf("invalid CSV: %v\n%s", err, res.stdout)
	}
	if len(recs) != 4 || len(recs[0]) != 14 {
		t.Fatalf("CSV shape wrong: %d rows, header=%v", len(recs), recs[0])
	}
	if recs[0][0] != "input" || recs[0][3] != "output" || recs[0][13] != "error" {
		t.Errorf("unexpected CSV header: %v", recs[0])
	}

	// Text with --length includes [len_N].
	res = runCLI([]string{"-s", seed, "-B", "-l"}, "")
	if res.code != 0 {
		t.Fatalf("-l exit=%d stderr=%s", res.code, res.stderr)
	}
	if !regexp.MustCompile(`^\[url\] - \[code-200\] - \[len_\d+\] - ` + regexp.QuoteMeta(seed) + `$`).MatchString(strings.Split(res.stdout, "\n")[0]) {
		t.Errorf("legacy text line with length wrong: %q", res.stdout)
	}

	// Text with --raw includes the raw body block.
	res = runCLI([]string{"-s", seed, "-B", "-R"}, "")
	if res.code != 0 {
		t.Fatalf("--raw exit=%d stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout, "[Raw] - \n") || !strings.Contains(res.stdout, `<a href="/next">next</a>`) {
		t.Errorf("--raw output missing block/body: %q", res.stdout)
	}
}

func TestE2EFilesLoggingAndStats(t *testing.T) {
	srv, _ := fixtureSite(t)
	seed := srv.URL + "/"
	dir := t.TempDir()

	// -o folder: per-host append file (host 127.0.0.1 -> 127_0_0_1).
	folder := filepath.Join(dir, "nested", "out")
	res := runCLI([]string{"-s", seed, "-B", "-q", "-o", folder}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	hostFile := filepath.Join(folder, "127_0_0_1")
	data, err := os.ReadFile(hostFile)
	if err != nil {
		t.Fatalf("per-host file not created: %v", err)
	}
	if string(data) != res.stdout {
		t.Errorf("per-host file = %q, stdout = %q", data, res.stdout)
	}

	// --output-file writes the same content.
	single := filepath.Join(dir, "results.txt")
	res = runCLI([]string{"-s", seed, "-B", "-q", "--output-file", single}, "")
	if res.code != 0 {
		t.Fatalf("output-file exit=%d stderr=%s", res.code, res.stderr)
	}
	data, err = os.ReadFile(single)
	if err != nil || string(data) != res.stdout {
		t.Errorf("output-file content = %q err=%v, stdout=%q", data, err, res.stdout)
	}

	// -v logs INFO to stderr, results stay on stdout.
	res = runCLI([]string{"-s", seed, "-B", "-q", "-v"}, "")
	if res.code != 0 {
		t.Fatalf("-v exit=%d", res.code)
	}
	if res.stdout != seed+"\n" {
		t.Errorf("verbose polluted stdout: %q", res.stdout)
	}
	if !strings.Contains(res.stderr, "INFO") || !strings.Contains(res.stderr, "crawling") {
		t.Errorf("verbose stderr missing info logs: %q", res.stderr)
	}

	// --debug enables DEBUG level too.
	res = runCLI([]string{"-s", seed, "-B", "-q", "--debug"}, "")
	if res.code != 0 || !strings.Contains(res.stderr, "level=INFO") && !strings.Contains(res.stderr, "INFO") {
		t.Errorf("debug run wrong: code=%d stderr=%q", res.code, res.stderr)
	}

	// --stats prints per-target counters to stderr.
	res = runCLI([]string{"-s", seed, "-B", "-q", "--stats"}, "")
	if res.code != 0 {
		t.Fatalf("--stats exit=%d stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "target="+seed) || !strings.Contains(res.stderr, "requests=1") ||
		!strings.Contains(res.stderr, "tasks=1") || !strings.Contains(res.stderr, "errors=0") ||
		!strings.Contains(res.stderr, "rps=") {
		t.Errorf("stats line wrong: %q", res.stderr)
	}
	if res.stdout != seed+"\n" {
		t.Errorf("--stats polluted stdout: %q", res.stdout)
	}
}

func TestE2ETargetsFromFileStdinPositionalAndDedupe(t *testing.T) {
	srv, hits := fixtureSite(t)
	seed := srv.URL
	dir := t.TempDir()
	sitesFile := filepath.Join(dir, "sites.txt")
	content := "\ufeff# comment line\n\n  " + seed + "/one  \n" + seed + "/one\n"
	if err := os.WriteFile(sitesFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	stdin := seed + "/two\n# ignored\n" + seed + "/three\n"
	res := runCLI([]string{"-B", "-q", "-S", sitesFile, seed + "/four"}, stdin)
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	got := sortedLines(res.stdout)
	want := sortedLines(strings.Join([]string{seed + "/one", seed + "/two", seed + "/three", seed + "/four"}, "\n"))
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("targets from file/stdin/positional:\n got %v\nwant %v", got, want)
	}
	// Duplicate /one crawled exactly once; total requests = 4 targets.
	if hits.get("/one") != 1 || hits.get("/two") != 1 || hits.get("/three") != 1 || hits.get("/four") != 1 || hits.total() != 4 {
		t.Errorf("unexpected request counts: %v", hits.counts)
	}

	// Multiple targets run in parallel with --threads and stats show a total.
	res = runCLI([]string{"-B", "-q", "-t", "2", "--stats", "--deterministic", seed + "/p1", seed + "/p2"}, "")
	if res.code != 0 {
		t.Fatalf("multi-target exit=%d stderr=%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "total requests=2") {
		t.Errorf("missing total stats line: %q", res.stderr)
	}
}

func TestE2EDeterministicOutput(t *testing.T) {
	delays := map[string]time.Duration{"/a": 30 * time.Millisecond, "/b": 5 * time.Millisecond, "/c": 15 * time.Millisecond}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d, ok := delays[r.URL.Path]; ok {
			time.Sleep(d)
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<a href="/a">a</a><a href="/b">b</a><a href="/c">c</a>`))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	seed := srv.URL + "/"
	stripTS := regexp.MustCompile(`"timestamp":"[^"]*"`)
	runOnce := func() string {
		res := runCLI([]string{"-s", seed, "-B", "--format", "jsonl", "-d", "2", "-c", "3", "--deterministic"}, "")
		if res.code != 0 {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		return stripTS.ReplaceAllString(res.stdout, `"timestamp":"T"`)
	}
	first := runOnce()
	second := runOnce()
	third := runOnce()
	if first != second || second != third {
		t.Errorf("deterministic output differed between runs:\n%s\n---\n%s\n---\n%s", first, second, third)
	}
	// Verify sorted output order (non-decreasing output values).
	var outputs []string
	for _, line := range strings.Split(strings.TrimSpace(first), "\n") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("invalid jsonl line: %v", err)
		}
		outputs = append(outputs, obj["output"].(string))
	}
	for i := 1; i < len(outputs); i++ {
		if outputs[i] < outputs[i-1] {
			t.Errorf("deterministic output not sorted at %d: %q < %q", i, outputs[i], outputs[i-1])
		}
	}
	// seed verified + 3 href references + 3 verified pages = 7 results.
	if len(outputs) != 7 {
		t.Errorf("expected 7 results, got %d: %v", len(outputs), outputs)
	}
}

func TestE2EPassiveProviderDoesNotReceiveTargetCredentials(t *testing.T) {
	var mu sync.Mutex
	var passiveHeaders http.Header
	var passiveHits int
	var targetFromPassiveHeaders http.Header
	var targetFromPassiveHits int

	providers := []passive.Provider(nil)
	var targetSrv *httptest.Server
	targetSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/from-passive" {
			mu.Lock()
			targetFromPassiveHeaders = r.Header.Clone()
			targetFromPassiveHits++
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer targetSrv.Close()
	passiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		passiveHeaders = r.Header.Clone()
		passiveHits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `[["original","timestamp"],["%s/from-passive","2025"]]`, targetSrv.URL)
	}))
	defer passiveSrv.Close()
	providers = []passive.Provider{passive.Wayback{BaseURL: passiveSrv.URL}}

	origFactory := newPassiveProviders
	newPassiveProviders = func(string) []passive.Provider { return providers }
	defer func() { newPassiveProviders = origFactory }()

	res := runCLI([]string{
		"-s", targetSrv.URL + "/", "-q", "-d", "1", "--robots=false", "--js=false", "--css=false",
		"-a", "--cookie", "session=secret", "-H", "Authorization: Bearer tok", "-H", "X-Custom: y",
		"--timeout", "5",
	}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if passiveHits != 1 {
		t.Fatalf("passive provider hits = %d, want 1", passiveHits)
	}
	for _, h := range []string{"Cookie", "Authorization", "X-Custom"} {
		if v := passiveHeaders.Get(h); v != "" {
			t.Errorf("passive provider received target credential header %s=%q", h, v)
		}
	}
	if targetFromPassiveHits != 1 {
		t.Fatalf("in-scope passive URL was not crawled: target hits=%d stdout=%q stderr=%q", targetFromPassiveHits, res.stdout, res.stderr)
	}
	if targetFromPassiveHeaders.Get("Cookie") != "session=secret" ||
		targetFromPassiveHeaders.Get("Authorization") != "Bearer tok" ||
		targetFromPassiveHeaders.Get("X-Custom") != "y" {
		t.Errorf("target credentials missing on passive-discovered crawl: %v", targetFromPassiveHeaders)
	}
	if !strings.Contains(res.stdout, targetSrv.URL+"/from-passive") {
		t.Errorf("quiet stdout missing passive-discovered URL: %q", res.stdout)
	}
}

func TestE2EBurpHeadersCookiesAndInsecureTLS(t *testing.T) {
	type seenHeaders struct {
		mu      sync.Mutex
		ua      string
		cookie  string
		auth    string
		extra   string
		counter int
	}
	seen := &seenHeaders{}
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.mu.Lock()
		seen.ua = r.Header.Get("User-Agent")
		seen.cookie = r.Header.Get("Cookie")
		seen.auth = r.Header.Get("Authorization")
		seen.extra = r.Header.Get("X-Extra")
		seen.counter++
		seen.mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>secure</html>"))
	}))
	tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsSrv.StartTLS()
	defer tlsSrv.Close()
	seed := tlsSrv.URL + "/"

	dir := t.TempDir()
	burpFile := filepath.Join(dir, "req.txt")
	burpRaw := "GET / HTTP/1.1\r\n" +
		"Host: ignored.example\r\n" +
		"User-Agent: BurpUA/1.0\r\n" +
		"Cookie: a=1; b=2\r\n" +
		"Authorization: Bearer fromburp\r\n" +
		"X-Extra: fromburp\r\n" +
		"Accept-Encoding: gzip, br\r\n" +
		"Connection: close\r\n" +
		"\r\n"
	if err := os.WriteFile(burpFile, []byte(burpRaw), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verification is on by default: self-signed TLS must fail (exit 0, warning,
	// no result).
	res := runCLI([]string{"-s", seed, "-B", "-q", "--burp", burpFile, "--retries", "0", "--timeout", "5"}, "")
	if res.code != 0 {
		t.Fatalf("self-signed failure exit=%d stderr=%s", res.code, res.stderr)
	}
	if res.stdout != "" {
		t.Errorf("self-signed TLS unexpectedly succeeded without --insecure: %q", res.stdout)
	}
	if !strings.Contains(res.stderr, "WARN") || !strings.Contains(res.stderr, "request failed") {
		t.Errorf("TLS failure warning missing: %q", res.stderr)
	}

	// Explicit --insecure + Burp import (+ explicit flag overrides).
	res = runCLI([]string{
		"-s", seed, "-B", "-q", "--insecure", "--burp", burpFile,
		"--cookie", "session=override", "-u", "CustomUA/2.0 (Case)", "-H", "X-Extra: fromflag",
		"--retries", "0", "--timeout", "5",
	}, "")
	if res.code != 0 {
		t.Fatalf("insecure exit=%d stderr=%s", res.code, res.stderr)
	}
	if res.stdout != seed+"\n" {
		t.Errorf("insecure stdout = %q, want seed", res.stdout)
	}
	seen.mu.Lock()
	defer seen.mu.Unlock()
	if seen.ua != "CustomUA/2.0 (Case)" {
		t.Errorf("UA = %q, want explicit -u (case preserved)", seen.ua)
	}
	if seen.cookie != "session=override" {
		t.Errorf("Cookie = %q, want --cookie override", seen.cookie)
	}
	if seen.auth != "Bearer fromburp" {
		t.Errorf("Authorization = %q, should be kept from burp import", seen.auth)
	}
	if seen.extra != "fromflag" {
		t.Errorf("X-Extra = %q, want -H override", seen.extra)
	}
}

func TestE2EProxyRouting(t *testing.T) {
	var proxyHits atomic.Int32
	var gotHost, gotURL string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		gotHost = r.Host
		gotURL = r.URL.String()
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>via proxy</html>"))
	}))
	defer proxy.Close()

	// target.invalid does not resolve locally: success proves traffic used the
	// HTTP proxy.
	res := runCLI([]string{"-s", "http://target.invalid/", "-B", "-q", "--robots=false", "-p", proxy.URL, "--retries", "0", "--timeout", "5"}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("proxy hits = %d, want 1 (stderr=%s)", proxyHits.Load(), res.stderr)
	}
	if gotHost != "target.invalid" || !strings.Contains(gotURL, "http://target.invalid/") {
		t.Errorf("proxy received host=%q url=%q", gotHost, gotURL)
	}
	if res.stdout != "http://target.invalid/\n" {
		t.Errorf("stdout = %q", res.stdout)
	}
}

func TestE2EBaseModeDisablesExtras(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<script src="/a.js"></script><link rel="stylesheet" href="/s.css"><a href="/x">x</a>`))
	}))
	defer srv.Close()
	res := runCLI([]string{"-s", srv.URL + "/", "-B", "-d", "2", "--sitemap", "--well-known", "-a", "-q", "--timeout", "5"}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range paths {
		switch p {
		case "/", "/x":
		default:
			t.Errorf("base mode requested unexpected path %q (all paths: %v)", p, paths)
		}
	}
	if res.stdout != srv.URL+"/\n"+srv.URL+"/x\n" {
		// order can vary: compare sorted
		got := sortedLines(res.stdout)
		want := sortedLines(srv.URL + "/\n" + srv.URL + "/x")
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("base mode quiet URLs = %v, want %v", got, want)
		}
	}
}

func TestE2EMaxRequestsFlag(t *testing.T) {
	srv, hits := fixtureSite(t)
	res := runCLI([]string{"-s", srv.URL + "/", "-B", "-q", "-d", "2", "--max-requests", "1", "--timeout", "5"}, "")
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	if res.stdout != srv.URL+"/\n" || hits.total() != 1 {
		t.Errorf("--max-requests 1 should fetch only the seed: stdout=%q hits=%d", res.stdout, hits.total())
	}
}

func TestE2EBrokenPipeWriter(t *testing.T) {
	srv, _ := fixtureSite(t)
	// Simulate a closed pipe on stdout: Execute should not panic and should
	// cancel gracefully (EPIPE is treated as success).
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	_ = pr.Close()
	var errBuf bytes.Buffer
	code := Execute([]string{"-s", srv.URL + "/", "-B", "-q", "--timeout", "5"}, strings.NewReader(""), pw, &errBuf)
	if code != 0 && code != 1 {
		t.Errorf("unexpected exit code on closed stdout: %d stderr=%q", code, errBuf.String())
	}
}

func TestExpandHomeAndHelpers(t *testing.T) {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if got := expandHome("~/x/y"); got != filepath.Join(home, "x", "y") {
			t.Errorf("expandHome(~/x/y) = %q", got)
		}
		if got := expandHome("~"); got != home {
			t.Errorf("expandHome(~) = %q", got)
		}
	}
	if got := expandHome("/abs/path"); got != "/abs/path" {
		t.Errorf("expandHome(abs) = %q", got)
	}
}
