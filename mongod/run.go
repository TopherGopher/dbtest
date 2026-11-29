package mongod

import (
	"context"
	"fmt"
	"testing"
)

// Run starts MongoDB for a test, with the default options, and removes the
// container when the test ends. If MongoDB does not start, Docker being
// unreachable included, Run fails the test: it is never skipped. A container
// that cannot be removed fails the test too.
func Run(tb testing.TB) *Container {
	tb.Helper()
	return RunWithOptions(tb, DefaultOptions())
}

// RunWithOptions is Run with the options StartWithOptions takes.
func RunWithOptions(tb testing.TB, opts Options) *Container {
	tb.Helper()
	c, err := StartWithOptions(tb.Context(), opts)
	if err != nil {
		tb.Fatal(fmt.Errorf("mongod: cannot start MongoDB: %w", err))
	}
	// tb.Context has ended by the time cleanup runs. Stop would cope with that,
	// but Background says plainly that the removal is not cut short; Stop
	// bounds it with a deadline of its own.
	tb.Cleanup(func() {
		tb.Helper()
		if err := c.Stop(context.Background()); err != nil {
			tb.Error(fmt.Errorf("mongod: cannot remove the container: %w", err))
		}
	})
	return c
}
