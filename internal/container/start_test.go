package container_test

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
	"github.com/tophergopher/dbtest/internal/container"
)

// These test the start's contract with an image's package, which no image
// package can reach on its own because each sets the hooks it needs.

const (
	containerID   = "c0ffee"
	containerPort = "5432/tcp"
	hostPort      = 40000
)

// inspected is what the daemon reports for the container: running, its
// port published, and the given health status.
func inspected(health string) dockerclient.ContainerInspect {
	return dockerclient.ContainerInspect{
		ID: containerID,
		State: dockerclient.ContainerState{Status: "running", Running: true,
			Health: dockerclient.ContainerHealth{Status: health}},
		NetworkSettings: dockerclient.NetworkSettings{Ports: map[string][]dockerclient.PortBinding{
			containerPort: {{HostIP: "127.0.0.1", HostPort: strconv.Itoa(hostPort)}},
		}},
	}
}

// daemon is a mocked daemon that creates the container and reports it as
// inspect says.
func daemon(inspect func(calls int) (dockerclient.ContainerInspect, error)) *dockermock.Mock {
	var calls atomic.Int32
	return &dockermock.Mock{
		ContainerCreateFunc: func(context.Context, string, dockerclient.ContainerConfig) (string, []string, error) {
			return containerID, nil, nil
		},
		ContainerInspectFunc: func(context.Context, string) (dockerclient.ContainerInspect, error) {
			return inspect(int(calls.Add(1)))
		},
	}
}

// spec is a start with no hooks at all.
func spec(timeout time.Duration) container.Spec {
	return container.Spec{
		Request: dockerclient.ContainerConfig{Image: "postgres:17"}, Port: containerPort,
		Host: "127.0.0.1", StartTimeout: timeout,
	}
}

func newContainer(m *dockermock.Mock) *container.Container {
	return container.New("pg-test", m, dockerclient.NopLogger())
}

func TestAStartNeedsNoHooks(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })

	reached, err := newContainer(m).Start(t.Context(), spec(time.Second))

	require.NoError(t, err, "with no hooks the container is ready once it runs and its port is published")
	assert.Equal(t, container.Endpoint{Host: "127.0.0.1", Port: hostPort}, reached, "the start returns the host and the published port")
}

// Every container carries the label the cleanup command finds, whatever the
// image's package asked for, so no package can forget it.
func TestEveryContainerCarriesTheSharedLabel(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })
	s := spec(time.Second)
	s.Request.Labels = map[string]string{"team": "orders"}

	_, err := newContainer(m).Start(t.Context(), s)

	require.NoError(t, err, "the start succeeds")
	calls := m.CallsTo("ContainerCreate")
	require.Len(t, calls, 1, "one container is created")
	request, _ := calls[0].Args[1].(dockerclient.ContainerConfig)
	assert.Equal(t, container.LabelValue, request.Labels[container.LabelKey], "the shared label is added")
	assert.Equal(t, "orders", request.Labels["team"], "beside the package's own")
	assert.NotContains(t, s.Request.Labels, container.LabelKey, "without changing the caller's map")
}

// onNetwork is what the daemon reports for a running container on network,
// with nothing published.
func onNetwork(network, address string) dockerclient.ContainerInspect {
	return dockerclient.ContainerInspect{
		ID:    containerID,
		State: dockerclient.ContainerState{Status: "running", Running: true},
		NetworkSettings: dockerclient.NetworkSettings{Networks: map[string]dockerclient.NetworkEndpoint{
			network: {IPAddress: address},
		}},
	}
}

func TestAContainerOnASharedNetworkIsReachedAtItsAddressThere(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return onNetwork("ci-net", "172.18.0.5"), nil })
	s := spec(time.Second)
	s.Network, s.NetworkPort, s.Host = "ci-net", 6000, ""
	var asked container.Endpoint
	s.Ready = func(_ context.Context, host string, port int, _ func(context.Context) error) error {
		asked = container.Endpoint{Host: host, Port: port}
		return nil
	}

	reached, err := newContainer(m).Start(t.Context(), s)

	require.NoError(t, err, "a container on the shared network needs no published port")
	want := container.Endpoint{Host: "172.18.0.5", Port: 6000}
	assert.Equal(t, want, reached, "the container is reached at its address on the network, on the port it listens on there")
	assert.Equal(t, want, asked, "readiness is asked where the caller will connect")
}

