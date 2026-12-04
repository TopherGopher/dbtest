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

// A pull takes a random order by default, and the fixed one with
// WithPullInOrder.
func TestAPullTakesARandomOrderUnlessAskedForTheFixedOne(t *testing.T) {
	postgres.SetPullShuffle(t, func(n int, swap func(i, j int)) {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			swap(i, j) // every random order is the reverse of the fixed one
		}
	})
	succeed := func(context.Context, string) error { return nil }
	random := pullMock(t)
	random.ImagePullFunc = succeed
	inOrder := pullMock(t)
	inOrder.HostFunc = func() string { return t.Name() + "/in order" }
	inOrder.ImagePullFunc = succeed

	require.NoError(t, postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(random)), "the random pull works")
	require.NoError(t, postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(inOrder).WithPullInOrder()), "the fixed pull works")

	assert.Equal(t, "ghcr.io/tophergopher/dbtest/library/postgres:18", random.CallsTo("ImagePull")[0].Args[0], "by default, the round's order decides who is asked first")
	assert.Equal(t, "docker.io/library/postgres:18", inOrder.CallsTo("ImagePull")[0].Args[0], "with WithPullInOrder, Docker Hub is asked first")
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
		assert.NotErrorIs(t, err, postgres.ErrNotReady, "the caller's context is live, so the pull timeout is the advice")
	})
	t.Run("in PullImage", func(t *testing.T) {
		m := pullMock(t)
		m.ImagePullFunc = pullForever
		err := postgres.PullImage(context.Background(), opts.WithDocker(m))
		assertPullTimedOut(t, err)
	})
}

// When the caller's context ends during a pull, the start is not ready, as
// at every other step.
func TestTheCallersContextEndsAPullBeforeThePullTimeout(t *testing.T) {
	m := pullMock(t)
	ctx, cancel := context.WithCancel(context.Background())
	m.ImagePullFunc = func(pullCtx context.Context, _ string) error {
		cancel()
		<-pullCtx.Done()
		return pullCtx.Err()
	}

	_, err := postgres.StartWithOptions(ctx, postgres.DefaultOptions().WithDocker(m).WithPullTimeout(time.Hour))

	require.ErrorIs(t, err, context.Canceled, "the caller cancelling ends the pull at once")
	assert.NotErrorIs(t, err, context.DeadlineExceeded, "and it is not reported as the pull timeout running out")
	assert.ErrorIs(t, err, postgres.ErrNotReady, "a start whose context ended is not ready, whichever step it was in")
	var failed *postgres.StartError
	require.ErrorAs(t, err, &failed, "the pull's own failure is inside")
	assert.Equal(t, postgres.OpPullImage, failed.Op, "and says the pull is where it ended")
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

func pulledRefs(m *dockermock.Mock) []string {
	var refs []string
	for _, call := range m.CallsTo("ImagePull") {
		refs = append(refs, call.Args[0].(string))
	}
	return refs
}

func TestWithVersionAndNoRegistriesPullsAsWithImageDoes(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(context.Context, string) error { return nil }

	require.NoError(t, postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(m).WithVersion("17").WithPullInOrder()), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/postgres:17"}, pulledRefs(m), "Docker Hub is asked first, and serves the image")
}

func TestWithVersionPullsFromTheRegistriesGivenInOrderAndNothingElse(t *testing.T) {
	m := pullMock(t)
	notFound := &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return notFound
		}
		return nil
	}
	opts := postgres.DefaultOptions().WithDocker(m).WithVersion("17", "ghcr.io/tophergopher/dbtest", "public.ecr.aws/docker", "docker.io")

	require.NoError(t, postgres.PullImage(context.Background(), opts), "the second registry serves the image")

	assert.Equal(t, []string{"ghcr.io/tophergopher/dbtest/library/postgres:17", "public.ecr.aws/docker/library/postgres:17"}, pulledRefs(m),
		"the registries in order, a missing image at the first does not stop the pull, and no other registry is added")
}

func TestWithVersionNamesAnExtensionImageByItsDockerHubPath(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	opts := postgres.DefaultOptions().WithDocker(m).WithImage("pgvector/pgvector").WithVersion("pg17", "ghcr.io/tophergopher/dbtest")

	require.NoError(t, postgres.PullImage(context.Background(), opts), "the image pulls")

	assert.Equal(t, []string{"ghcr.io/tophergopher/dbtest/pgvector/pgvector:pg17"}, pulledRefs(m), "the path on Docker Hub follows the registry")
}

func TestWithVersionPullsADigestAsNameAtDigest(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	digest := "sha256:" + strings.Repeat("ab", 32)

	require.NoError(t, postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(m).WithVersion(digest, "docker.io")), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/postgres@" + digest}, pulledRefs(m), "a digest is joined with @")
}

func TestWithVersionUsesAnImageTheDaemonHasUnderAnyRegistrysName(t *testing.T) {
	m := pullMock(t)
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if ref == "public.ecr.aws/docker/library/postgres:17" {
			return dockerclient.ImageInspect{}, nil
		}
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}

	require.NoError(t, postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(m).WithVersion("17", "docker.io", "public.ecr.aws/docker")),
		"an image the daemon has needs no pull")

	assert.Empty(t, pulledRefs(m), "so no registry is asked")
}

func TestWithVersionIsNotCombinedWithTheImagesVariable(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	t.Setenv(postgres.EnvImages, "ghcr.io/tophergopher/dbtest/library/postgres:18")

	require.NoError(t, postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(m).WithVersion("17", "docker.io")), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/postgres:17"}, pulledRefs(m), "an option naming a version decides the registries")
}

func TestALaterWithVersionReplacesTheEarlierRegistries(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	opts := postgres.DefaultOptions().WithDocker(m).WithVersion("17", "ghcr.io/tophergopher/dbtest").WithVersion("16").WithPullInOrder()

	require.NoError(t, postgres.PullImage(context.Background(), opts), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/postgres:16"}, pulledRefs(m), "the library's registries are asked again, Docker Hub first")
}

func TestAPullFromListedRegistriesThatAllLackTheImageReturnsEachFailure(t *testing.T) {
	m := pullMock(t)
	m.ImagePullFunc = func(context.Context, string) error {
		return &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	}

	err := postgres.PullImage(context.Background(), postgres.DefaultOptions().WithDocker(m).WithVersion("17", "docker.io", "ghcr.io/tophergopher/dbtest"))

	var failed *pull.SourcesError
	assert.ErrorAs(t, err, &failed, "the error holds what each registry said")
}
