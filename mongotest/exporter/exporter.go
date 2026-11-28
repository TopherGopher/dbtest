// Package exporter is the old path of github.com/tophergopher/dbtest/exporter,
// which writes a MongoDB collection out as JSON or CSV. Each name here is the
// new package's own, so code that uses this path keeps building.
//
// Deprecated: import github.com/tophergopher/dbtest/exporter instead. This
// path is removed in the release after v0.4.0.
package exporter

import "github.com/tophergopher/dbtest/exporter"

// ErrExport is the new package's ErrExport, so errors.Is matches either.
var ErrExport = exporter.ErrExport

// Exporter is an export of one collection.
type Exporter = exporter.Exporter

// JSONOptions controls the layout of WriteJSON's output.
type JSONOptions = exporter.JSONOptions

// New returns an Exporter for every document in database.collection on the
// server at uri, a MongoDB connection string.
func New(uri, database, collection string) Exporter {
	return exporter.New(uri, database, collection)
}
