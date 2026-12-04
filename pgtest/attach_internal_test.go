package pgtest

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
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
		name, query, env string
		limit            time.Duration
		deadline         time.Duration
	}{
		{name: "default limit", limit: 200 * time.Millisecond},
		{name: "connect_timeout in the URI wins", query: "&connect_timeout=1", limit: time.Minute},
		{name: "PGCONNECT_TIMEOUT wins", env: "1", limit: time.Minute},
		{name: "a shorter ctx deadline wins", limit: time.Minute, deadline: time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// An empty value is unset to pgx, so the caller's own cannot
			// bypass the limit.
			t.Setenv("PGCONNECT_TIMEOUT", c.env)
			old := attachConnectTimeout
			attachConnectTimeout = c.limit
			t.Cleanup(func() { attachConnectTimeout = old })
			uri := "postgres://someone:secret@" + silentServer(t) + "/app?sslmode=disable" + c.query
			start := time.Now()

			ctx := context.Background()
			if c.deadline > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, c.deadline)
				t.Cleanup(cancel)
			}

			_, err := Attach(ctx, uri)

			assert.ErrorIs(t, err, ErrNotConnected, "a server that never answers is reported as not connected")
			assert.Less(t, time.Since(start), 10*time.Second, "and Attach gives up quickly")
		})
	}
}

func TestPGVariablesListsTheSetOnesSortedWithoutValues(t *testing.T) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "PG") {
			t.Setenv(name, "")
		}
	}
	t.Setenv("PGSERVICE", "nosuch")
	t.Setenv("PGCONNECT_TIMEOUT", "abc")
	t.Setenv("PGPASSWORD", "hunter2")
	t.Setenv("PGHOST", "")

	assert.Equal(t, []string{"PGCONNECT_TIMEOUT", "PGPASSWORD", "PGSERVICE"}, pgVariables(),
		"the set variables are listed by name, sorted, and one set to nothing is left out")
}

func TestContainerURIErrorBlamesTheEnvironmentOnlyWhenAVariableIsSet(t *testing.T) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "PG") {
			t.Setenv(name, "")
		}
	}
	other := errors.New("some other failure")

	assert.Same(t, other, containerURIError(other), "an error that is not about the URI passes through")
	assert.Equal(t, ErrInvalidURI, containerURIError(ErrInvalidURI), "with no PG* variable set, the Attach error is returned unchanged")

	t.Setenv("PGSERVICE", "nosuch")
	assert.ErrorIs(t, containerURIError(other), other, "with a variable set, another error still passes through")
	err := containerURIError(ErrInvalidURI)
	assert.ErrorIs(t, err, ErrInvalidEnvironment, "an unreadable URI with a variable set is blamed on the environment")
	assert.NotErrorIs(t, err, ErrInvalidURI, "and not on the URI")
}
