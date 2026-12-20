package output

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/logging"
	"github.com/lunalully/gospider-2026/pkg/result"
)

// Manager owns the stdout stream, an optional single output file and optional
// per-target files under a legacy -o folder. It is driven by a single goroutine.
type Manager struct {
	opts          Options
	logger        *slog.Logger
	stdout        *stream
	single        *stream
	folder        string
	folderStreams map[string]*stream
	folderOrder   []string
	deterministic bool
	buffered      []*result.Result
	closed        bool
}

// New creates a Manager writing formatted results to stdout.
func New(stdout io.Writer, opts Options, logger *slog.Logger) *Manager {
	if stdout == nil {
		stdout = io.Discard
	}
	if logger == nil {
		logger = logging.Discard()
	}
	return &Manager{
		opts:          opts,
		logger:        logger,
		stdout:        newStream(stdout, nil, opts),
		folderStreams: make(map[string]*stream),
		deterministic: opts.Deterministic,
	}
}

// SetFolder enables legacy -o behavior: one append-mode file per target host
// (hostname with dots/colons replaced by underscores) inside dir.
func (m *Manager) SetFolder(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("output: empty output folder")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("output: create folder %q: %w", dir, err)
	}
	m.folder = dir
	return nil
}

// SetOutputFile enables a single shared output file (created/truncated).
// The path "-" is treated as stdout and ignored.
func (m *Manager) SetOutputFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" || path == "-" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("output: open %q: %w", path, err)
	}
	m.single = newStream(f, f, m.opts)
	return nil
}

// Handle processes one result. In deterministic mode results are buffered and
// sorted on Close; otherwise they are written immediately.
func (m *Manager) Handle(res *result.Result) error {
	if res == nil {
		return nil
	}
	if m.closed {
		return errors.New("output: manager is closed")
	}
	if m.deterministic {
		m.buffered = append(m.buffered, res)
		return nil
	}
	return m.write(res)
}

func (m *Manager) write(res *result.Result) error {
	if err := m.stdout.write(res); err != nil {
		return fmt.Errorf("write stdout: %w", err)
	}
	if m.single != nil {
		if err := m.single.write(res); err != nil {
			return fmt.Errorf("write output file: %w", err)
		}
	}
	if m.folder != "" {
		st, err := m.folderStreamFor(res.Input)
		if err != nil {
			return err
		}
		if err := st.write(res); err != nil {
			return fmt.Errorf("write %s: %w", st.name, err)
		}
	}
	return nil
}

func (m *Manager) folderStreamFor(input string) (*stream, error) {
	key := folderKey(input)
	if st, ok := m.folderStreams[key]; ok {
		return st, nil
	}
	path := filepath.Join(m.folder, key)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("output: open %q: %w", path, err)
	}
	st := newStream(f, f, m.opts)
	st.name = path
	m.folderStreams[key] = st
	m.folderOrder = append(m.folderOrder, key)
	return st, nil
}

// Close flushes and closes every stream. In deterministic mode buffered results
// are sorted by a stable key before writing.
func (m *Manager) Close() error {
	if m.closed {
		return nil
	}
	m.closed = true
	var firstErr error
	record := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if m.deterministic {
		sort.SliceStable(m.buffered, func(i, j int) bool {
			return lessResult(m.buffered[i], m.buffered[j])
		})
		for _, res := range m.buffered {
			record(m.write(res))
		}
		m.buffered = nil
	}
	record(m.stdout.close())
	if m.single != nil {
		record(m.single.close())
	}
	for _, key := range m.folderOrder {
		record(m.folderStreams[key].close())
	}
	return firstErr
}

// stream pairs a buffered writer with its own formatter so JSON arrays and CSV
// headers stay valid in every destination (stdout and each file independently).
type stream struct {
	name string
	w    *bufio.Writer
	f    *os.File
	fm   Formatter
}

func newStream(w io.Writer, f *os.File, opts Options) *stream {
	return &stream{
		name: "stdout",
		w:    bufio.NewWriterSize(w, 64*1024),
		f:    f,
		fm:   NewFormatter(opts),
	}
}

func (s *stream) write(res *result.Result) error {
	b, err := s.fm.Format(res)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	if _, err := s.w.Write(b); err != nil {
		return err
	}
	return s.w.Flush()
}

func (s *stream) close() error {
	var firstErr error
	if b, err := s.fm.Close(); err != nil {
		firstErr = err
	} else if len(b) > 0 {
		if _, werr := s.w.Write(b); werr != nil {
			firstErr = werr
		}
	}
	if err := s.w.Flush(); err != nil && firstErr == nil {
		firstErr = err
	}
	if s.f != nil {
		if err := s.f.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// folderKey derives the legacy per-target filename from the result's Input URL.
func folderKey(input string) string {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(input)); err == nil {
		host = u.Hostname()
	}
	if host == "" {
		host = "unknown"
	}
	host = strings.ReplaceAll(host, ".", "_")
	host = strings.ReplaceAll(host, ":", "_")
	host = strings.ReplaceAll(host, "/", "_")
	if host == "" {
		host = "unknown"
	}
	return host
}

// lessResult defines deterministic output ordering.
func lessResult(a, b *result.Result) bool {
	if a.Input != b.Input {
		return a.Input < b.Input
	}
	if a.Output != b.Output {
		return a.Output < b.Output
	}
	if a.Type != b.Type {
		return a.Type < b.Type
	}
	if a.Method != b.Method {
		return a.Method < b.Method
	}
	if a.Source != b.Source {
		return a.Source < b.Source
	}
	if a.Depth != b.Depth {
		return a.Depth < b.Depth
	}
	if a.StatusCode != b.StatusCode {
		return a.StatusCode < b.StatusCode
	}
	if a.Redirect != b.Redirect {
		return a.Redirect < b.Redirect
	}
	if a.ContentType != b.ContentType {
		return a.ContentType < b.ContentType
	}
	if a.Length != b.Length {
		return a.Length < b.Length
	}
	return a.Timestamp < b.Timestamp
}
