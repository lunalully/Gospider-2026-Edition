package robots

import (
	"strings"
	"testing"
)

const sampleRobots = "\ufeff# comment line\r\n" +
	"User-agent: *\r\n" +
	"Disallow: /private\r\n" +
	"Allow: /private/public\r\n" +
	"Crawl-delay: 5\r\n" +
	"\r\n" +
	"User-agent: OtherBot\r\n" +
	"User-agent: thirdbot\r\n" +
	"Disallow: /only-for-bots\r\n" +
	"\r\n" +
	"USER-AGENT: Gospider\r\n" +
	"Allow: /admin\r\n" +
	"Disallow: /admin/delete\r\n" +
	"Disallow: /*.php$\r\n" +
	"Disallow: /wild/*/card\r\n" +
	"Disallow:\r\n" +
	"Sitemap: https://example.com/sitemap.xml\r\n" +
	"Sitemap: https://example.com/sitemap.xml\r\n" +
	"Sitemap: /relative-sitemap.xml\r\n" +
	"Unknown-Directive: value\r\n" +
	"this line has no colon\r\n"

func TestParse(t *testing.T) {
	r, err := Parse(strings.NewReader(sampleRobots))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(r.Groups) != 3 {
		t.Fatalf("groups = %d, want 3: %+v", len(r.Groups), r.Groups)
	}
	// Two consecutive User-agent lines share one group.
	if len(r.Groups[1].UserAgents) != 2 || r.Groups[1].UserAgents[0] != "otherbot" || r.Groups[1].UserAgents[1] != "thirdbot" {
		t.Errorf("shared user-agent group wrong: %+v", r.Groups[1])
	}
	if len(r.Groups[2].UserAgents) != 1 || r.Groups[2].UserAgents[0] != "gospider" {
		t.Errorf("specific group wrong: %+v", r.Groups[2])
	}
	wantSitemaps := []string{
		"https://example.com/sitemap.xml",
		"/relative-sitemap.xml",
	}
	if len(r.Sitemaps) != len(wantSitemaps) {
		t.Fatalf("sitemaps = %v, want %v", r.Sitemaps, wantSitemaps)
	}
	for i := range wantSitemaps {
		if r.Sitemaps[i] != wantSitemaps[i] {
			t.Errorf("sitemap[%d] = %q, want %q", i, r.Sitemaps[i], wantSitemaps[i])
		}
	}
	// Empty Disallow is ignored; comment/crawl-delay/unknown lines ignored.
	entries := r.Entries()
	if len(entries) != 7 {
		t.Errorf("entries = %d, want 7: %+v", len(entries), entries)
	}
	wantFirst := Rule{Allow: false, Path: "/private"}
	if entries[0] != wantFirst {
		t.Errorf("first entry = %+v, want %+v", entries[0], wantFirst)
	}
}

func TestParseImplicitGroupAndCRLF(t *testing.T) {
	r, err := Parse(strings.NewReader("Disallow: /orphan\nAllow: /ok\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(r.Groups) != 1 || len(r.Groups[0].UserAgents) != 1 || r.Groups[0].UserAgents[0] != "*" {
		t.Fatalf("implicit group not created: %+v", r.Groups)
	}
	// Empty input is valid.
	empty, err := Parse(strings.NewReader(""))
	if err != nil || len(empty.Groups) != 0 || len(empty.Sitemaps) != 0 {
		t.Errorf("empty robots parse: %+v, %v", empty, err)
	}
	// ParseBytes matches Parse.
	if _, err := ParseBytes([]byte("User-agent: *\nDisallow: /x\n")); err != nil {
		t.Errorf("ParseBytes: %v", err)
	}
	if _, err := Parse(nil); err == nil {
		t.Error("nil reader should error")
	}
}

func TestMatcherSelection(t *testing.T) {
	r, _ := Parse(strings.NewReader(sampleRobots))

	g := r.Matcher("gospider")
	if g.Allowed("/admin") != true {
		t.Error("gospider /admin should be allowed")
	}
	if g.Allowed("/admin/delete") != false {
		t.Error("gospider /admin/delete should be disallowed (longer match)")
	}
	if g.Allowed("/other") != true {
		t.Error("unmatched path should default to allowed")
	}
	if g.Allowed("/private") != true {
		t.Error("specific group must take precedence over * group")
	}

	// Product token with version suffix matches the specific group too.
	g2 := r.Matcher("Gospider/2.0")
	if g2.Allowed("/admin/delete") != false {
		t.Error("Gospider/2.0 should match the gospider group")
	}

	other := r.Matcher("randombot")
	if other.Allowed("/private") != false {
		t.Error("wildcard group should disallow /private")
	}
	if other.Allowed("/private/public") != true {
		t.Error("longer Allow should win")
	}
	if other.Allowed("/only-for-bots") != true {
		t.Error("group for other bots must not apply")
	}
}

func TestMatcherPrecedenceAndWildcards(t *testing.T) {
	r, _ := Parse(strings.NewReader(`
User-agent: *
Disallow: /private
Allow: /private/public
Allow: /same
Disallow: /same
Disallow: /*.php$
Disallow: /wild/*/card
Disallow: /exact$
Disallow: /admin/
`))
	m := r.Matcher("gospider")
	cases := []struct {
		path string
		want bool
	}{
		{"/private", false},
		{"/private/x", false},
		{"/private/public", true},
		{"/private/public/x", true},
		{"/same", true}, // tie -> Allow wins
		{"/a.php", false},
		{"/a.php/x", true}, // $ anchors the end
		{"/b.txt", true},
		{"/wild/anything/here/card", false},
		{"/wild/card", true},          // pattern requires both slashes around *
		{"/wild/x/card/extra", false}, // unanchored pattern matches prefix
		{"/exact", false},
		{"/exactly", true},
		{"/admin/", false},
		{"/admin/users", false},
		{"/admin", true}, // pattern requires trailing slash
		{"/", true},
	}
	for _, tc := range cases {
		if got := m.Allowed(tc.path); got != tc.want {
			t.Errorf("Allowed(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestMatcherDefaults(t *testing.T) {
	var nilRobots *Robots
	if !nilRobots.Matcher("gospider").Allowed("/anything") {
		t.Error("nil robots should allow all")
	}
	empty := &Robots{}
	if !empty.Matcher("gospider").Allowed("/x") {
		t.Error("empty robots should allow all")
	}
	m := empty.Matcher("gospider")
	if !m.Allowed("") {
		t.Error("empty path should default to / and be allowed")
	}
	// Regex metacharacters in rules are treated literally.
	r, _ := Parse(strings.NewReader("User-agent: *\nDisallow: /a+b(c)[d].html\n"))
	mm := r.Matcher("gospider")
	if mm.Allowed("/a+b(c)[d].html") != false {
		t.Error("regex metacharacters should match literally")
	}
	if mm.Allowed("/aab(c)[d].html") != true {
		t.Error("+ must not act as regex quantifier")
	}
}