func TestAContainerWithNoAddressOnTheNetworkCannotBeReached(t *testing.T) {
	cases := map[string]dockerclient.ContainerInspect{
		"on another network":          onNetwork("other-net", "172.19.0.5"),
		"on it, with no IPv4 address": onNetwork("ci-net", ""),
	}
	for name, info := range cases {
		t.Run(name, func(t *testing.T) {
			m := daemon(func(int) (dockerclient.ContainerInspect, error) { return info, nil })
			s := spec(time.Second)
			s.Network, s.NetworkPort = "ci-net", 6000

			_, err := newContainer(m).Start(t.Context(), s)

			require.Error(t, err, "with no address on the network there is nothing to connect to")
			assert.ErrorIs(t, err, dockerclient.ErrDaemonResponse, "the daemon did not put the container where it was asked to")
			assert.NotErrorIs(t, err, container.ErrNoPublishedPort, "no port was meant to be published, so that is not the problem")
			assert.Len(t, m.CallsTo("ContainerRemove"), 1, "and the container is removed")
		})
	}
}

func TestAStartWaitsForADeclaredHealthCheck(t *testing.T) {
	m := daemon(func(calls int) (dockerclient.ContainerInspect, error) {
		if calls < 4 {
			return inspected("starting"), nil
		}
		return inspected("healthy"), nil
	})

	_, err := newContainer(m).Start(t.Context(), spec(10*time.Second))

	require.NoError(t, err, "the start succeeds once the health check passes")
	assert.GreaterOrEqual(t, len(m.CallsTo("ContainerInspect")), 4, "and not before")
}

// A Ready hook that never calls whileOpen does not skip the image's health
// check.
func TestAReadyHookThatIgnoresWhileOpenStillWaitsForTheHealthCheck(t *testing.T) {
	m := daemon(func(calls int) (dockerclient.ContainerInspect, error) {
		if calls < 4 {
			return inspected("starting"), nil
		}
		return inspected("healthy"), nil
	})
	s := spec(10 * time.Second)
	s.Ready = func(context.Context, string, int, func(context.Context) error) error { return nil }

	_, err := newContainer(m).Start(t.Context(), s)

	require.NoError(t, err, "the start succeeds once the health check passes")
	assert.GreaterOrEqual(t, len(m.CallsTo("ContainerInspect")), 4, "and not before")
}

func TestAHealthCheckThatNeverPassesIsNotReady(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected("starting"), nil })

	_, err := newContainer(m).Start(t.Context(), spec(200*time.Millisecond))

	require.ErrorIs(t, err, container.ErrNotReady, "the start runs out of time")
	assert.Len(t, m.CallsTo("ContainerRemove"), 1, "and removes the container")
}

// A container that exits while its health check has not passed will never
// be ready, so the start ends without waiting out its timeout.
func TestAContainerThatExitsWhileUnhealthyEndsTheStart(t *testing.T) {
	m := daemon(func(calls int) (dockerclient.ContainerInspect, error) {
		if calls < 3 {
			return inspected("starting"), nil
		}
		return dockerclient.ContainerInspect{ID: containerID, State: dockerclient.ContainerState{Status: "exited", ExitCode: 1}}, nil
	})
	started := time.Now()

	_, err := newContainer(m).Start(t.Context(), spec(time.Minute))

	require.ErrorIs(t, err, container.ErrExited, "a container that has exited is reported as such")
	assert.Less(t, time.Since(started), 10*time.Second, "without waiting out the start timeout")
}

func TestWithNoPullAMissingImageFailsTheCreate(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })
	m.ContainerCreateFunc = func(context.Context, string, dockerclient.ContainerConfig) (string, []string, error) {
		return "", nil, dockerclient.ErrNotFound
	}

	_, err := newContainer(m).Start(t.Context(), spec(time.Second))

	require.ErrorIs(t, err, dockerclient.ErrNotFound, "the daemon's error is kept")
	var failed *container.StartError
	require.ErrorAs(t, err, &failed, "and says which step failed")
	assert.Equal(t, container.OpCreate, failed.Op, "creating the container")
}

