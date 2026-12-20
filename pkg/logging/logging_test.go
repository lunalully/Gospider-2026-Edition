package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestNewLevelsAndFormatting(t *testing.T) {
	var buf bytes.Buffer
	logger := New(&buf, slog.LevelWarn)
	logger.Info("hidden info")
	logger.Warn("visible warning", "target", "example.com")
	out := buf.String()
	if strings.Contains(out, "hidden info") {
		t.Errorf("info log emitted at warn level: %q", out)
	}
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "visible warning") || !strings.Contains(out, "target=example.com") {
		t.Errorf("warn log format wrong: %q", out)
	}
	if strings.Contains(out, "time=") {
		t.Errorf("timestamps should be omitted: %q", out)
	}

	buf.Reset()
	dbg := New(&buf, slog.LevelDebug)
	dbg.Debug("debug message")
	if !strings.Contains(buf.String(), "level=DEBUG") {
		t.Errorf("debug log missing: %q", buf.String())
	}
}

func TestDiscardAndLevelFromFlags(t *testing.T) {
	logger := Discard()
	if logger == nil {
		t.Fatal("Discard returned nil")
	}
	logger.Error("dropped")
	// New(nil, ...) should not panic.
	New(nil, slog.LevelInfo).Info("discarded")
	cases := []struct {
		debug, verbose bool
		want           slog.Level
	}{
		{false, false, slog.LevelWarn},
		{false, true, slog.LevelInfo},
		{true, false, slog.LevelDebug},
		{true, true, slog.LevelDebug},
	}
	for _, tc := range cases {
		if got := LevelFromFlags(tc.debug, tc.verbose); got != tc.want {
			t.Errorf("LevelFromFlags(%v,%v) = %v, want %v", tc.debug, tc.verbose, got, tc.want)
		}
	}
}
