package mongod_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/mongod"
)

// The container lasts as long as the test that asked for it, and is gone
// once that test ends, without the test removing it.
func TestRunRemovesTheContainerWhenTheTestEnds(t *testing.T) {
	m, _ := readyMock(t)
	t.Run("a test that needs a container", func(t *testing.T) {
		c := mongod.RunWithOptions(t, mongod.DefaultOptions().WithDocker(m))
		require.NotNil(t, c, "Run hands back the running container")
		assert.Empty(t, m.CallsTo("ContainerRemove"), "the container lasts while the test runs")
	})
	assert.Len(t, m.CallsTo("ContainerRemove"), 1, "the container is removed when the test ends")
}

// A start that fails stops the test there, carrying the reason, so the test
// never goes on with no container.
func TestRunFailsTheTestWhenTheStartFails(t *testing.T) {
	refused := errors.New("the daemon refused the create")
	m, _ := readyMock(t)
	m.ContainerCreateFunc = func(context.Context, string, dockerclient.ContainerConfig) (string, []string, error) {
		return "", nil, refused
	}
	tb := &testStandIn{TB: t}

	returned := false
	inGoroutine(func() {
		mongod.RunWithOptions(tb, mongod.DefaultOptions().WithDocker(m))
		returned = true
	})

	assert.True(t, tb.Failed(), "a failed start fails the test")
	assert.True(t, tb.stopped, "a failed start stops the test")
	assert.False(t, returned, "the test goes no further than the failed start")
	assert.ErrorIs(t, tb.failure(), refused, "the failure carries why the start failed")
}

// A container that could not be removed fails the test, so it is not left
// running unnoticed.
func TestRunReportsAContainerThatCouldNotBeRemoved(t *testing.T) {
	refused := errors.New("the daemon refused the removal")
	m, _ := readyMock(t)
	m.ContainerRemoveFunc = func(context.Context, string, dockerclient.RemoveOptions) error {
		return refused
	}
	tb := &testStandIn{TB: t}
	var c *mongod.Container
	inGoroutine(func() { c = mongod.RunWithOptions(tb, mongod.DefaultOptions().WithDocker(m)) })
	require.False(t, tb.Failed(), "the start itself succeeds")
	// Let the removal through in the end, or the reaper would still hold
	// the container when a later test reaps.
	t.Cleanup(func() {
		m.ContainerRemoveFunc = nil
		assert.NoError(t, c.Stop(context.Background()), "a second Stop removes the container")
	})

	tb.end()

	assert.ErrorIs(t, tb.failure(), refused, "the test fails with why the container stayed")
}

// A first run pulls for minutes, so with no logger the test's own log says so.
func TestRunTellsTheTestsLogThatItIsPullingWhenNoLoggerIsSet(t *testing.T) {
	t.Setenv(mongod.EnvImages, "") // CI sets it for the integration tests
	m, _ := readyMock(t)
	missingUntilPulled(m)
	m.HostFunc = t.Name // no other test shares this daemon's pull
	tb := &testStandIn{TB: t}

	inGoroutine(func() { mongod.RunWithOptions(tb, mongod.DefaultOptions().WithDocker(m)) })
	t.Cleanup(tb.end)

	require.False(t, tb.Failed(), "the start succeeds")
	require.Len(t, tb.logged, 1, "the pull is announced once, and nothing else is logged")
	assert.Contains(t, tb.logged[0], "docker.io/library/mongo:8.0", "naming the image")
}

// A caller who set a logger gets every line there, and the test's log stays
// as it was.
func TestRunLeavesTheTestsLogAloneWhenALoggerIsSet(t *testing.T) {
	t.Setenv(mongod.EnvImages, "") // CI sets it for the integration tests
	m, _ := readyMock(t)
	missingUntilPulled(m)
	m.HostFunc = t.Name // no other test shares this daemon's pull
	tb := &testStandIn{TB: t}
	logger := &levelLogger{}

	inGoroutine(func() { mongod.RunWithOptions(tb, mongod.DefaultOptions().WithDocker(m).WithLogger(logger)) })
	t.Cleanup(tb.end)

	require.False(t, tb.Failed(), "the start succeeds")
	assert.Empty(t, tb.logged, "nothing goes to the test's log")
	assert.NotEmpty(t, logger.at("info"), "the logger gets the pulling line")
}

// An image the daemon has needs no pull, so there is nothing to announce.
func TestRunSaysNothingToTheTestsLogWhenTheImageIsPresent(t *testing.T) {
	m, _ := readyMock(t)
	tb := &testStandIn{TB: t}

	inGoroutine(func() { mongod.RunWithOptions(tb, mongod.DefaultOptions().WithDocker(m)) })
	t.Cleanup(tb.end)

	require.False(t, tb.Failed(), "the start succeeds")
	assert.Empty(t, tb.logged, "nothing goes to the test's log")
}
