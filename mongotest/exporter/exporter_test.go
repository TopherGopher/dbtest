package exporter_test

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/exporter"
	old "github.com/tophergopher/dbtest/mongotest/exporter"
)

// Code written against the old path keeps building and does what the new
// package does. Nothing here reaches a server.
func TestCodeForTheOldPathStillWorks(t *testing.T) {
	var e old.Exporter = exporter.New("mongodb://a", "db", "coll")
	assert.Equal(t, e, old.New("mongodb://a", "db", "coll"), "the old New passes every argument through")

	// An empty database is refused before any connection is made.
	_, err := old.New("mongodb://a", "", "coll").WriteJSON(context.Background(), io.Discard, old.JSONOptions{Pretty: true})
	require.Error(t, err, "an export with no database must fail")
	assert.ErrorIs(t, err, old.ErrExport, "callers of the old path check errors against its ErrExport")
}
