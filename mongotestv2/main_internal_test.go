package mongotestv2

import (
	"bytes"
	"errors"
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
