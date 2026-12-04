package postgres

import (
	"context"
	"fmt"
	"testing"
)

// Run starts PostgreSQL for a test, with the default options, and removes the
// container when the test ends. If PostgreSQL does not start, Docker being
// unreachable included, Run fails the test: it is never skipped. A container
// that cannot be removed fails the test too. With no logger set, a start that
// has to pull the image says so in the test's log, even when it shares the
// pull with another start.
func Run(tb testing.TB) *Container {
	tb.Helper()
	return RunWithOptions(tb, DefaultOptions())
}

// RunWithOptions is Run with the options StartWithOptions takes.
func RunWithOptions(tb testing.TB, opts Options) *Container {
	tb.Helper()
	opts = logPullsTo(tb, opts)
	c, err := StartWithOptions(tb.Context(), opts)
	if err != nil {
		tb.Fatal(fmt.Errorf("postgres: cannot start PostgreSQL: %w", err))
	}
	// tb.Context has ended by the time cleanup runs. Stop would cope with that,
	// but Background says plainly that the removal is not cut short; Stop
	// bounds it with a deadline of its own.
	tb.Cleanup(func() {
		tb.Helper()
		if err := c.Stop(context.Background()); err != nil {
			tb.Error(fmt.Errorf("postgres: cannot remove the container: %w", err))
		}
	})
	return c
}

// logPullsTo makes a start that pulls say so in the test's log when the
// caller set no logger, so a first run does not look hung. The start runs
// on the test's goroutine, so the test has not ended when it writes.
func logPullsTo(tb testing.TB, opts Options) Options {
	if opts.logger == nil {
		opts.pullNotice = func(image string) { tb.Log(pullingMessage + " (" + image + ")") }
	}
	return opts
}
