package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
	"github.com/tophergopher/dbtest/internal/pull"
	"github.com/tophergopher/dbtest/postgres"
)

// rateLimited is how the daemon reports Docker Hub's pull rate limit.
var rateLimited = &dockerclient.PullError{Ref: "docker.io/library/postgres:18",
	Message: "error from registry: You have reached your unauthenticated pull rate limit. https://www.docker.com/increase-rate-limit"}

// pullMock is readyMock for a daemon that lacks every image, on an address
// of its own, so that no other test shares its pulls.
func pullMock(t testing.TB) *dockermock.Mock {
	t.Helper()
	t.Setenv(postgres.EnvImages, "") // CI sets it for the integration tests
	m, _ := readyMock(t)
	m.HostFunc = t.Name
	m.ImageInspectFunc = func(context.Context, string) (dockerclient.ImageInspect, error) {
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}
	creates := 0
	m.ContainerCreateFunc = func(context.Context, string, dockerclient.ContainerConfig) (string, []string, error) {
		creates++
		if creates == 1 {
			return "", nil, dockerclient.ErrNotFound
		}
		return containerID, nil, nil
	}
	return m
}

// When Docker Hub's rate limit refuses the official image, the container
// runs Amazon ECR Public's copy, and says so.
func TestARateLimitedImageComesFromTheMirror(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "docker.io/") {
			return rateLimited
		}
		return nil
	}

	c, err := start(t, m, postgres.DefaultOptions().WithPullInOrder())

	require.NoError(t, err, "the mirror serves the image Docker Hub refused")
	const mirror = "public.ecr.aws/docker/library/postgres:18"
	_, request := lastCreate(t, m)
	assert.Equal(t, mirror, request.Image, "the container is created from the mirror's copy")
	assert.Equal(t, mirror, c.Image(), "and reports it")
}

// Each attempt is logged, and WithPullInOrder asks Docker Hub, its mirror
// and ghcr.io in that order.
func TestEveryPullAttemptIsLoggedInTheOrderAskedFor(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return nil
		}
		return rateLimited
	}
	logger := &levelLogger{}

	err := postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(m).WithLogger(logger).WithPullInOrder())

	require.NoError(t, err, "the copy on ghcr.io serves the image")
	for _, ref := range []string{"docker.io/library/postgres:18", "public.ecr.aws/docker/library/postgres:18", "ghcr.io/tophergopher/dbtest/library/postgres:18"} {
		assert.NotEmpty(t, logger.about("info", "registry", ref), "the log records the attempt at %s", ref)
	}
	var asked []string
	for _, call := range m.CallsTo("ImagePull") {
		asked = append(asked, call.Args[0].(string))
	}
	assert.Equal(t, []string{"docker.io/library/postgres:18", "public.ecr.aws/docker/library/postgres:18", "ghcr.io/tophergopher/dbtest/library/postgres:18"},
		asked, "in the fixed order")
}

// When Docker Hub and ECR Public both refuse, the container runs the copy
// on ghcr.io.
func TestWhenDockerHubAndItsMirrorRefuseTheCopyOnGHCRIsRun(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return nil
		}
		return rateLimited
	}

	c, err := start(t, m, postgres.DefaultOptions())

	require.NoError(t, err, "the copy on ghcr.io serves the image")
	const copied = "ghcr.io/tophergopher/dbtest/library/postgres:18"
	assert.Equal(t, copied, c.Image(), "the container runs the copy")
}

// A failed pull says it was the pull that failed, whether in a start or in
// PullImage, and a pull that ran out of time matches the deadline.
func TestAPullThatRunsOutOfTimeSaysSo(t *testing.T) {
	pullForever := func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	opts := postgres.DefaultOptions().WithPullTimeout(50 * time.Millisecond)

	t.Run("in a start", func(t *testing.T) {
		m := pullMock(t)
		m.ImagePullFunc = pullForever
		_, err := start(t, m, opts)
		assertPullTimedOut(t, err)
	})
	t.Run("in PullImage", func(t *testing.T) {
		m := pullMock(t)
		m.ImagePullFunc = pullForever
		err := postgres.PullImage(context.Background(), opts.WithDocker(m))
		assertPullTimedOut(t, err)
	})
}

// assertPullTimedOut checks the error of a pull cut short by its timeout.
func assertPullTimedOut(t testing.TB, err error) {
	t.Helper()
	var failed *postgres.StartError
	require.ErrorAs(t, err, &failed, "the error names the step that failed")
	assert.Equal(t, postgres.OpPullImage, failed.Op, "which was the pull")
	assert.ErrorIs(t, err, context.DeadlineExceeded, "because its time ran out")
}

// A caller who gave up is not told that a pull is under way.
func TestPullImageAfterTheCallerGaveUpPullsNothing(t *testing.T) {
	m := pullMock(t)
	logger := &levelLogger{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := postgres.PullImage(ctx, postgres.DefaultOptions().WithDocker(m).WithLogger(logger))

	assert.ErrorIs(t, err, context.Canceled, "the caller's context ended")
	assert.Empty(t, m.CallsTo("ImagePull"), "so nothing is pulled")
	assert.Empty(t, logger.at("info"), "and no pull is announced")
}

// lastCreate returns the name and request of the last container created.
func lastCreate(t testing.TB, m *dockermock.Mock) (string, dockerclient.ContainerConfig) {
	t.Helper()
	calls := m.CallsTo("ContainerCreate")
	require.NotEmpty(t, calls, "a container is created")
	name, _ := calls[len(calls)-1].Args[0].(string)
	cfg, _ := calls[len(calls)-1].Args[1].(dockerclient.ContainerConfig)
	return name, cfg
}

func TestTheDefaultImageHasACopyOnGHCR(t *testing.T) {
	_, ok := pull.Copies.Name(postgres.DefaultImage)
	assert.True(t, ok, "a pull of the default image falls back to its copy, so the copy job must make it")
}

func TestTheImagesVariableIsTheWholePullOrder(t *testing.T) {
	m := pullMock(t)
	notFound := &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return notFound
		}
		return nil
	}
	t.Setenv(postgres.EnvImages, "ghcr.io/tophergopher/dbtest/library/postgres:18, docker.io/library/postgres:18")

	c, err := start(t, m, postgres.DefaultOptions())

	require.NoError(t, err, "the second entry serves the image")
	assert.Equal(t, "docker.io/library/postgres:18", c.Image(), "and the container runs it")
	var refs []string
	for _, call := range m.CallsTo("ImagePull") {
		refs = append(refs, call.Args[0].(string))
	}
	assert.Equal(t, []string{"ghcr.io/tophergopher/dbtest/library/postgres:18", "docker.io/library/postgres:18"}, refs,
		"the entries in order, and no mirror is added")
}
