package dockerclient_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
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

// archiveOf writes one file with WriteTar and returns the archive.
func archiveOf(t testing.TB, f dockerclient.File) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, dockerclient.WriteTar(&buf, []dockerclient.File{f}), "writing %s", f.Name)
	return buf.Bytes()
}

// onlyReader hides every method of r but Read, so it reports no size.
type onlyReader struct{ r io.Reader }

func (o onlyReader) Read(p []byte) (int, error) { return o.r.Read(p) }

func TestWriteTarStreamsAReaderLikeContent(t *testing.T) {
	fromContent := archiveOf(t, dockerclient.File{Name: "d/a", Mode: 0o600, Content: []byte("hello")})
	fromReader := archiveOf(t, dockerclient.File{Name: "d/a", Mode: 0o600, Reader: onlyReader{strings.NewReader("hello")}, Size: 5})
	assert.Equal(t, readTar(t, fromContent), readTar(t, fromReader), "a reader must produce the same entries as the same bytes in Content")
}

func TestWriteTarFindsTheSizeOfABuffer(t *testing.T) {
	got := readTar(t, archiveOf(t, dockerclient.File{Name: "a", Reader: bytes.NewBufferString("from a buffer")}))
	require.Len(t, got, 1, "one file")
	assert.Equal(t, "from a buffer", got[0].body, "the buffer's bytes must be in the archive with no Size set")
}

func tempFile(t testing.TB, content string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "file")
	require.NoError(t, err, "creating a temporary file")
	t.Cleanup(func() { f.Close() })
	_, err = f.WriteString(content)
	require.NoError(t, err, "filling the temporary file")
	_, err = f.Seek(0, io.SeekStart)
	require.NoError(t, err, "rewinding the temporary file")
	return f
}

func TestWriteTarFindsTheSizeOfAFile(t *testing.T) {
	got := readTar(t, archiveOf(t, dockerclient.File{Name: "a", Reader: tempFile(t, "from a file")}))
	require.Len(t, got, 1, "one file")
	assert.Equal(t, "from a file", got[0].body, "the file's bytes must be in the archive with no Size set")
}

func TestWriteTarCopiesOnlyTheRestOfAPartlyReadFile(t *testing.T) {
	f := tempFile(t, "skipped|kept")
	_, err := io.CopyN(io.Discard, f, int64(len("skipped|")))
	require.NoError(t, err, "reading the start of the file")
	got := readTar(t, archiveOf(t, dockerclient.File{Name: "a", Reader: f}))
	require.Len(t, got, 1, "one file")
	assert.Equal(t, "kept", got[0].body, "only what is left of the file must be copied")
}

// lyingLen yields its bytes but reports a different Len.
type lyingLen struct{ io.Reader }

func (lyingLen) Len() int { return 99 }

func TestWriteTarPrefersAGivenSize(t *testing.T) {
	f := dockerclient.File{Name: "a", Reader: lyingLen{strings.NewReader("0123")}, Size: 4}
	got := readTar(t, archiveOf(t, f))
	require.Len(t, got, 1, "one file")
	assert.Equal(t, "0123", got[0].body, "a non-zero Size must win over what the reader's Len reports")
}

func TestWriteTarRefusesAReaderThatDisagreesWithItsSize(t *testing.T) {
	for name, f := range map[string]dockerclient.File{
		"fewer bytes": {Name: "short.txt", Reader: onlyReader{strings.NewReader("abc")}, Size: 10},
		"more bytes":  {Name: "long.txt", Reader: onlyReader{strings.NewReader("abcdefghij")}, Size: 3},
	} {
		err := dockerclient.WriteTar(io.Discard, []dockerclient.File{f})
		var se *dockerclient.StreamError
		require.ErrorAs(t, err, &se, "%s must be a stream error", name)
		assert.ErrorIs(t, err, dockerclient.ErrStream, "%s must match ErrStream", name)
		assert.Contains(t, se.Problem, f.Name, "%s: the error must name the file", name)
	}
}

func TestValidateFilesRefusesABadReaderFile(t *testing.T) {
	for name, f := range map[string]dockerclient.File{
		"Content and Reader":        {Name: "a", Content: []byte("x"), Reader: strings.NewReader("y")},
		"a negative Size":           {Name: "a", Reader: strings.NewReader("y"), Size: -1},
		"a Size with no Reader":     {Name: "a", Content: []byte("x"), Size: 1},
		"a reader with no size":     {Name: "a", Reader: onlyReader{strings.NewReader("y")}},
		"a pipe with no given size": {Name: "a", Reader: pipeReader(t)},
	} {
		err := dockerclient.ValidateFiles([]dockerclient.File{f})
		assert.ErrorIs(t, err, dockerclient.ErrInvalidArgument, "%s must be refused as an invalid argument", name)
	}
}

func pipeReader(t testing.TB) io.Reader {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err, "creating a pipe")
	t.Cleanup(func() { r.Close(); w.Close() })
	return r
}
