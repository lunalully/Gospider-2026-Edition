package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const usageHeader = `Targets may be given with -s/--site, -S/--sites, as positional arguments, or
piped via stdin (one per line). Logs are written to stderr; results to stdout.`

const usageExamples = `
Examples:
  # Quick HTML crawl of one authorized target: verified URLs on stdout
  gospider -s https://target.example/ -B -q

  # Two navigation hops, 10 concurrent requests, per-host output file
  gospider -s https://target.example/ -d 2 -c 10 -o out/

  # Pipeline: subdomains -> verified URLs -> scanner (httpx, nuclei, ...)
  subfinder -d target.example -silent | gospider -q --base | sort -u | nuclei -l -

  # Authenticated crawl from a raw Burp request with subdomain scope
  gospider -s https://target.example/ --burp req.txt --subs -d 3 -c 8

  # Structured, deterministic output for tool integration
  gospider -s https://target.example/ --format jsonl --deterministic > results.jsonl
  gospider -s https://target.example/ --json -o out/ --stats

  # JavaScript, CSS and source map reconnaissance (inline scripts included)
  gospider -s https://app.target.example/ --js --css --sourcemaps -d 2 -v

  # Historical URLs from passive providers (VT_API_KEY enables VirusTotal)
  VT_API_KEY=... gospider -s target.example -a -w -d 2 --include-other-source

  # Local lab through a proxy; --insecure is explicit for self-signed TLS only
  gospider -s https://127.0.0.1:8443/ --proxy http://127.0.0.1:8080 --insecure

  # Read-only dry run of the CLI surface
  gospider --help

Only scan systems you are explicitly authorized to test.
Documentation: https://github.com/lunalully/gospider-2026/tree/main/docs
`

// renderUsage prints grouped flag help (nine logical sections) plus examples.
func renderUsage(cmd *cobra.Command) error {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Usage:\n  %s [flags] [targets...]\n\n%s\n", cmd.Name(), usageHeader)

	fs := cmd.Flags()
	groups := flagsForGroup(fs)
	for _, g := range groupOrder {
		flags := groups[g]
		if len(flags) == 0 {
			continue
		}
		fmt.Fprintf(out, "\n%s:\n", g)
		renderFlagGroup(out, flags)
		delete(groups, g)
	}
	// Render any additional groups (future extensions) deterministically.
	if len(groups) > 0 {
		extra := make([]string, 0, len(groups))
		for g := range groups {
			extra = append(extra, g)
		}
		sortStrings(extra)
		for _, g := range extra {
			fmt.Fprintf(out, "\n%s:\n", g)
			renderFlagGroup(out, groups[g])
		}
	}
	fmt.Fprint(out, usageExamples)
	return nil
}

func renderFlagGroup(out io.Writer, flags []*pflag.Flag) {
	type row struct{ left, usage string }
	rows := make([]row, 0, len(flags))
	maxLeft := 0
	for _, f := range flags {
		left := "  "
		if f.Shorthand != "" {
			left += "-" + f.Shorthand + ", "
		} else {
			left += "    "
		}
		left += "--" + f.Name
		if t := flagTypeName(f); t != "" {
			left += " " + t
		}
		usage := f.Usage
		if def := flagDefaultHint(f); def != "" {
			usage += " (default " + def + ")"
		}
		if len(left) > maxLeft {
			maxLeft = len(left)
		}
		rows = append(rows, row{left: left, usage: usage})
	}
	for _, r := range rows {
		pad := maxLeft - len(r.left) + 3
		parts := strings.Split(r.usage, "\n")
		fmt.Fprintf(out, "%s%s%s\n", r.left, strings.Repeat(" ", pad), parts[0])
		for _, p := range parts[1:] {
			fmt.Fprintf(out, "%s%s\n", strings.Repeat(" ", maxLeft+3), strings.TrimLeft(p, "\t "))
		}
	}
}

func flagTypeName(f *pflag.Flag) string {
	if f.Value == nil {
		return ""
	}
	switch f.Value.Type() {
	case "bool":
		return ""
	case "string":
		return "string"
	case "int", "int64":
		return "int"
	case "float64":
		return "float"
	case "stringArray":
		return "stringArray"
	case "stringSlice":
		return "strings"
	default:
		return f.Value.Type()
	}
}

// flagDefaultHint mirrors pflag's convention: zero defaults are hidden.
func flagDefaultHint(f *pflag.Flag) string {
	if f.Value == nil {
		return ""
	}
	def := f.DefValue
	switch f.Value.Type() {
	case "bool":
		if def == "true" {
			return "true"
		}
	case "string":
		if def != "" {
			return fmt.Sprintf("%q", def)
		}
	case "int", "int64", "float64":
		if def != "" && def != "0" {
			return def
		}
	case "stringArray", "stringSlice":
		if def != "" && def != "[]" {
			return def
		}
	default:
		if def != "" && def != "false" && def != "0" && def != "[]" {
			return def
		}
	}
	return ""
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
