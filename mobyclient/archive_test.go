package mobyclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
)

// failsAfterSome yields a few bytes and then an error.
type failsAfterSome struct{ sent bool }

func (f *failsAfterSome) Read(p []byte) (int, error) {
	if f.sent {
		return 0, errors.New("the disk went away")
	}
	f.sent = true
	return copy(p, "some"), nil
}

func TestCopyToContainerReportsAReaderThatFails(t *testing.T) {
	d, _ := newTestDaemon(t)
	d.Handle("PUT", "/containers/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(200)
	})
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")
	files := []dockerclient.File{{Name: "a", Reader: &failsAfterSome{}, Size: 100}}
	err = c.CopyToContainer(context.Background(), "abc", "/etc", files)
	assert.ErrorIs(t, err, dockerclient.ErrStream, "a reader that fails partway must be a stream error, not a request failure")
}
