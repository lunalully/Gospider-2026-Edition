package output

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/lunalully/gospider-2026/pkg/result"
)

func verified(url string, status int) *result.Result {
	return &result.Result{
		Input: "https://example.com/", Source: "https://example.com/", Type: result.TypeURL,
		Output: url, StatusCode: status, Length: 42, Method: result.MethodSeed,
		Verified: true, ContentType: "text/html", Depth: 1, Domain: "example.com",
		Timestamp: "2026-01-02T03:04:05Z",
	}
}

func renderAll(t *testing.T, opts Options, results ...*result.Result) string {
	t.Helper()
	f := NewFormatter(opts)
	var b strings.Builder
	for _, r := range results {
		out, err := f.Format(r)
		if err != nil {
			t.Fatalf("Format: %v", err)
		}
		b.Write(out)
	}
	closeOut, err := f.Close()
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	b.Write(closeOut)
	return b.String()
}

func TestTextFormatterLegacyLines(t *testing.T) {
	cases := []struct {
		name string
		res  *result.Result
		opts Options
		want string
	}{
		{
			"verified url",
			verified("https://example.com/admin", 200),
			Options{Format: FormatText},
			"[url] - [code-200] - https://example.com/admin\n",
		},
		{
			"verified url with length",
			verified("https://example.com/admin", 403),
			Options{Format: FormatText, Length: true},
			"[url] - [code-403] - [len_42] - https://example.com/admin\n",
		},
		{
			"redirect result",
			&result.Result{Type: result.TypeURL, Verified: true, Output: "https://example.com/old", StatusCode: 301, Redirect: "https://example.com/new", Length: 0, Method: result.MethodSeed, Input: "https://example.com/", Timestamp: "t"},
			Options{Format: FormatText},
			"[url] - [code-301] - [redirect: https://example.com/new] - https://example.com/old\n",
		},
		{
			"redirect with length",
			&result.Result{Type: result.TypeURL, Verified: true, Output: "https://example.com/old", StatusCode: 302, Redirect: "https://example.com/new", Length: 5, Method: result.MethodSeed, Input: "https://example.com/", Timestamp: "t"},
			Options{Format: FormatText, Length: true},
			"[url] - [code-302] - [len_5] - [redirect: https://example.com/new] - https://example.com/old\n",
		},
		{"href", &result.Result{Type: result.TypeHref, Output: "https://example.com/a"}, Options{}, "[href] - https://example.com/a\n"},
		{"form", &result.Result{Type: result.TypeForm, Output: "https://example.com/submit"}, Options{}, "[form] - https://example.com/submit\n"},
		{"upload-form", &result.Result{Type: result.TypeUploadForm, Output: "https://example.com/up"}, Options{}, "[upload-form] - https://example.com/up\n"},
		{"javascript", &result.Result{Type: result.TypeJavaScript, Output: "https://example.com/app.js"}, Options{}, "[javascript] - https://example.com/app.js\n"},
		{"css", &result.Result{Type: result.TypeCSS, Output: "https://example.com/bg.png"}, Options{}, "[css] - https://example.com/bg.png\n"},
		{"linkfinder", &result.Result{Type: result.TypeLinkFinder, Source: "https://example.com/app.js", Output: "https://example.com/api/x"}, Options{}, "[linkfinder] - [from: https://example.com/app.js] - https://example.com/api/x\n"},
		{"graphql", &result.Result{Type: result.TypeGraphQL, Output: "https://example.com/graphql"}, Options{}, "[graphql] - https://example.com/graphql\n"},
		{"websocket", &result.Result{Type: result.TypeWebSocket, Output: "wss://example.com/ws"}, Options{}, "[websocket] - wss://example.com/ws\n"},
		{"sourcemap", &result.Result{Type: result.TypeSourceMap, Output: "https://example.com/app.js.map"}, Options{}, "[sourcemap] - https://example.com/app.js.map\n"},
		{"subdomains two lines", &result.Result{Type: result.TypeSubdomain, Output: "api.example.com"}, Options{}, "[subdomains] - http://api.example.com\n[subdomains] - https://api.example.com\n"},
		{"aws label", &result.Result{Type: result.TypeAWS, Output: "bucket.s3.amazonaws.com"}, Options{}, "[aws-s3] - bucket.s3.amazonaws.com\n"},
		{"robots", &result.Result{Type: result.TypeRobots, Output: "https://example.com/secret"}, Options{}, "[robots] - https://example.com/secret\n"},
		{"sitemap", &result.Result{Type: result.TypeSitemap, Output: "https://example.com/x"}, Options{}, "[sitemap] - https://example.com/x\n"},
		{"other-sources", &result.Result{Type: result.TypeOtherSource, Output: "https://example.com/old"}, Options{}, "[other-sources] - https://example.com/old\n"},
	}
	for _, tc := range cases {
		got := renderAll(t, tc.opts, tc.res)
		if got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestTextFormatterRaw(t *testing.T) {
	r := verified("https://example.com/", 200)
	r.RawBody = "<html>body</html>"
	got := renderAll(t, Options{Format: FormatText, Raw: true}, r)
	want := "[url] - [code-200] - https://example.com/\n[Raw] - \n<html>body</html>\n\n"
	if got != want {
		t.Errorf("raw output:\n got %q\nwant %q", got, want)
	}
	// Unverified results never carry raw blocks.
	ref := &result.Result{Type: result.TypeHref, Output: "https://example.com/a", RawBody: "x"}
	if got := renderAll(t, Options{Format: FormatText, Raw: true}, ref); got != "[href] - https://example.com/a\n" {
		t.Errorf("raw leaked into reference: %q", got)
	}
	// Without Raw option the body is not rendered.
	r2 := verified("https://example.com/", 200)
	r2.RawBody = "secret"
	if got := renderAll(t, Options{Format: FormatText}, r2); strings.Contains(got, "secret") || strings.Contains(got, "[Raw]") {
		t.Errorf("raw body rendered without --raw: %q", got)
	}
}

func TestQuietFormatter(t *testing.T) {
	results := []*result.Result{
		verified("https://example.com/a", 200),
		{Type: result.TypeHref, Output: "https://example.com/ref"},
		{Type: result.TypeURL, Verified: false, Output: "https://example.com/unverified"},
		verified("https://example.com/b", 404),
	}
	got := renderAll(t, Options{Quiet: true}, results...)
	want := "https://example.com/a\nhttps://example.com/b\n"
	if got != want {
		t.Errorf("quiet output = %q, want %q", got, want)
	}
	// Quiet takes precedence over Format in the formatter itself.
	if got := renderAll(t, Options{Quiet: true, Format: FormatJSON}, verified("https://example.com/x", 200)); got != "https://example.com/x\n" {
		t.Errorf("quiet precedence failed: %q", got)
	}
}

func TestJSONLinesFormatter(t *testing.T) {
	r := verified("https://example.com/search?a=1&b=2", 200)
	out := renderAll(t, Options{Format: FormatJSONL}, r, &result.Result{Type: result.TypeHref, Output: "https://example.com/x", Input: "https://example.com/"})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d: %q", len(lines), out)
	}
	if strings.Contains(out, `\u0026`) {
		t.Error("JSON output should not HTML-escape '&'")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatalf("line 1 invalid JSON: %v", err)
	}
	for _, key := range []string{"input", "source", "type", "output", "status", "length", "method", "verified", "content_type", "depth", "domain", "timestamp"} {
		if _, ok := m[key]; !ok {
			t.Errorf("JSON line missing key %q: %s", key, lines[0])
		}
	}
	if m["output"] != "https://example.com/search?a=1&b=2" || m["verified"] != true {
		t.Errorf("unexpected JSON values: %v", m)
	}
}

func TestJSONArrayFormatter(t *testing.T) {
	if got := renderAll(t, Options{Format: FormatJSON}); got != "[]\n" {
		t.Errorf("empty array = %q, want []\\n", got)
	}
	out := renderAll(t, Options{Format: FormatJSON}, verified("https://example.com/a", 200), verified("https://example.com/b", 301))
	var arr []result.Result
	if err := json.Unmarshal([]byte(out), &arr); err != nil {
		t.Fatalf("invalid JSON array: %v\n%s", err, out)
	}
	if len(arr) != 2 || arr[0].Output != "https://example.com/a" || arr[1].StatusCode != 301 {
		t.Errorf("unexpected array content: %+v", arr)
	}
}

func TestCSVFormatter(t *testing.T) {
	if got := renderAll(t, Options{Format: FormatCSV}); got != strings.Join(result.CSVColumns(), ",")+"\n" {
		t.Errorf("empty CSV should contain header only, got %q", got)
	}
	r1 := verified("https://example.com/a,b", 200)
	r1.Source = `https://example.com/?q="quoted"`
	r1.Redirect = "https://example.com/next"
	out := renderAll(t, Options{Format: FormatCSV}, r1, verified("https://example.com/plain", 404))
	recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse: %v\n%s", err, out)
	}
	if len(recs) != 3 {
		t.Fatalf("expected header + 2 rows, got %d: %v", len(recs), recs)
	}
	if strings.Join(recs[0], ",") != strings.Join(result.CSVColumns(), ",") {
		t.Errorf("header = %v", recs[0])
	}
	if len(recs[1]) != len(result.CSVColumns()) {
		t.Errorf("row width = %d", len(recs[1]))
	}
	if recs[1][3] != "https://example.com/a,b" || recs[1][1] != `https://example.com/?q="quoted"` {
		t.Errorf("CSV escaping/values wrong: %v", recs[1])
	}
	if recs[2][4] != "404" {
		t.Errorf("status column = %q", recs[2][4])
	}
}

