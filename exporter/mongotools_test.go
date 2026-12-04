package exporter_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/exporter"
	"github.com/tophergopher/dbtest/mongod"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// csvFields are the columns of the CSV exports, in order.
var csvFields = []string{"name", "n32", "f", "address.city", "quote", "multi", "when"}

// layout is one way the exporter and mongoexport write a collection, with
// the flags that make mongoexport and mongoimport use it.
type layout struct {
	name         string
	collection   string // where mongoimport puts what it reads
	json         exporter.JSONOptions
	csv          bool
	exportFlags  []string // for mongoexport
	importFlags  []string // for mongoimport
	smallAsInt32 bool     // relaxed JSON turns an int64 that fits in 32 bits into an int32
}

var layouts = []layout{
	{name: "relaxed", collection: "relaxed", smallAsInt32: true},
	{
		name: "canonical", collection: "canonical",
		json:        exporter.JSONOptions{Canonical: true},
		exportFlags: []string{"--jsonFormat=canonical"},
	},
	{
		name: "array", collection: "array", smallAsInt32: true,
		json:        exporter.JSONOptions{Array: true},
		exportFlags: []string{"--jsonArray"},
		importFlags: []string{"--jsonArray"},
	},
	{
		name: "csv", collection: "csv", csv: true,
		exportFlags: []string{"--type=csv", "--fields=" + strings.Join(csvFields, ",")},
		importFlags: []string{"--type=csv", "--headerline"},
	},
}

// testDocuments returns the two documents the tests export, Ada first.
func testDocuments(t testing.TB) (ada, bob bson.D) {
	t.Helper()
	dec, err := bson.ParseDecimal128("1.10")
	require.NoError(t, err, "the decimal parses")
	firstID, secondID := bson.NewObjectID(), bson.NewObjectID()
	when := bson.NewDateTimeFromTime(time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	ada = bson.D{
		{Key: "_id", Value: firstID},
		{Key: "name", Value: "Ada, Countess"},
		{Key: "quote", Value: `she said "hi"`},
		{Key: "multi", Value: "line one\nline two"},
		{Key: "n32", Value: int32(7)},
		{Key: "n64", Value: int64(1 << 40)},
		{Key: "small64", Value: int64(5)},
		{Key: "f", Value: 1.5},
		{Key: "whole", Value: 2.0},
		{Key: "dec", Value: dec},
		{Key: "when", Value: when},
		{Key: "bin", Value: bson.Binary{Data: []byte{1, 2, 3}}},
		{Key: "ok", Value: true},
		{Key: "nothing", Value: nil},
		{Key: "tags", Value: bson.A{"a", "b"}},
		{Key: "address", Value: bson.D{{Key: "city", Value: "London"}, {Key: "zip", Value: "N1"}}},
	}
	bob = bson.D{
		{Key: "_id", Value: secondID},
		{Key: "name", Value: "Bob"},
		{Key: "n32", Value: int32(-1)},
		{Key: "f", Value: 0.1},
		{Key: "when", Value: when},
		{Key: "address", Value: bson.D{{Key: "city", Value: "Paris"}}},
	}
	return ada, bob
}

// withSmallAsInt32 returns a copy of doc with small64 as an int32.
func withSmallAsInt32(doc bson.D) bson.D {
	out := make(bson.D, len(doc))
	copy(out, doc)
	for i, e := range out {
		if e.Key == "small64" {
			out[i].Value = int32(5)
		}
	}
	return out
}

// toolsServer is a mongod holding the test documents in app.source.
type toolsServer struct {
	c      *mongod.Container
	client *mongo.Client
	ada    bson.D
	bob    bson.D
}

// startToolsServer starts mongod and inserts the test documents. It needs a
// Docker daemon, and fails rather than skips without one.
func startToolsServer(t *testing.T) toolsServer {
	t.Helper()
	c := mongod.Run(t)
	client, err := mongo.Connect(options.Client().ApplyURI(c.URI()))
	require.NoError(t, err, "the driver connects to the container")
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	ada, bob := testDocuments(t)
	_, err = client.Database("app").Collection("source").InsertMany(t.Context(), []any{ada, bob})
	require.NoError(t, err, "the documents are inserted")
	return toolsServer{c: c, client: client, ada: ada, bob: bob}
}

// export has the exporter write app.collection, sorted by _id, in the layout.
func (s toolsServer) export(t *testing.T, collection string, l layout) string {
	t.Helper()
	return s.exportSorted(t, collection, l, `{"_id": 1}`)
}

// exportSorted is export in the order given.
func (s toolsServer) exportSorted(t *testing.T, collection string, l layout, order string) string {
	t.Helper()
	var out bytes.Buffer
	e := exporter.New(s.c.URI(), "app", collection).Sort(order)
	var err error
	if l.csv {
		_, err = e.WriteCSV(t.Context(), &out, csvFields)
	} else {
		_, err = e.WriteJSON(t.Context(), &out, l.json)
	}
	require.NoError(t, err, "the exporter writes %s", l.name)
	return out.String()
}

// mongoimport reads text into app.collection with the image's mongoimport.
func (s toolsServer) mongoimport(t *testing.T, collection, text string, flags []string) {
	t.Helper()
	// The flags are fixed constants, so they can be joined into the command;
	// the text reaches the shell as its $1, so no quoting can break it.
	command := `printf '%s' "$1" | mongoimport --quiet --maintainInsertionOrder --db=app --collection=` + collection
	for _, flag := range flags {
		command += " " + flag
	}
	result, err := s.c.Exec(t.Context(), "sh", "-c", command, "sh", text)
	require.NoError(t, err, "the command runs")
	require.Zero(t, result.ExitCode, "mongoimport succeeds: %s", result.Stderr)
}

// mongoexport writes app.source with the image's mongoexport, sorted by _id.
func (s toolsServer) mongoexport(t *testing.T, flags []string) string {
	t.Helper()
	cmd := append([]string{"mongoexport", "--quiet", "--db=app", "--collection=source", `--sort={"_id":1}`}, flags...)
	result, err := s.c.Exec(t.Context(), cmd...)
	require.NoError(t, err, "the command runs")
	require.Zero(t, result.ExitCode, "mongoexport succeeds: %s", result.Stderr)
	return result.Stdout
}

// find reads app.collection sorted by _id.
func (s toolsServer) find(t *testing.T, collection string) []bson.D {
	t.Helper()
	cursor, err := s.client.Database("app").Collection(collection).Find(t.Context(),
		bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	require.NoError(t, err, "the collection is read")
	var docs []bson.D
	require.NoError(t, cursor.All(t.Context(), &docs), "the documents decode")
	return docs
}

// parseDocuments reads JSON output, one Extended JSON document per line or
// one array of them, as documents.
func parseDocuments(t *testing.T, text string, array bool) []bson.D {
	t.Helper()
	var lines []string
	if array {
		var elements []json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(text), &elements), "the output is a JSON array")
		for _, element := range elements {
			lines = append(lines, string(element))
		}
	} else {
		lines = strings.Split(strings.TrimSpace(text), "\n")
	}
	require.Len(t, lines, 2, "both documents are exported")
	var docs []bson.D
	for _, line := range lines {
		var doc bson.D
		require.NoError(t, bson.UnmarshalExtJSON([]byte(line), false, &doc), "each document is Extended JSON")
		docs = append(docs, doc)
	}
	return docs
}

