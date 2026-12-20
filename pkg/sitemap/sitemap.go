// Package sitemap parses XML sitemaps (urlset and sitemapindex) and handles
// gzip-compressed sitemap files with a decompression size limit.
package sitemap

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrTooLarge is returned when a compressed sitemap exceeds the size limit.
var ErrTooLarge = errors.New("sitemap: decompressed content exceeds size limit")

// URLEntry is an entry from a <urlset> sitemap.
type URLEntry struct {
	Loc        string
	LastMod    string
	ChangeFreq string
	Priority   string
}

// Document is a parsed sitemap: either a URL set or a sitemap index.
type Document struct {
	IsIndex  bool
	URLs     []URLEntry
	Sitemaps []string
}

type xmlURL struct {
	Loc        string `xml:"loc"`
	LastMod    string `xml:"lastmod"`
	ChangeFreq string `xml:"changefreq"`
	Priority   string `xml:"priority"`
}

type xmlSitemap struct {
	Loc string `xml:"loc"`
}

// IsGzip reports whether data starts with the gzip magic bytes.
func IsGzip(data []byte) bool {
	return len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b
}

// DecompressIfGzip returns data unchanged when it is not gzip, or the
// decompressed content otherwise. When limit > 0 and decompressed content would
// exceed limit bytes, ErrTooLarge is returned (protection against gzip bombs).
func DecompressIfGzip(data []byte, limit int64) ([]byte, error) {
	if !IsGzip(data) {
		return data, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("sitemap: gzip: %w", err)
	}
	defer zr.Close()
	var r io.Reader = zr
	if limit > 0 {
		r = io.LimitReader(zr, limit+1)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("sitemap: gzip: %w", err)
	}
	if limit > 0 && int64(len(out)) > limit {
		return nil, ErrTooLarge
	}
	return out, nil
}

// ParseBytes parses sitemap XML bytes into a Document.
func ParseBytes(b []byte) (*Document, error) {
	return Parse(bytes.NewReader(b))
}

// Parse reads a sitemap XML document. The root element must be <urlset> or
// <sitemapindex> (namespaces are ignored).
func Parse(r io.Reader) (*Document, error) {
	if r == nil {
		return nil, errors.New("sitemap: nil reader")
	}
	dec := xml.NewDecoder(r)
	doc := &Document{}
	var rootName string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("sitemap: parse XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if rootName == "" {
				rootName = strings.ToLower(t.Name.Local)
				switch rootName {
				case "urlset":
					doc.IsIndex = false
				case "sitemapindex":
					doc.IsIndex = true
				default:
					return nil, fmt.Errorf("sitemap: unsupported root element <%s>", t.Name.Local)
				}
				continue
			}
			local := strings.ToLower(t.Name.Local)
			if !doc.IsIndex && local == "url" {
				var entry xmlURL
				if err := dec.DecodeElement(&entry, &t); err != nil {
					return nil, fmt.Errorf("sitemap: decode <url>: %w", err)
				}
				loc := strings.TrimSpace(entry.Loc)
				if loc != "" {
					doc.URLs = append(doc.URLs, URLEntry{
						Loc:        loc,
						LastMod:    strings.TrimSpace(entry.LastMod),
						ChangeFreq: strings.TrimSpace(entry.ChangeFreq),
						Priority:   strings.TrimSpace(entry.Priority),
					})
				}
			} else if doc.IsIndex && local == "sitemap" {
				var sm xmlSitemap
				if err := dec.DecodeElement(&sm, &t); err != nil {
					return nil, fmt.Errorf("sitemap: decode <sitemap>: %w", err)
				}
				loc := strings.TrimSpace(sm.Loc)
				if loc != "" {
					doc.Sitemaps = append(doc.Sitemaps, loc)
				}
			}
		case xml.EndElement:
			if rootName != "" && strings.ToLower(t.Name.Local) == rootName {
				return doc, nil
			}
		}
	}
	if rootName == "" {
		return nil, errors.New("sitemap: empty document")
	}
	return doc, nil
}
