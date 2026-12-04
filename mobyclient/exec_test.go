package mobyclient

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestExecStartToReturnsWhenContextIsCancelled(t *testing.T) {
	d, _ := newTestDaemon(t)
	holdExecStream(t, d)
	c, err := New(WithHost(d.Host()))
	require.NoError(t, err, "constructing the client")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	err = c.ExecStartTo(ctx, "exec-1", nil, nil)
	assert.ErrorIs(t, err, context.Canceled, "a cancelled context must end ExecStartTo with the context's error")
	assert.Less(t, time.Since(start), 2*time.Second, "ExecStartTo must not wait for the command to end")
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
	start := time.Now()
	_, err = c.Exec(ctx, "abc", "sleep", "60")
	assert.True(t, errors.Is(err, context.DeadlineExceeded), "a passed deadline must end Exec with the context's error")
	assert.Less(t, time.Since(start), 2*time.Second, "Exec must not wait for the command to end")
}
