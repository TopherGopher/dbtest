package pgtest

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// silentServer accepts connections and never replies, and returns its
// address.
func silentServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err, "a port is free")
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conns = append(conns, conn)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
		for _, conn := range conns {
			conn.Close()
		}
	})
	return listener.Addr().String()
}

func TestAttachGivesUpOnAServerThatNeverAnswers(t *testing.T) {
	// It sets a package variable, so it cannot run in parallel.
	cases := []struct {
		name, query string
		limit       time.Duration
	}{
		{"default limit", "", 200 * time.Millisecond},
		{"connect_timeout in the URI wins", "&connect_timeout=1", time.Minute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			old := attachConnectTimeout
			attachConnectTimeout = c.limit
			t.Cleanup(func() { attachConnectTimeout = old })
			uri := "postgres://someone:secret@" + silentServer(t) + "/app?sslmode=disable" + c.query
			start := time.Now()

			_, err := Attach(context.Background(), uri)

			assert.ErrorIs(t, err, ErrNotConnected, "a server that never answers is reported as not connected")
			assert.Less(t, time.Since(start), 10*time.Second, "and Attach gives up quickly")
		})
	}
}