type failWriter struct{ after int }

func (f *failWriter) Write(p []byte) (int, error) {
	if f.after <= 0 {
		return 0, errors.New("write boom")
	}
	f.after--
	return len(p), nil
}

func TestManagerStreamingAndFiles(t *testing.T) {
	var stdout bytes.Buffer
	mgr := New(&stdout, Options{Format: FormatText}, nil)
	dir := t.TempDir()
	folder := filepath.Join(dir, "nested", "out")
	if err := mgr.SetFolder(folder); err != nil {
		t.Fatalf("SetFolder: %v", err)
	}
	single := filepath.Join(dir, "all.txt")
	if err := os.WriteFile(single, []byte("old content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetOutputFile(single); err != nil {
		t.Fatalf("SetOutputFile: %v", err)
	}
	target := "https://sub.example.com/path"
	r1 := verified("https://sub.example.com/a", 200)
	r1.Input = target
	r2 := verified("https://sub.example.com/b", 200)
	r2.Input = target
	if err := mgr.Handle(r1); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if err := mgr.Handle(r2); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Errorf("second Close should be no-op: %v", err)
	}
	if err := mgr.Handle(r1); err == nil {
		t.Error("Handle after Close should error")
	}
	want := "[url] - [code-200] - https://sub.example.com/a\n[url] - [code-200] - https://sub.example.com/b\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
	// Folder file name uses legacy host-with-underscores (no extension).
	hostFile := filepath.Join(folder, "sub_example_com")
	data, err := os.ReadFile(hostFile)
	if err != nil {
		t.Fatalf("read per-host file: %v", err)
	}
	if string(data) != want {
		t.Errorf("host file = %q, want %q", data, want)
	}
	// Single output file is truncated, not appended.
	data, err = os.ReadFile(single)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Errorf("output-file = %q, want %q", data, want)
	}

	// A second manager on the same folder appends (legacy -o behavior).
	mgr2 := New(io.Discard, Options{Format: FormatText}, nil)
	if err := mgr2.SetFolder(folder); err != nil {
		t.Fatal(err)
	}
	r3 := verified("https://sub.example.com/c", 200)
	r3.Input = target
	if err := mgr2.Handle(r3); err != nil {
		t.Fatal(err)
	}
	if err := mgr2.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(hostFile)
	if !strings.HasSuffix(string(data), "https://sub.example.com/c\n") || !strings.Contains(string(data), "https://sub.example.com/a") {
		t.Errorf("folder should append across runs: %q", data)
	}
}