// A pull's own refusal is not the context's doing, even if the context ends
// just after it.
func TestAPullThatFailsForItsOwnReasonIsNotReportedAsNotReady(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })
	m.ContainerCreateFunc = func(context.Context, string, dockerclient.ContainerConfig) (string, []string, error) {
		return "", nil, dockerclient.ErrNotFound
	}
	refused := errors.New("denied: the registry refuses this image")
	ctx, cancel := context.WithCancel(t.Context())
	s := spec(time.Second)
	s.Pull = func(context.Context, string) (string, error) {
		cancel()
		return "", refused
	}

	_, err := newContainer(m).Start(ctx, s)

	assert.ErrorIs(t, err, refused, "the registry's reason is kept")
	assert.NotErrorIs(t, err, container.ErrNotReady, "and the start is not reported as having run out of time")
}

// The advice an image's package gives is about the last failure the start
// saw, and reaches the error a caller reads.
func TestTheAdviceIsGivenTheLastFailureAndReachesTheError(t *testing.T) {
	const advice = "Try the image package's own option."
	stillStarting := errors.New("the server is still starting")
	var givenLastErr error
	s := spec(150 * time.Millisecond)
	s.Ready = func(context.Context, string, int, func(context.Context) error) error { return stillStarting }
	s.Advice = func(lastErr error, _ bool) string {
		givenLastErr = lastErr
		return advice
	}
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })

	_, err := newContainer(m).Start(t.Context(), s)

	require.ErrorIs(t, err, container.ErrNotReady, "the start runs out of time")
	assert.ErrorIs(t, givenLastErr, stillStarting, "the advice is asked about the last failure")
	assert.Contains(t, err.Error(), advice, "and the error a caller reads carries it")
}

// A container removed between start and its first inspect, by a reap or by
// hand, is reported as removed, not as a failed step.
func TestAContainerRemovedBeforeItsFirstInspectIsReportedAsRemoved(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) {
		return dockerclient.ContainerInspect{}, dockerclient.ErrNotFound
	})

	_, err := newContainer(m).Start(t.Context(), spec(time.Second))

	require.ErrorIs(t, err, container.ErrExited, "a container that is gone will never be ready")
	var removed *container.ExitedError
	require.ErrorAs(t, err, &removed, "with the details")
	assert.Equal(t, "removed", removed.Status, "it was removed")
}

// An AfterRemove hook counts how often it ran.
func countingAfterRemove(s *container.Spec) *atomic.Int32 {
	var ran atomic.Int32
	s.AfterRemove = func() { ran.Add(1) }
	return &ran
}

func TestAfterRemoveRunsOnlyOnceTheDaemonHasRemovedTheContainer(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })
	var removals atomic.Int32
	refused := errors.New("the daemon refused")
	m.ContainerRemoveFunc = func(context.Context, string, dockerclient.RemoveOptions) error {
		if removals.Add(1) == 1 {
			return refused
		}
		return nil
	}
	s := spec(time.Second)
	ran := countingAfterRemove(&s)
	c := newContainer(m)
	_, err := c.Start(t.Context(), s)
	require.NoError(t, err, "the container starts")

	require.ErrorIs(t, c.Stop(t.Context()), refused, "the first removal fails")
	assert.EqualValues(t, 0, ran.Load(), "a container that is still there keeps what the hook would delete")
	require.NoError(t, c.Stop(t.Context()), "the second Stop succeeds")
	assert.EqualValues(t, 1, ran.Load(), "and the hook runs")
	require.NoError(t, c.Stop(t.Context()), "a third Stop does nothing")
	assert.EqualValues(t, 1, ran.Load(), "so the hook does not run again")
}

func TestAfterRemoveRunsWhenAFailedStartRemovesTheContainer(t *testing.T) {
	m := daemon(func(int) (dockerclient.ContainerInspect, error) { return inspected(""), nil })
	m.ContainerStartFunc = func(context.Context, string) error { return errors.New("the daemon refused to start it") }
	s := spec(time.Second)
	ran := countingAfterRemove(&s)

	_, err := newContainer(m).Start(t.Context(), s)

	require.Error(t, err, "the start fails")
	assert.EqualValues(t, 1, ran.Load(), "the container the failure removed has its hook run")
}
