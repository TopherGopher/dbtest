package mobyclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
)

// holdExecStream makes the daemon answer an exec start with one frame of
// output and then keep the stream open until the test ends.
func holdExecStream(t *testing.T, d *dockermock.Daemon) {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	d.Handle("POST", "/exec/{id}/start", func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijacking the connection: %v", err)
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.multiplexed-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		rw.Write(dockermock.Frame(dockermock.StreamStdout, "partial"))
		rw.Flush()
		<-release
	})
}

// within runs call, and fails the test if it has not returned after five
// seconds, so a client that ignores its context fails instead of hanging.
func within(t *testing.T, call func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not return after its context ended")
	}
}

func TestExecStartToReturnsWhenContextIsCancelled(t *testing.T) {
	d, _ := newTestDaemon(t)
	holdExecStream(t, d)
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	var out bytes.Buffer
	within(t, func() { err = c.ExecStartTo(ctx, "exec-1", &out, nil) })
	assert.ErrorIs(t, err, context.Canceled, "a cancelled context must end ExecStartTo with the context's error, not a truncated success")
}

func TestExecReturnsWhenDeadlinePasses(t *testing.T) {
	d, _ := newTestDaemon(t)
	holdExecStream(t, d)
	d.Handle("POST", "/containers/{id}/exec", func(w http.ResponseWriter, _ *http.Request) {
		dockermock.JSON(w, 201, map[string]any{"Id": "e"})
	})
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	within(t, func() { _, err = c.Exec(ctx, "abc", "sleep", "60") })
	assert.ErrorIs(t, err, context.DeadlineExceeded, "a passed deadline must end Exec with the context's error")
}

func TestExecStartToCutMidFrameIsAStreamError(t *testing.T) {
	d, _ := newTestDaemon(t)
	d.Handle("POST", "/exec/{id}/start", func(w http.ResponseWriter, _ *http.Request) {
		// The header and two bytes of the payload, then the end of the stream.
		dockermock.Hijack(w, dockermock.Frame(dockermock.StreamStdout, "hello")[:10])
	})
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")
	err = c.ExecStartTo(context.Background(), "e", nil, nil)
	require.ErrorIs(t, err, dockerclient.ErrStream, "a stream cut mid-frame is a stream error")
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "the underlying cause is an unexpected EOF")
}
