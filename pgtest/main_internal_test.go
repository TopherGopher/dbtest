package pgtest

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mainRun is runMain with fakes, and a record of what it called and in what
// order.
type mainRun struct {
	code   int
	stderr bytes.Buffer
	calls  []string
	used   *Instance
}

// runFake calls runMain with a start that gives the instance or fails, a run
// that returns ran, and a stop that returns stopErr.
func runFake(startErr error, ran int, stopErr error) *mainRun {
	r := &mainRun{}
	inst := &Instance{}
	r.code = runMain(
		func() int { r.calls = append(r.calls, "run"); return ran },
		func() (*Instance, error) {
			r.calls = append(r.calls, "start")
			if startErr != nil {
				return nil, startErr
			}
			return inst, nil
		},
		func(*Instance) error { r.calls = append(r.calls, "stop"); return stopErr },
		func(got *Instance) { r.calls = append(r.calls, "use"); r.used = got },
		&r.stderr,
	)
	return r
}

func TestRunMainStartFailureIsExitCodeOne(t *testing.T) {
	r := runFake(errors.New("no daemon"), 0, nil)

	assert.Equal(t, 1, r.code, "a server that cannot start fails the run")
	assert.NotEmpty(t, r.stderr.String(), "and the reason is printed")
	assert.Equal(t, []string{"start"}, r.calls, "neither the callback nor the tests run, and there is nothing to stop")
}

func TestRunMainGivesTheCallbackTheInstanceBeforeTheTests(t *testing.T) {
	r := runFake(nil, 0, nil)

	assert.Equal(t, 0, r.code, "passing tests and a clean stop exit 0")
	assert.Equal(t, []string{"start", "use", "run", "stop"}, r.calls, "the callback sees the server before any test does, and the server stops last")
	require.NotNil(t, r.used, "the callback is given an instance")
	assert.Empty(t, r.stderr.String(), "nothing is printed when all goes well")
}

func TestRunMainKeepsAFailingRunsExitCode(t *testing.T) {
	r := runFake(nil, 1, nil)

	assert.Equal(t, 1, r.code, "failing tests fail the run")
	assert.Equal(t, []string{"start", "use", "run", "stop"}, r.calls, "and the server is still stopped")
}

func TestRunMainFailsAPassingRunWhenTheServerCannotBeStopped(t *testing.T) {
	r := runFake(nil, 0, errors.New("daemon refused"))

	assert.Equal(t, 1, r.code, "a container left running fails an otherwise green run")
	assert.NotEmpty(t, r.stderr.String(), "and the error is printed")
}

func TestRunMainDoesNotHideAFailingRunsExitCode(t *testing.T) {
	r := runFake(nil, 2, errors.New("daemon refused"))

	assert.Equal(t, 2, r.code, "the run's own code is kept")
	assert.NotEmpty(t, r.stderr.String(), "and the stop failure is still printed")
}

func TestRunMainWithANilCallbackStartsNothing(t *testing.T) {
	var stderr bytes.Buffer
	started := false

	code := runMain(
		func() int { return 0 },
		func() (*Instance, error) { started = true; return &Instance{}, nil },
		func(*Instance) error { return nil },
		nil,
		&stderr,
	)

	assert.Equal(t, 1, code, "a missing callback fails the run")
	assert.False(t, started, "and no container is started to leak")
	assert.NotEmpty(t, stderr.String(), "and the mistake is printed")
}

func TestRunMainStopsTheServerWhenTheCallbackPanics(t *testing.T) {
	var calls []string

	assert.Panics(t, func() {
		runMain(
			func() int { calls = append(calls, "run"); return 0 },
			func() (*Instance, error) { calls = append(calls, "start"); return &Instance{}, nil },
			func(*Instance) error { calls = append(calls, "stop"); return nil },
			func(*Instance) { panic("the callback failed") },
			&bytes.Buffer{},
		)
	}, "the panic is not swallowed")

	assert.Equal(t, []string{"start", "stop"}, calls, "the server is stopped once, and no test runs")
}

func TestRunMainStopsTheServerOnceOnEveryPathThatStartedIt(t *testing.T) {
	for name, c := range map[string]struct {
		ran     int
		stopErr error
	}{
		"passing":          {0, nil},
		"failing":          {1, nil},
		"stop fails":       {0, errors.New("daemon refused")},
		"failing and stop": {2, errors.New("daemon refused")},
	} {
		t.Run(name, func(t *testing.T) {
			r := runFake(nil, c.ran, c.stopErr)

			stops := 0
			for _, call := range r.calls {
				if call == "stop" {
					stops++
				}
			}
			assert.Equal(t, 1, stops, "the server is stopped exactly once")
		})
	}
}

func TestAFailedStopNamesTheContainer(t *testing.T) {
	cause := errors.New("daemon refused")

	err := describeStopError("mongotest-1a2b3c4d", fmt.Errorf("wrapped: %w", cause))

	require.Error(t, err, "a failed stop is an error")
	assert.ErrorIs(t, err, cause, "the original error still matches")
	assert.Contains(t, err.Error(), "mongotest-1a2b3c4d", "the container's name is there to remove it by hand")
	assert.NoError(t, describeStopError("mongotest-1a2b3c4d", nil), "a clean stop is not an error")
}

func TestAStopThatFoundHeldConnectionsStillMatchesTheSentinel(t *testing.T) {
	err := describeStopError("dbtest-postgres-1a2b3c4d", fmt.Errorf("%w: one", ErrConnectionsHeld))

	assert.ErrorIs(t, err, ErrConnectionsHeld, "a caller can still tell held connections apart")
	assert.Contains(t, err.Error(), "dbtest-postgres-1a2b3c4d", "and the container is named")
}
