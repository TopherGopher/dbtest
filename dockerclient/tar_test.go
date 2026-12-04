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

// tarEntry is one entry read back from an archive under test.
type tarEntry struct {
	name string
	mode int64
	typ  byte
	body string
}

func readTar(t testing.TB, b []byte) []tarEntry {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(b))
	var got []tarEntry
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return got
		}
		require.NoError(t, err, "the archive must be a well-formed tar stream")
		body, err := io.ReadAll(tr)
		require.NoError(t, err, "reading entry %s", h.Name)
		got = append(got, tarEntry{h.Name, h.Mode, h.Typeflag, string(body)})
	}
}

func TestWriteTarProducesTheGivenFiles(t *testing.T) {
	var buf bytes.Buffer
	err := dockerclient.WriteTar(&buf, []dockerclient.File{
		{Name: "mongo-tls/server.pem", Mode: 0o640, Content: []byte("cert+key")},
		{Name: "mongo-tls/ca.pem", Mode: 0o600, Content: []byte("ca")},
		{Name: "mongo-tls/other.pem", Content: []byte("x")}, // Mode 0 must default to 0o644
	})
	require.NoError(t, err, "writing a well-formed file list must not error")
	want := []tarEntry{
		{"mongo-tls/", 0o755, tar.TypeDir, ""},
		{"mongo-tls/server.pem", 0o640, tar.TypeReg, "cert+key"},
		{"mongo-tls/ca.pem", 0o600, tar.TypeReg, "ca"},
		{"mongo-tls/other.pem", 0o644, tar.TypeReg, "x"},
	}
	assert.Equal(t, want, readTar(t, buf.Bytes()), "the archive must hold the directory entry first, then the files in order with their modes and content")
}