func TestManagerJSONArrayInEverySink(t *testing.T) {
	var stdout bytes.Buffer
	mgr := New(&stdout, Options{Format: FormatJSON}, nil)
	dir := t.TempDir()
	if err := mgr.SetFolder(dir); err != nil {
		t.Fatal(err)
	}
	r := verified("https://example.com/x", 200)
	if err := mgr.Handle(r); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "example_com"))
	if err != nil {
		t.Fatalf("folder file missing: %v", err)
	}
	for name, raw := range map[string][]byte{"stdout": stdout.Bytes(), "file": data} {
		var arr []result.Result
		if err := json.Unmarshal(raw, &arr); err != nil {
			t.Errorf("%s JSON array invalid: %v\n%s", name, err, raw)
		} else if len(arr) != 1 {
			t.Errorf("%s array len = %d", name, len(arr))
		}
	}
}

func TestManagerDeterministicOrdering(t *testing.T) {
	build := func(timestamp string) []*result.Result {
		return []*result.Result{
			{Input: "https://example.com/", Source: "s", Type: "href", Output: "https://example.com/z", Method: "a-href", Timestamp: timestamp},
			{Input: "https://example.com/", Source: "s", Type: "url", Output: "https://example.com/a", StatusCode: 200, Method: "seed", Verified: true, Timestamp: timestamp},
			{Input: "https://example.com/", Source: "s", Type: "href", Output: "https://example.com/a", Method: "a-href", Timestamp: timestamp},
			{Input: "https://example.com/", Source: "s", Type: "url", Output: "https://example.com/m", StatusCode: 200, Method: "seed", Verified: true, Timestamp: timestamp},
		}
	}
	run := func(order []int) string {
		var buf bytes.Buffer
		mgr := New(&buf, Options{Format: FormatJSONL, Deterministic: true}, nil)
		all := build("2026-01-02T03:04:05Z")
		for _, i := range order {
			if err := mgr.Handle(all[i]); err != nil {
				t.Fatal(err)
			}
		}
		if err := mgr.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	first := run([]int{0, 1, 2, 3})
	second := run([]int{3, 2, 1, 0})
	third := run([]int{1, 3, 0, 2})
	if first != second || second != third {
		t.Errorf("deterministic output differs between input orders:\n%s\n---\n%s\n---\n%s", first, second, third)
	}
	lines := strings.Split(strings.TrimSpace(first), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 lines, got %d", len(lines))
	}
	// Sorted primarily by Output then Type ("href" < "url").
	for i, wantOut := range []string{`"output":"https://example.com/a","status":0`, `"output":"https://example.com/a","status":200`, `"output":"https://example.com/m"`, `"output":"https://example.com/z"`} {
		if !strings.Contains(lines[i], wantOut) {
			t.Errorf("line %d = %s, want substring %s", i, lines[i], wantOut)
		}
	}
	// Without deterministic, arrival order is preserved.
	var buf bytes.Buffer
	mgr := New(&buf, Options{Format: FormatJSONL}, nil)
	for _, r := range build("t") {
		_ = mgr.Handle(r)
	}
	_ = mgr.Close()
	if !strings.HasPrefix(buf.String(), `{"input":"https://example.com/","source":"s","type":"href","output":"https://example.com/z"`) {
		t.Errorf("streaming order not preserved: %s", buf.String())
	}
}

func TestManagerWriteError(t *testing.T) {
	mgr := New(&failWriter{}, Options{Format: FormatText}, nil)
	if err := mgr.Handle(verified("https://example.com/", 200)); err == nil {
		t.Error("expected write error")
	}
	if err := mgr.Close(); err == nil {
		t.Error("Close should surface buffered flush error")
	}
	// SetFolder on an impossible path fails.
	bad := New(io.Discard, Options{}, nil)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bad.SetFolder(filepath.Join(file, "child")); err == nil {
		t.Error("SetFolder under a regular file should fail")
	}
	if err := bad.SetOutputFile(filepath.Join(t.TempDir(), "missing-dir", "out.txt")); err == nil {
		t.Error("SetOutputFile in missing dir should fail")
	}
	// "-" means stdout and is ignored.
	var buf bytes.Buffer
	m := New(&buf, Options{Format: FormatText}, nil)
	if err := m.SetOutputFile("-"); err != nil {
		t.Fatalf("SetOutputFile(-): %v", err)
	}
	_ = m.Handle(verified("https://example.com/x", 200))
	_ = m.Close()
	if buf.Len() == 0 {
		t.Error("stdout missing with output-file '-'")
	}
}

func TestFolderKey(t *testing.T) {
	cases := map[string]string{
		"https://sub.example.com/": "sub_example_com",
		"http://127.0.0.1:8080/":   "127_0_0_1",
		"http://[::1]:8080/":       "__1",
		"not a url":                "unknown",
		"":                         "unknown",
	}
	for in, want := range cases {
		if got := folderKey(in); got != want {
			t.Errorf("folderKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHandleNilAndNewFormatterDefault(t *testing.T) {
	var buf bytes.Buffer
	mgr := New(&buf, Options{Format: FormatText}, nil)
	if err := mgr.Handle(nil); err != nil {
		t.Errorf("Handle(nil): %v", err)
	}
	_ = mgr.Close()
	if buf.Len() != 0 {
		t.Errorf("nil result produced output: %q", buf.String())
	}
	// Unknown format falls back to text; nil writer/logger are safe.
	m := New(nil, Options{Format: "bogus"}, nil)
	mgr2 := New(io.Discard, Options{Format: "bogus"}, nil)
	_ = mgr2.Handle(verified("https://example.com/x", 200))
	_ = mgr2.Close()
	_ = m.Close()
	if got := renderAll(t, Options{Format: "bogus"}, verified("https://example.com/x", 200)); got != "[url] - [code-200] - https://example.com/x\n" {
		t.Errorf("unknown format fallback = %q", got)
	}
}

func BenchmarkFormatJSONL(b *testing.B) {
	r := verified("https://example.com/api/v1/users/42?active=true", 200)
	f := NewFormatter(Options{Format: FormatJSONL})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := f.Format(r); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDeterministicSort(b *testing.B) {
	base := make([]*result.Result, 1000)
	for i := range base {
		base[i] = &result.Result{
			Input: "https://example.com/", Source: "s", Type: "url",
			Output: fmt.Sprintf("https://example.com/%06d", 1000-i), StatusCode: 200,
			Method: "seed", Verified: true, Domain: "example.com", Timestamp: "t",
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		in := make([]*result.Result, len(base))
		copy(in, base)
		sort.SliceStable(in, func(i, j int) bool { return lessResult(in[i], in[j]) })
	}
}
