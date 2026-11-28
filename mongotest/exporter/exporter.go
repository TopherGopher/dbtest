// Package exporter is the old path of github.com/tophergopher/dbtest/exporter,
// which writes a MongoDB collection out as JSON or CSV. Each name here stands
// for the same name in the new package, so code that uses this path keeps
// building.
//
// Deprecated: import github.com/tophergopher/dbtest/exporter instead. v0.4.0
// is this path's last version; later fixes go to the new path only.
package exporter

import "github.com/tophergopher/dbtest/exporter"

// ErrExport is the new package's ErrExport, so errors.Is matches either.
var ErrExport = exporter.ErrExport

// Exporter is [exporter.Exporter], an export of one collection. Its methods
// are documented there.
type Exporter = exporter.Exporter

// JSONOptions is [exporter.JSONOptions], which controls the layout of
// WriteJSON's output.
type JSONOptions = exporter.JSONOptions

// New returns an Exporter for every document in database.collection on the
// server at uri, a MongoDB connection string.
func New(uri, database, collection string) Exporter {
	return exporter.New(uri, database, collection)
}
