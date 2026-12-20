package sitemap

import (
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestParseURLSet(t *testing.T) {
	xmlData := `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url>
    <loc>https://example.com/</loc>
    <lastmod>2026-01-02</lastmod>
    <changefreq>daily</changefreq>
    <priority>1.0</priority>
  </url>
  <url>
    <loc> https://example.com/search?q=a&amp;b=2 </loc>
  </url>
  <url><loc>   </loc></url>
  <url><loc>https://example.com/caf%C3%A9</loc></url>
</urlset>`
	doc, err := ParseBytes([]byte(xmlData))
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	if doc.IsIndex {
		t.Error("urlset must not be marked as index")
	}
	if len(doc.URLs) != 3 {
		t.Fatalf("URLs = %d, want 3: %+v", len(doc.URLs), doc.URLs)
	}
	first := doc.URLs[0]
	if first.Loc != "https://example.com/" || first.LastMod != "2026-01-02" || first.ChangeFreq != "daily" || first.Priority != "1.0" {
		t.Errorf("first entry parsed wrong: %+v", first)
	}
	if doc.URLs[1].Loc != "https://example.com/search?q=a&b=2" {
		t.Errorf("entity/whitespace handling wrong: %q", doc.URLs[1].Loc)
	}
	if doc.URLs[2].Loc != "https://example.com/caf%C3%A9" {
		t.Errorf("third URL wrong: %q", doc.URLs[2].Loc)
	}
}

func TestParseSitemapIndex(t *testing.T) {
	xmlData := `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <sitemap><loc>https://example.com/sitemap-posts.xml</loc><lastmod>2026-01-01</lastmod></sitemap>
  <sitemap><loc>https://example.com/sitemap-pages.xml</loc></sitemap>
  <sitemap><loc></loc></sitemap>
</sitemapindex>`
	doc, err := Parse(strings.NewReader(xmlData))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !doc.IsIndex {
		t.Error("sitemapindex must be marked as index")
	}
	if len(doc.Sitemaps) != 2 || doc.Sitemaps[0] != "https://example.com/sitemap-posts.xml" || doc.Sitemaps[1] != "https://example.com/sitemap-pages.xml" {
		t.Errorf("sitemaps = %v", doc.Sitemaps)
	}
	if len(doc.URLs) != 0 {
		t.Errorf("index should not contain URL entries: %+v", doc.URLs)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []string{
		`<html><body>not a sitemap</body></html>`,
		`<urlset><url><loc>https://example.com/</loc></url>`, // truncated
		`not xml at all`,
		`<urlset><url><loc>https://example.com/&bogus;</loc></url></urlset>`, // invalid entity
		``,
	}
	for _, in := range cases {
		if doc, err := ParseBytes([]byte(in)); err == nil {
			t.Errorf("ParseBytes(%q) should fail, got %+v", in, doc)
		}
	}
	if _, err := Parse(nil); err == nil {
		t.Error("nil reader should fail")
	}
}

func TestDecompressIfGzip(t *testing.T) {
	xmlData := []byte(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://example.com/gz</loc></url></urlset>`)
	gz := gzipBytes(t, xmlData)
	if !IsGzip(gz) {
		t.Fatal("IsGzip should detect gzip magic")
	}
	if IsGzip(xmlData) {
		t.Fatal("IsGzip false positive on plain XML")
	}
	out, err := DecompressIfGzip(gz, 0)
	if err != nil {
		t.Fatalf("DecompressIfGzip: %v", err)
	}
	if !bytes.Equal(out, xmlData) {
		t.Error("decompressed content mismatch")
	}
	doc, err := ParseBytes(out)
	if err != nil || len(doc.URLs) != 1 || doc.URLs[0].Loc != "https://example.com/gz" {
		t.Errorf("parse decompressed: %+v, %v", doc, err)
	}
	// Non-gzip data is returned unchanged.
	plain, err := DecompressIfGzip(xmlData, 10)
	if err != nil || !bytes.Equal(plain, xmlData) {
		t.Errorf("plain passthrough failed: %v", err)
	}
	// Limit protection (gzip bomb guard).
	if _, err := DecompressIfGzip(gz, int64(len(xmlData)-1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("expected ErrTooLarge, got %v", err)
	}
	if out, err := DecompressIfGzip(gz, int64(len(xmlData))); err != nil || len(out) != len(xmlData) {
		t.Errorf("exact limit should succeed: len=%d err=%v", len(out), err)
	}
	// Truncated/invalid gzip stream.
	if _, err := DecompressIfGzip([]byte{0x1f, 0x8b, 0x00, 0x01}, 0); err == nil {
		t.Error("invalid gzip data should error")
	}
}
