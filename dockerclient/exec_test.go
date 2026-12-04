package dockerclient_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
)

func TestWaitExecExitPollsUntilTheExecFinishes(t *testing.T) {
	calls := 0
	m := &dockermock.Mock{ExecInspectFunc: func(context.Context, string) (dockerclient.ExecInspect, error) {
		calls++
		return dockerclient.ExecInspect{Running: calls <= 2, ExitCode: 3}, nil
	}}
	code, err := dockerclient.WaitExecExit(context.Background(), m, "e")
	require.NoError(t, err, "an exec that finishes is not an error")
	assert.Equal(t, 3, code, "the exit code of the finished exec is returned")
}

func TestWaitExecExitReturnsWhenContextEnds(t *testing.T) {
	m := &dockermock.Mock{ExecInspectFunc: func(context.Context, string) (dockerclient.ExecInspect, error) {
		return dockerclient.ExecInspect{Running: true}, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err = dockerclient.WaitExecExit(ctx, m, "e")
	}()
	select {
	case <-done:
		assert.ErrorIs(t, err, context.DeadlineExceeded, "an exec still running when the context ends returns the context's error")
	case <-time.After(5 * time.Second):
		t.Fatal("WaitExecExit did not return after its context ended")
	}
}