// parseCSV reads CSV output as records.
func parseCSV(t *testing.T, text string) [][]string {
	t.Helper()
	records, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	require.NoError(t, err, "the output is CSV")
	require.Len(t, records, 3, "a header and both documents are exported")
	return records
}

func TestIntegrationMongoimportReadsWhatTheExporterWrites(t *testing.T) {
	s := startToolsServer(t)
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			text := s.export(t, "source", l)

			s.mongoimport(t, l.collection, text, l.importFlags)

			if l.csv {
				n, err := s.client.Database("app").Collection(l.collection).CountDocuments(t.Context(), bson.D{})
				require.NoError(t, err, "the imported collection is counted")
				require.EqualValues(t, 2, n, "mongoimport wrote both documents")
				// mongoimport made new _id values, so sort by a field it kept.
				first := s.exportSorted(t, "source", l, `{"name": 1}`)
				again := s.exportSorted(t, l.collection, l, `{"name": 1}`)
				assert.Equal(t, parseCSV(t, first), parseCSV(t, again), "the imported collection exports as the same records")
				return
			}
			want := []bson.D{s.ada, s.bob}
			if l.smallAsInt32 {
				want = []bson.D{withSmallAsInt32(s.ada), s.bob}
			}
			assert.Equal(t, want, s.find(t, l.collection), "every document comes back as it was")
		})
	}
}

func TestIntegrationTheExporterWritesWhatMongoexportWrites(t *testing.T) {
	s := startToolsServer(t)
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			ours := s.export(t, "source", l)

			theirs := s.mongoexport(t, l.exportFlags)

			if l.csv {
				assert.Equal(t, parseCSV(t, theirs), parseCSV(t, ours), "the same records")
				return
			}
			array := l.json.Array
			assert.Equal(t, parseDocuments(t, theirs, array), parseDocuments(t, ours, array), "the same documents")
		})
	}
}
