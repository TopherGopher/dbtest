package dockerclient_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
)

// listedEntry is one entry read back from an archive under test.
type listedEntry struct {
	name string
	mode int64
	typ  byte
	body string
}

func readTarEntries(t testing.TB, b []byte) []listedEntry {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(b))
	var got []listedEntry
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err, "the archive must be a well-formed tar stream")
		body, err := io.ReadAll(tr)
		require.NoError(t, err, "reading entry %s", h.Name)
		got = append(got, listedEntry{h.Name, h.Mode, h.Typeflag, string(body)})
	}
	return got
}

func TestWriteTarStreamsToWriter(t *testing.T) {
	var buf bytes.Buffer
	err := dockerclient.WriteTar(&buf, []dockerclient.File{
		{Name: "mongo-tls/server.pem", Mode: 0o644, Content: []byte("cert+key")},
		{Name: "mongo-tls/ca.pem", Mode: 0o600, Content: []byte("ca")},
	})
	require.NoError(t, err, "writing a tar with two files under one directory")
	want := []listedEntry{
		{"mongo-tls/", 0o755, tar.TypeDir, ""},
		{"mongo-tls/server.pem", 0o644, tar.TypeReg, "cert+key"},
		{"mongo-tls/ca.pem", 0o600, tar.TypeReg, "ca"},
	}
	assert.Equal(t, want, readTarEntries(t, buf.Bytes()), "the archive must hold the directory entry first, then the files in order with their modes and content")
}

func TestWriteTarProducesTheGivenFiles(t *testing.T) {
	files := []dockerclient.File{
		{Name: "mongo-tls/server.pem", Mode: 0o640, Content: []byte("cert")},
		{Name: "mongo-tls/ca.pem", Content: []byte("ca")}, // Mode 0 must default to 0o644
	}
	var buf bytes.Buffer
	require.NoError(t, dockerclient.WriteTar(&buf, files), "writing a well-formed file list must not error")

	entries := readTar(t, buf.Bytes())
	require.Contains(t, entries, "mongo-tls/", "a directory entry must be written for the shared parent directory")
	require.Contains(t, entries, "mongo-tls/server.pem", "the first file must be present")
	require.Contains(t, entries, "mongo-tls/ca.pem", "the second file must be present")
	assert.Equal(t, "cert", string(entries["mongo-tls/server.pem"].body), "file content must round-trip exactly")
	assert.Equal(t, int64(0o640), entries["mongo-tls/server.pem"].mode, "an explicit mode must round-trip")
	assert.Equal(t, int64(0o644), entries["mongo-tls/ca.pem"].mode, "a zero Mode must default to 0o644")
}

type tarEntry struct {
	mode int64
	body []byte
}

// readTar decodes a tar archive built by WriteTar into a map keyed by entry
// name, for asserting on the files and directories it produced.
func readTar(t testing.TB, data []byte) map[string]tarEntry {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(data))
	out := map[string]tarEntry{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err, "reading a tar entry written by WriteTar")
		body, err := io.ReadAll(tr)
		require.NoError(t, err, "reading the body of tar entry %s", hdr.Name)
		out[hdr.Name] = tarEntry{mode: hdr.Mode, body: body}
	}
}
