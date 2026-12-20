// Package logging provides GoSpider's stderr logger built on the standard
// library log/slog. Logs never go to stdout so result output stays pipeline-safe.
package logging

import (
	"io"
	"log/slog"
	"strings"
)

// New returns a text logger writing to w at the given level. Timestamps are
// omitted for concise CLI output and level names are upper-case (INFO, WARN...).
func New(w io.Writer, level slog.Level) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	h := slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Key {
			case slog.TimeKey:
				return slog.Attr{}
			case slog.LevelKey:
				lvl, ok := a.Value.Any().(slog.Level)
				if ok {
					return slog.String(slog.LevelKey, strings.ToUpper(lvl.String()))
				}
			}
			return a
		},
	})
	return slog.New(h)
}

// Discard returns a logger that drops every record.
func Discard() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// LevelFromFlags maps CLI flags to a slog level.
// Default is Warn (quiet stderr), verbose is Info, debug is Debug.
func LevelFromFlags(debug, verbose bool) slog.Level {
	switch {
	case debug:
		return slog.LevelDebug
	case verbose:
		return slog.LevelInfo
	default:
		return slog.LevelWarn
	}
}
