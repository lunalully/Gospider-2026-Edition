package main

import (
	"errors"
	"fmt"
	"io"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/lunalully/gospider-2026/pkg/version"
)

// usageError marks flag/validation errors (exit code 2).
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

func usageErrf(format string, args ...any) error {
	return usageError{err: fmt.Errorf(format, args...)}
}

// interruptedError marks crawls stopped by SIGINT/SIGTERM (exit code 130).
type interruptedError struct{}

func (interruptedError) Error() string { return "interrupted" }

// NewRootCommand builds the gospider command with all flags bound.
func NewRootCommand() *cobra.Command {
	opts := &cliOptions{}
	cmd := &cobra.Command{
		Use:           "gospider",
		Short:         "Fast web crawler and reconnaissance tool written in Go",
		Long:          fmt.Sprintf("%s\n\nGoSpider is a lightweight web spider and reconnaissance tool written in Go.\nIt crawls in-scope pages with a bounded worker pool and discovers links,\nforms, JavaScript/JSON/CSS/source-map endpoints, GraphQL and WebSocket\nreferences, robots.txt and sitemap entries. Results are emitted as text,\nJSON, JSON Lines or CSV on stdout; logs go to stderr.", version.String()),
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd, opts, args)
		},
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	cmd.SetUsageFunc(renderUsage)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usageError{err: err}
	})
	opts.bindFlags(cmd)
	return cmd
}

// Execute runs the CLI with explicit streams (used by main and tests) and
// returns the process exit code: 0 success, 1 runtime error, 2 usage/validation
// error, 130 interrupted.
func Execute(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	cmd := NewRootCommand()
	cmd.SetArgs(args)
	cmd.SetIn(stdin)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)

	err := cmd.Execute()
	if err == nil {
		return 0
	}
	var ue usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(stderr, "Error: %v\nRun 'gospider --help' for usage.\n", ue.err)
		return 2
	}
	var ie interruptedError
	if errors.As(err, &ie) {
		return 130
	}
	if errors.Is(err, syscall.EPIPE) {
		return 0
	}
	fmt.Fprintf(stderr, "Error: %v\n", err)
	return 1
}
