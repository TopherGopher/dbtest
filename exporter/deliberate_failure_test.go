package exporter_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDeliberateFailure fails on purpose, to show what one failing module
// does to the Go workflow's run. The next commit removes it.
func TestDeliberateFailure(t *testing.T) {
	assert.Fail(t, "deliberate failure, to show a failing module's job and the run's conclusion")
}
