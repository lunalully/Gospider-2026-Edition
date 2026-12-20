// Package output renders crawler results as text, JSON, JSON Lines or CSV and
// writes them to stdout and optional files. Writers are not safe for concurrent
// use by multiple goroutines; the CLI feeds a single Manager from one goroutine.
package output

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/result"
)

// Supported format names.
const (
	FormatText  = "text"
	FormatJSON  = "json"
	FormatJSONL = "jsonl"
	FormatCSV   = "csv"
)

// Options controls output rendering.
type Options struct {
	Format        string // text, json, jsonl, csv
	Quiet         bool   // bare verified URLs, one per line
	Length        bool   // include [len_N] in legacy text lines
	Raw           bool   // append raw response blocks to text output
	Deterministic bool   // buffer and sort results before writing
}

// Formatter converts results into byte chunks for a single output stream.
// Format and Close may return bytes that must be written by the caller.
type Formatter interface {
	Format(res *result.Result) ([]byte, error)
	Close() ([]byte, error)
}

// NewFormatter builds the formatter for opts. Quiet mode takes precedence over
// Format (the CLI rejects contradictory combinations before this point).
func NewFormatter(opts Options) Formatter {
	if opts.Quiet {
		return &quietFormatter{}
	}
	switch strings.ToLower(strings.TrimSpace(opts.Format)) {
	case "", FormatText:
		return &textFormatter{opts: opts}
	case FormatJSONL:
		return &jsonLinesFormatter{}
	case FormatJSON:
		return &jsonArrayFormatter{}
	case FormatCSV:
		return &csvFormatter{}
	default:
		return &textFormatter{opts: opts}
	}
}

// quietFormatter emits bare URLs for verified HTTP responses only.
type quietFormatter struct{}

func (q *quietFormatter) Format(res *result.Result) ([]byte, error) {
	if res == nil || !res.IsVerifiedURL() {
		return nil, nil
	}
	return []byte(res.Output + "\n"), nil
}

func (q *quietFormatter) Close() ([]byte, error) { return nil, nil }

// textFormatter renders the legacy GoSpider line-oriented format.
type textFormatter struct {
	opts Options
}

func (f *textFormatter) Format(res *result.Result) ([]byte, error) {
	if res == nil {
		return nil, nil
	}
	var b strings.Builder
	if res.IsVerifiedURL() {
		fmt.Fprintf(&b, "[url] - [code-%d] - ", res.StatusCode)
		if f.opts.Length {
			fmt.Fprintf(&b, "[len_%d] - ", res.Length)
		}
		if res.Redirect != "" {
			fmt.Fprintf(&b, "[redirect: %s] - ", res.Redirect)
		}
		b.WriteString(res.Output)
		b.WriteByte('\n')
	} else {
		switch res.Type {
		case result.TypeSubdomain:
			// Legacy text output lists both schemes for discovered subdomains.
			fmt.Fprintf(&b, "[subdomains] - http://%s\n[subdomains] - https://%s\n", res.Output, res.Output)
		case result.TypeLinkFinder:
			fmt.Fprintf(&b, "[linkfinder] - [from: %s] - %s\n", res.Source, res.Output)
		default:
			label := res.Type
			if label == result.TypeAWS {
				label = "aws-s3"
			}
			fmt.Fprintf(&b, "[%s] - %s\n", label, res.Output)
		}
	}
	if f.opts.Raw && res.Verified && res.RawBody != "" {
		b.WriteString("[Raw] - \n")
		b.WriteString(res.RawBody)
		if !strings.HasSuffix(res.RawBody, "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return []byte(b.String()), nil
}

func (f *textFormatter) Close() ([]byte, error) { return nil, nil }

// marshalResult encodes a result as compact JSON without HTML escaping.
func marshalResult(res *result.Result) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

type jsonLinesFormatter struct{}

func (j *jsonLinesFormatter) Format(res *result.Result) ([]byte, error) {
	if res == nil {
		return nil, nil
	}
	b, err := marshalResult(res)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func (j *jsonLinesFormatter) Close() ([]byte, error) { return nil, nil }

// jsonArrayFormatter streams a compact JSON array with one object per line:
//
//	[
//	{"..."},
//	{"..."}
//	]
type jsonArrayFormatter struct {
	wrote bool
}

func (j *jsonArrayFormatter) Format(res *result.Result) ([]byte, error) {
	if res == nil {
		return nil, nil
	}
	b, err := marshalResult(res)
	if err != nil {
		return nil, err
	}
	var out []byte
	if !j.wrote {
		out = append(out, '[', '\n')
		j.wrote = true
	} else {
		out = append(out, ',', '\n')
	}
	out = append(out, b...)
	return out, nil
}

func (j *jsonArrayFormatter) Close() ([]byte, error) {
	if !j.wrote {
		return []byte("[]\n"), nil
	}
	return []byte("\n]\n"), nil
}

// csvFormatter writes a header row followed by one record per result. If no
// results were written, Close emits the header alone for valid CSV output.
type csvFormatter struct {
	buf    bytes.Buffer
	writer *csv.Writer
	header bool
}

func (c *csvFormatter) ensure() {
	if c.writer == nil {
		c.writer = csv.NewWriter(&c.buf)
	}
}

func (c *csvFormatter) writeHeader() error {
	c.ensure()
	if err := c.writer.Write(result.CSVColumns()); err != nil {
		return err
	}
	c.header = true
	return nil
}

func (c *csvFormatter) Format(res *result.Result) ([]byte, error) {
	if res == nil {
		return nil, nil
	}
	c.buf.Reset()
	c.ensure()
	if !c.header {
		if err := c.writeHeader(); err != nil {
			return nil, err
		}
	}
	if err := c.writer.Write(res.CSVRow()); err != nil {
		return nil, err
	}
	c.writer.Flush()
	if err := c.writer.Error(); err != nil {
		return nil, err
	}
	out := append([]byte(nil), c.buf.Bytes()...)
	c.buf.Reset()
	return out, nil
}

func (c *csvFormatter) Close() ([]byte, error) {
	c.buf.Reset()
	if !c.header {
		if err := c.writeHeader(); err != nil {
			return nil, err
		}
	}
	c.writer.Flush()
	if err := c.writer.Error(); err != nil {
		return nil, err
	}
	return append([]byte(nil), c.buf.Bytes()...), nil
}
