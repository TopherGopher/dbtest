package mobyclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
)

func TestImagePullContextEndsDuringTheStream(t *testing.T) {
	d, _ := newTestDaemon(t)
	d.Handle("POST", "/images/create", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"status":"Pulling from library/mongo","id":"8"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = c.ImagePull(ctx, "mongo:8")
	assert.ErrorIs(t, err, context.DeadlineExceeded, "a pull the context ended must return the context's error")
	assert.NotErrorIs(t, err, dockerclient.ErrPull, "a pull the context ended is not a failed pull")
}

func TestImagePullFailureHoldsTheDaemonsMessageOnce(t *testing.T) {
	d, _ := newTestDaemon(t)
	d.Handle("POST", "/images/create", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"status":"Pulling from library/mongo","id":"nope"}`)
		fmt.Fprintln(w, `{"errorDetail":{"message":"manifest for mongo:nope not found: manifest unknown"},"error":"manifest for mongo:nope not found: manifest unknown"}`)
	})
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")
	err = c.ImagePull(context.Background(), "mongo:nope")
	require.ErrorIs(t, err, dockerclient.ErrPull, "an error line in the stream must surface as a pull failure")
	var pe *dockerclient.PullError
	require.True(t, errors.As(err, &pe), "callers can extract the typed PullError")
	assert.Equal(t, "manifest for mongo:nope not found: manifest unknown", pe.Message, "the daemon's message is kept")
	assert.NoError(t, pe.Err, "the message must not be held a second time as the cause")
}
