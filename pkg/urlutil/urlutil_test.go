package urlutil

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr error
	}{
		{in: "HTTP://Example.COM:80/a/../b?q=1#frag", want: "http://example.com/b?q=1"},
		{in: "https://Example.com:443", want: "https://example.com/"},
		{in: "https://example.com:8443/x/", want: "https://example.com:8443/x/"},
		{in: "http://example.com", want: "http://example.com/"},
		{in: "http://example.com/?", want: "http://example.com/"},
		{in: "http://example.com/a/./b/../c/", want: "http://example.com/a/c/"},
		{in: "http://example.com//a///b", want: "http://example.com/a/b"},
		{in: "http://example.com/a%7eb%2f", want: "http://example.com/a~b%2F"},
		{in: "http://example.com/%41%42?x=%7e", want: "http://example.com/AB?x=%7e"},
		{in: "http://example.com./x", want: "http://example.com/x"},
		{in: "ws://Example.com:80/socket", want: "ws://example.com/socket"},
		{in: "wss://example.com:443/socket", want: "wss://example.com/socket"},
		{in: "http://[::1]:80/a", want: "http://[::1]/a"},
		{in: "  https://example.com/trim  ", want: "https://example.com/trim"},
		{in: "http://user:pass@example.com/p", want: "http://user:pass@example.com/p"},
		{in: "mailto:a@b.com", wantErr: ErrUnsupportedScheme},
		{in: "javascript:alert(1)", wantErr: ErrUnsupportedScheme},
		{in: "ftp://example.com/x", wantErr: ErrUnsupportedScheme},
		{in: "", wantErr: ErrInvalidURL},
		{in: "http://", wantErr: ErrInvalidURL},
		{in: "http://exa mple.com/", wantErr: ErrInvalidURL},
		{in: "http://example.com/\x00", wantErr: ErrInvalidURL},
		{in: "http://example.com:99999/", wantErr: ErrInvalidURL},
		{in: "http://example.com/" + strings.Repeat("a", 40000), wantErr: ErrInvalidURL},
	}
	for _, tc := range cases {
		got, err := Normalize(tc.in)
		if tc.wantErr != nil {
			if err == nil {
				t.Errorf("Normalize(%q): expected error %v, got %v", tc.in, tc.wantErr, got)
				continue
			}
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("Normalize(%q): error %v does not wrap %v", tc.in, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("Normalize(%q): unexpected error %v", tc.in, err)
			continue
		}
		if got.String() != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got.String(), tc.want)
		}
	}
}

func TestNormalizeIdempotent(t *testing.T) {
	inputs := []string{
		"HTTP://Example.COM:80/a/../b?q=1#frag",
		"http://example.com/a%7eb%2f",
		"https://example.com/x/y/",
	}
	for _, in := range inputs {
		once, err := Normalize(in)
		if err != nil {
			t.Fatalf("normalize %q: %v", in, err)
		}
		twice, err := Normalize(once.String())
		if err != nil {
			t.Fatalf("re-normalize %q: %v", once, err)
		}
		if once.String() != twice.String() {
			t.Errorf("not idempotent: %q -> %q", once, twice)
		}
	}
}

