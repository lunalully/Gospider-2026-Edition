// Package version holds build-time version information for GoSpider.
package version

import "strings"

const (
	// Name is the binary / product name.
	Name = "gospider"
	// Author credits the original GoSpider authors.
	Author = "@thebl4ckturtle & @j3ssiejjj"
)

// These variables are overridden at build time via -ldflags.
var (
	Version = "v2.0.0"
	Commit  = ""
	Date    = ""
)

// String returns a human-readable version line, e.g. "gospider v2.0.0 (abc1234)".
func String() string {
	var b strings.Builder
	b.WriteString(Name)
	b.WriteByte(' ')
	b.WriteString(Version)
	if Commit != "" {
		b.WriteString(" (")
		b.WriteString(Commit)
		if Date != "" {
			b.WriteString(", ")
			b.WriteString(Date)
		}
		b.WriteByte(')')
	}
	return b.String()
}
