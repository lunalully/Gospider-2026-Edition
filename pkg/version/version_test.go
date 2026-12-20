package version

import (
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	origVersion, origCommit, origDate := Version, Commit, Date
	defer func() { Version, Commit, Date = origVersion, origCommit, origDate }()

	Version, Commit, Date = "v2.0.0", "", ""
	if got := String(); got != "gospider v2.0.0" {
		t.Errorf("String() = %q", got)
	}
	Version, Commit, Date = "v2.1.0", "abc1234", "2026-12-20"
	got := String()
	if !strings.Contains(got, "gospider v2.1.0") || !strings.Contains(got, "abc1234") || !strings.Contains(got, "2026-12-20") {
		t.Errorf("String() with build info = %q", got)
	}
	if Name != "gospider" || Author == "" {
		t.Errorf("unexpected constants: %q %q", Name, Author)
	}
}
