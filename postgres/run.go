package postgres

import (
	"context"
	"testing"
)

// Run starts PostgreSQL with the default options for a test, and removes the
// container when the test ends. A failed start fails the test, as does a
// container that cannot be removed.
func Run(tb testing.TB) *Container {
	tb.Helper()
	return RunWithOptions(tb, DefaultOptions())
}

// RunWithOptions is Run with options.
func RunWithOptions(tb testing.TB, opts Options) *Container {
	tb.Helper()
	c, err := StartWithOptions(tb.Context(), opts)
	if err != nil {
		tb.Fatal(err)
	}
	// The test's context has ended by the time cleanup runs; Stop removes
	// the container all the same.
	tb.Cleanup(func() {
		if err := c.Stop(context.Background()); err != nil {
			tb.Error(err)
		}
	})
	return c
}
