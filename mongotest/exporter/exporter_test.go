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

// Code written against the old path keeps building, its values are the new
// package's, and its errors match either package's ErrExport. The empty
// database is refused before any connection, so no server is needed.
func TestCodeForTheOldPathStillWorks(t *testing.T) {
	var e exporter.Exporter = old.New("mongodb://localhost:27017", "", "people")

	_, err := e.WriteJSON(context.Background(), io.Discard, old.JSONOptions{Pretty: true})
	require.Error(t, err, "an export with no database must fail")
	assert.ErrorIs(t, err, old.ErrExport, "callers of the old path check errors against its ErrExport")
	assert.ErrorIs(t, err, exporter.ErrExport, "an error from the old path matches the new ErrExport")
}