func TestResolve(t *testing.T) {
	base, _ := url.Parse("http://example.com/dir/page.html?old=1")
	cases := []struct {
		ref     string
		want    string
		wantErr error
	}{
		{ref: "sub/x.html", want: "http://example.com/dir/sub/x.html"},
		{ref: "../x?y=1", want: "http://example.com/x?y=1"},
		{ref: "/root#frag", want: "http://example.com/root"},
		{ref: "//cdn.example.com/a.js", want: "http://cdn.example.com/a.js"},
		{ref: "https://other.example/z", want: "https://other.example/z"},
		{ref: "?q=2", want: "http://example.com/dir/page.html?q=2"},
		{ref: "  /tab\tbed\n ", want: "http://example.com/tabbed"},
		{ref: "#frag", want: "http://example.com/dir/page.html?old=1"},
		{ref: "mailto:a@b.com", wantErr: ErrUnsupportedScheme},
		{ref: "javascript:void(0)", wantErr: ErrUnsupportedScheme},
		{ref: "data:text/html,x", wantErr: ErrUnsupportedScheme},
		{ref: "", wantErr: ErrInvalidURL},
		{ref: "http://[::1", wantErr: ErrInvalidURL},
	}
	for _, tc := range cases {
		got, err := Resolve(base, tc.ref)
		if tc.wantErr != nil {
			if err == nil || !errors.Is(err, tc.wantErr) {
				t.Errorf("Resolve(%q): got (%v, %v), want error %v", tc.ref, got, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("Resolve(%q): unexpected error %v", tc.ref, err)
			continue
		}
		if got.String() != tc.want {
			t.Errorf("Resolve(%q) = %q, want %q", tc.ref, got.String(), tc.want)
		}
	}
	if _, err := Resolve(nil, "/relative"); err == nil {
		t.Error("expected error resolving relative reference without base")
	}
	if _, err := Resolve(nil, "https://abs.example/x"); err != nil {
		t.Errorf("absolute reference without base should work: %v", err)
	}
}

func TestNormalizeTarget(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "example.com", want: "https://example.com/"},
		{in: "www.example.com/path?x=1", want: "https://www.example.com/path?x=1"},
		{in: "example.com:80", want: "http://example.com/"},
		{in: "example.com:443", want: "https://example.com/"},
		{in: "example.com:8080", want: "https://example.com:8080/"},
		{in: "localhost", want: "http://localhost/"},
		{in: "localhost:8080", want: "http://localhost:8080/"},
		{in: "127.0.0.1:8080", want: "http://127.0.0.1:8080/"},
		{in: "10.0.0.5", want: "http://10.0.0.5/"},
		{in: "192.168.1.10/x", want: "http://192.168.1.10/x"},
		{in: "[::1]:8080", want: "http://[::1]:8080/"},
		{in: "http://Example.com/Path", want: "http://example.com/Path"},
		{in: "https://example.com", want: "https://example.com/"},
		{in: "  https://example.com/a  ", want: "https://example.com/a"},
		{in: "ftp://example.com", wantErr: true},
		{in: "http://exa mple.com", wantErr: true},
		{in: "", wantErr: true},
		{in: "http://", wantErr: true},
	}
	for _, tc := range cases {
		got, err := NormalizeTarget(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeTarget(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeTarget(%q): unexpected error %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeTarget(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRegistrableDomain(t *testing.T) {
	cases := map[string]string{
		"www.example.com":         "example.com",
		"a.b.example.co.uk":       "example.co.uk",
		"example.com":             "example.com",
		"WWW.Example.COM.":        "example.com",
		"localhost":               "localhost",
		"127.0.0.1":               "127.0.0.1",
		"127.0.0.1:8080":          "127.0.0.1",
		"[::1]:8080":              "::1",
		"lvh.me":                  "lvh.me",
		"":                        "",
		"singlelabel":             "singlelabel",
		"sub.lvh.me":              "lvh.me",
		"bucket.s3.amazonaws.com": "bucket.s3.amazonaws.com",
	}
	for in, want := range cases {
		if got := RegistrableDomain(in); got != want {
			t.Errorf("RegistrableDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHostMatchesDomain(t *testing.T) {
	cases := []struct {
		host, domain string
		want         bool
	}{
		{"example.com", "example.com", true},
		{"EXAMPLE.COM.", "example.com", true},
		{"a.example.com", "example.com", true},
		{"a.b.example.com", "example.com", true},
		{"evil-example.com", "example.com", false},
		{"example.com.evil.com", "example.com", false},
		{"notexample.com", "example.com", false},
		{"example.com", "", false},
		{"", "example.com", false},
		{"example.com.evil.com", "example.com.evil.com", true},
	}
	for _, tc := range cases {
		if got := HostMatchesDomain(tc.host, tc.domain); got != tc.want {
			t.Errorf("HostMatchesDomain(%q, %q) = %v, want %v", tc.host, tc.domain, got, tc.want)
		}
	}
}

func TestBaseOriginAndDedupe(t *testing.T) {
	u, _ := url.Parse("https://example.com:8443/a/b?x=1#f")
	o := BaseOrigin(u)
	if o.String() != "https://example.com:8443" {
		t.Errorf("BaseOrigin = %q", o)
	}
	if BaseOrigin(nil) != nil {
		t.Error("BaseOrigin(nil) should be nil")
	}
	got := DedupeStrings([]string{"a", "b", "a", "c", "b"})
	if strings.Join(got, ",") != "a,b,c" {
		t.Errorf("DedupeStrings = %v", got)
	}
	if DedupeStrings(nil) != nil {
		t.Error("DedupeStrings(nil) should return nil")
	}
}

func BenchmarkNormalize(b *testing.B) {
	raw := "HTTP://Example.COM:80/api/v1/../v1/users?active=true&role=admin#section"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Normalize(raw); err != nil {
			b.Fatal(err)
		}
	}
}
