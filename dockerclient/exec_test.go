package dockerclient_test

import (
	"context"
	"testing"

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
