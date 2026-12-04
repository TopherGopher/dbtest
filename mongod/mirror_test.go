package mongod_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
	"github.com/tophergopher/dbtest/internal/pull"
	"github.com/tophergopher/dbtest/mongod"
)

// rateLimitedOnDockerHub makes m's pulls from Docker Hub fail on its rate
// limit, and its pulls from anywhere else end with mirrorErr.
func rateLimitedOnDockerHub(m *dockermock.Mock, mirrorErr error) {
	refusedOnDockerHub(m, rateLimitedInTheStream, mirrorErr)
}

// refusedOnDockerHub makes m's pulls from Docker Hub fail with refusal, and
// its pulls from anywhere else end with mirrorErr.
func refusedOnDockerHub(m *dockermock.Mock, refusal, mirrorErr error) {
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "docker.io/") {
			return refusal
		}
		return mirrorErr
	}
}

// pulled returns the references m was asked to pull, in order.
func pulled(m *dockermock.Mock) []string {
	var refs []string
	for _, call := range m.CallsTo("ImagePull") {
		refs = append(refs, call.Args[0].(string))
	}
	return refs
}

func TestAPullInOrderGoesFromARefusingDockerHubToItsMirror(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	cases := map[string]struct {
		image, hub, mirror string
		refusal            error
	}{
		"the official image": {"8.0",
			"docker.io/library/mongo:8.0", "public.ecr.aws/docker/library/mongo:8.0", rateLimitedInTheStream},
		"the official image, refused while resolving its tag": {"8.0",
			"docker.io/library/mongo:8.0", "public.ecr.aws/docker/library/mongo:8.0", rateLimitedWhenResolving},
		"the official image by digest": {"mongo@" + digest,
			"docker.io/library/mongo@" + digest, "public.ecr.aws/docker/library/mongo@" + digest, rateLimitedInTheStream},
		"MongoDB's community image": {"mongodb/mongodb-community-server:8.0-ubi9",
			"docker.io/mongodb/mongodb-community-server:8.0-ubi9", "quay.io/mongodb/mongodb-community-server:8.0-ubi9", rateLimitedInTheStream},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mongod.SetPullWait(t, noWait)
			m := pullMock(t)
			missingImage(m)
			refusedOnDockerHub(m, tc.refusal, nil)

			err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithImage(tc.image).WithPullInOrder())

			require.NoError(t, err, "the mirror serves the image Docker Hub refused")
			assert.Equal(t, []string{tc.hub, tc.mirror}, pulled(m),
				"Docker Hub once, then the mirror")
		})
	}
}

func TestEveryRegistryIsAskedAgainNextRound(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	failingThen(m, registryDown, 3)

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithPullInOrder())

	require.NoError(t, err, "registries that are briefly down are waited out")
	assert.Equal(t, []string{"docker.io/library/mongo:8.0", "public.ecr.aws/docker/library/mongo:8.0",
		"ghcr.io/tophergopher/dbtest/library/mongo:8.0", "docker.io/library/mongo:8.0"}, pulled(m),
		"Docker Hub, its mirror and the copy on ghcr.io, then Docker Hub again in the next round")
}

func TestPullsTakeARandomOrderUnlessAskedForTheFixedOne(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	mongod.SetPullShuffle(t, func(n int, swap func(i, j int)) {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			swap(i, j) // every random order is the reverse of the fixed one
		}
	})
	random := pullMock(t)
	missingImage(random)
	random.ImagePullFunc = func(context.Context, string) error { return nil }
	inOrder := pullMock(t)
	inOrder.HostFunc = func() string { return t.Name() + "/in order" }
	missingImage(inOrder)
	inOrder.ImagePullFunc = func(context.Context, string) error { return nil }

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(random)), "the random pull works")
	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(inOrder).WithPullInOrder()), "the fixed pull works")

	assert.Equal(t, []string{"ghcr.io/tophergopher/dbtest/library/mongo:8.0"}, pulled(random), "by default, the round's random order decides who is asked first")
	assert.Equal(t, []string{"docker.io/library/mongo:8.0"}, pulled(inOrder), "with WithPullInOrder, Docker Hub is asked first")
}

func TestEveryPullAttemptIsLogged(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	rateLimitedOnDockerHub(m, nil)
	logger := &levelLogger{}

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithLogger(logger).WithPullInOrder())

	require.NoError(t, err, "the mirror serves the image")
	assert.NotEmpty(t, logger.about("info", "registry", "docker.io/library/mongo:8.0"), "the log records Docker Hub's refusal")
	assert.NotEmpty(t, logger.about("info", "registry", "public.ecr.aws/docker/library/mongo:8.0"), "and the mirror's pull")
}

func TestAnImageWithNoMirrorIsNotMirrored(t *testing.T) {
	for _, image := range []string{noMirrorImage, "registry.example.com/team/mongo:8.0"} {
		t.Run(image, func(t *testing.T) {
			mongod.SetPullWait(t, noWait)
			m := pullMock(t)
			missingImage(m)
			m.ImagePullFunc = func(context.Context, string) error { return rateLimitedInTheStream }
			opts := mongod.DefaultOptions().WithDocker(m).WithImage(image)

			err := mongod.PullImage(context.Background(), opts)

			require.ErrorIs(t, err, dockerclient.ErrRateLimited, "the rate limit is reported as before")
			refs := pulled(m)
			require.Greater(t, len(refs), 1, "with no mirror to go to, the limit is waited out")
			for _, ref := range refs {
				assert.Equal(t, refs[0], ref, "only Docker Hub's images have a known mirror")
			}
		})
	}
}

// countOf returns how many of refs are ref.
func countOf(refs []string, ref string) int {
	n := 0
	for _, r := range refs {
		if r == ref {
			n++
		}
	}
	return n
}

func TestWhenEveryMirrorFailsTooEachFailureIsReported(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	mirrorErr := &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	rateLimitedOnDockerHub(m, mirrorErr)
	opts := mongod.DefaultOptions().WithDocker(m).WithPullInOrder()

	err := mongod.PullImage(context.Background(), opts)

	require.ErrorIs(t, err, dockerclient.ErrRateLimited, "the rate limit is the cause a caller tests for")
	var status *dockerclient.StatusError
	require.ErrorAs(t, err, &status, "and a mirror's own failure is there to read")
	assert.Equal(t, 404, status.StatusCode, "a mirror's failure, not Docker Hub's")
	refs := pulled(m)
	require.GreaterOrEqual(t, len(refs), 3, "the first round asks every registry")
	assert.Equal(t, []string{"docker.io/library/mongo:8.0", "public.ecr.aws/docker/library/mongo:8.0", "ghcr.io/tophergopher/dbtest/library/mongo:8.0"},
		refs[:3], "Docker Hub, then its mirror, then the copy on ghcr.io")
	assert.Equal(t, 1, countOf(refs, "public.ecr.aws/docker/library/mongo:8.0"), "a mirror without the image is not asked again")
}

func TestAContainerIsCreatedFromTheMirrorsImage(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m, _ := readyMock(t)
	m.HostFunc = t.Name
	missingImage(m)
	create := m.ContainerCreateFunc
	m.ContainerCreateFunc = func(ctx context.Context, name string, cfg dockerclient.ContainerConfig) (string, []string, error) {
		if strings.HasPrefix(cfg.Image, "docker.io/") {
			return "", nil, dockerclient.ErrNotFound // only the mirror's copy is on the daemon
		}
		return create(ctx, name, cfg)
	}
	rateLimitedOnDockerHub(m, nil)

	c := mustStart(t, m, mongod.DefaultOptions().WithPullInOrder())

	creates := m.CallsTo("ContainerCreate")
	require.NotEmpty(t, creates, "a container is created")
	request, ok := creates[len(creates)-1].Args[1].(dockerclient.ContainerConfig)
	require.True(t, ok, "the create call records its request")
	assert.Equal(t, "public.ecr.aws/docker/library/mongo:8.0", request.Image,
		"created from the mirror's image")
	assert.Equal(t, "public.ecr.aws/docker/library/mongo:8.0", c.Image(), "and the container reports the image it runs")
}

func TestAMirrorsCopyOnTheDaemonIsNotPulledAgain(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if strings.HasPrefix(ref, "docker.io/") {
			return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
		}
		return dockerclient.ImageInspect{}, nil // an earlier run pulled the mirror's copy
	}
	rateLimitedOnDockerHub(m, nil)

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m))

	require.NoError(t, err, "the image is on the daemon, under its mirror's name")
	assert.Empty(t, pulled(m), "so no registry is asked")
}

func TestAStartUsesTheMirrorsCopyOnTheDaemon(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m, _ := readyMock(t)
	m.HostFunc = t.Name
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if strings.HasPrefix(ref, "docker.io/") {
			return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
		}
		return dockerclient.ImageInspect{}, nil // an earlier run pulled the mirror's copy
	}
	create := m.ContainerCreateFunc
	m.ContainerCreateFunc = func(ctx context.Context, name string, cfg dockerclient.ContainerConfig) (string, []string, error) {
		if strings.HasPrefix(cfg.Image, "docker.io/") {
			return "", nil, dockerclient.ErrNotFound
		}
		return create(ctx, name, cfg)
	}
	rateLimitedOnDockerHub(m, errors.New("the mirror must not be pulled: its copy is on the daemon"))

	c := mustStart(t, m, mongod.DefaultOptions())

	assert.Equal(t, "public.ecr.aws/docker/library/mongo:8.0", c.Image(), "the copy an earlier run left is run, under the mirror's name")
	assert.Empty(t, pulled(m), "and no registry is asked")
}

func TestCallersThatNeedARateLimitedImageShareOneMirrorPull(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m, _ := readyMock(t)
	held := holdPulls(t, m)
	hold := m.ImagePullFunc
	m.ImagePullFunc = func(ctx context.Context, ref string) error {
		if strings.HasPrefix(ref, "docker.io/") {
			return rateLimitedInTheStream
		}
		return hold(ctx, ref)
	}
	opts := mongod.DefaultOptions().WithDocker(m).WithPullInOrder()
	const callers = 4
	started := make(chan *mongod.Container, callers)
	failed := make(chan error, callers)
	for range callers {
		go func() {
			c, err := mongod.StartWithOptions(context.Background(), opts)
			if err != nil {
				failed <- err
				return
			}
			t.Cleanup(func() { _ = c.Stop(context.Background()) })
			started <- c
		}()
	}

	waitForWaiters(t, m, defaultImage, callers)
	held.letGo()

	for range callers {
		select {
		case c := <-started:
			assert.Equal(t, "public.ecr.aws/docker/library/mongo:8.0", c.Image(), "every container runs the mirror's copy")
		case err := <-failed:
			assert.NoError(t, err, "every caller gets a container")
		case <-time.After(10 * time.Second):
			require.Fail(t, "a caller never returned")
		}
	}
	assert.Equal(t, []string{defaultImage, "public.ecr.aws/docker/library/mongo:8.0"}, pulled(m),
		"parallel tests ask Docker Hub once and the mirror once, not once each")
}

func TestATimeoutDuringTheMirrorPullStillNamesTheRateLimit(t *testing.T) {
	mongod.SetPullWait(t, waitForever)
	m := pullMock(t)
	missingImage(m)
	rateLimitedOnDockerHub(m, registryDown)

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithPullTimeout(50*time.Millisecond))

	require.ErrorIs(t, err, context.DeadlineExceeded, "the pull ran out of time")
	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "the caller learns Docker Hub refused it")
	assert.ErrorIs(t, err, registryDown, "and why its mirror was slow")
}

// A step after the pull reports the image the container runs, which is the
// mirror's copy after a rate-limited pull.
func TestAStepAfterAMirrorPullNamesTheMirrorsImage(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m, _ := readyMock(t)
	m.HostFunc = t.Name
	missingImage(m)
	create := m.ContainerCreateFunc
	m.ContainerCreateFunc = func(ctx context.Context, name string, cfg dockerclient.ContainerConfig) (string, []string, error) {
		if strings.HasPrefix(cfg.Image, "docker.io/") {
			return "", nil, dockerclient.ErrNotFound // only the mirror's copy is on the daemon
		}
		return create(ctx, name, cfg)
	}
	rateLimitedOnDockerHub(m, nil)
	shell(m, dockerclient.ExecResult{ExitCode: 1, Stderr: "MongoServerError: not authorized"}, nil)

	_, err := start(t, m, mongod.DefaultOptions().WithReplicaSet("rs0").WithPullInOrder())

	var failed *mongod.StartError
	require.ErrorAs(t, err, &failed, "the initiation fails")
	assert.Equal(t, "public.ecr.aws/docker/library/mongo:8.0", failed.Image, "and names the image the container runs")
}

// The key file is owned by the user the image runs mongod as, which is read
// from the image the container runs: the mirror's copy after a mirror pull,
// since the daemon does not have the image under Docker Hub's name.
func TestTheKeyFileIsMadeFromTheMirrorsImage(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m, _ := authMock(t)
	m.HostFunc = t.Name
	create := m.ContainerCreateFunc
	m.ContainerCreateFunc = func(ctx context.Context, name string, cfg dockerclient.ContainerConfig) (string, []string, error) {
		if strings.HasPrefix(cfg.Image, "docker.io/") {
			return "", nil, dockerclient.ErrNotFound
		}
		return create(ctx, name, cfg)
	}
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if strings.HasPrefix(ref, "docker.io/") {
			return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
		}
		return dockerclient.ImageInspect{Config: dockerclient.ImageConfig{User: "mongodb"}}, nil
	}
	rateLimitedOnDockerHub(m, nil)

	_, err := start(t, m, mongod.DefaultOptions().WithReplicaSet("rs0").WithAuth("admin", "secret"))

	assert.NoError(t, err, "the key file is made for the image the container was created from")
}

func TestTheLogNamesTheMirrorAnImageCameFrom(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	rateLimitedOnDockerHub(m, nil)
	logger := &levelLogger{}

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithLogger(logger).WithPullInOrder())

	require.NoError(t, err, "ECR serves the image")
	assert.NotEmpty(t, logger.about("info", "pulled", "public.ecr.aws/docker/library/mongo:8.0"), "the log says which name the image is used under")
}

func TestWhenDockerHubAndItsMirrorRefuseTheCopyOnGHCRIsRun(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m, _ := readyMock(t)
	m.HostFunc = t.Name
	missingImage(m)
	create := m.ContainerCreateFunc
	m.ContainerCreateFunc = func(ctx context.Context, name string, cfg dockerclient.ContainerConfig) (string, []string, error) {
		if !strings.HasPrefix(cfg.Image, "ghcr.io/") {
			return "", nil, dockerclient.ErrNotFound // only the copy is on the daemon
		}
		return create(ctx, name, cfg)
	}
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return nil
		}
		return rateLimitedInTheStream // Docker Hub and ECR Public
	}

	c := mustStart(t, m, mongod.DefaultOptions().WithPullInOrder())

	const copied = "ghcr.io/tophergopher/dbtest/library/mongo:8.0"
	assert.Equal(t, copied, c.Image(), "the container runs the copy")
	assert.Equal(t, []string{defaultImage, "public.ecr.aws/docker/library/mongo:8.0", copied}, pulled(m),
		"after Docker Hub, then its mirror")
}

func TestEveryCopiedImageIsLookedForOnGHCR(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return nil
		}
		return rateLimitedInTheStream // Docker Hub and ECR Public
	}

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithImage("4.4").WithPullInOrder())

	require.NoError(t, err, "the copy on ghcr.io serves the image")
	assert.Equal(t, []string{"docker.io/library/mongo:4.4", "public.ecr.aws/docker/library/mongo:4.4", "ghcr.io/tophergopher/dbtest/library/mongo:4.4"},
		pulled(m), "ghcr.io is asked for mongo:4.4 too, after Docker Hub and its mirror")
}

func TestAnImageNamedOnItsMirrorIsPulledFromDockerHubAndGHCRToo(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "public.ecr.aws/") {
			return rateLimitedInTheStream
		}
		return nil
	}
	opts := mongod.DefaultOptions().WithDocker(m).WithMongoImage(mongod.ImagePublicECR.WithVersion("4.4")).WithPullInOrder()

	err := mongod.PullImage(context.Background(), opts)

	require.NoError(t, err, "Docker Hub serves the image ECR Public refused")
	assert.Equal(t, []string{"public.ecr.aws/docker/library/mongo:4.4", "docker.io/library/mongo:4.4"}, pulled(m),
		"the registry the image names first, then Docker Hub, which has the same image")
}

func TestTheImagesVariableIsTheWholePullOrder(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	notFound := &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return notFound
		}
		return nil
	}
	t.Setenv(mongod.EnvImages, "ghcr.io/tophergopher/dbtest/library/mongo:8.0, docker.io/library/mongo:8.0,,public.ecr.aws/docker/library/mongo:8.0")

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m)), "the second entry serves the image")

	assert.Equal(t, []string{"ghcr.io/tophergopher/dbtest/library/mongo:8.0", defaultImage}, pulled(m),
		"the entries in order, a missing image at the first does not stop the pull, and no mirror is added")
}

func TestTheImagesVariableAppliesOnlyWhenNoOptionNamesAnImage(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	t.Setenv(mongod.EnvImages, "ghcr.io/tophergopher/dbtest/library/mongo:8.0")

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithImage("7.0").WithPullInOrder()), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/mongo:7.0"}, pulled(m), "an option naming a version decides the image")
}

func TestWithVersionAndNoRegistriesPullsAsWithImageDoes(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithVersion("7.0").WithPullInOrder()), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/mongo:7.0"}, pulled(m), "Docker Hub is asked first, and serves the image")
}

func TestWithVersionPullsFromTheRegistriesGivenInOrderAndNothingElse(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	notFound := &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return notFound
		}
		return nil
	}
	opts := mongod.DefaultOptions().WithDocker(m).WithVersion("7.0", "ghcr.io/tophergopher/dbtest", "public.ecr.aws/docker", "docker.io")

	require.NoError(t, mongod.PullImage(context.Background(), opts), "the second registry serves the image")

	assert.Equal(t, []string{"ghcr.io/tophergopher/dbtest/library/mongo:7.0", "public.ecr.aws/docker/library/mongo:7.0"}, pulled(m),
		"the registries in order, a missing image at the first does not stop the pull, and no other registry is added")
}

func TestWithVersionNamesTheRegistriesOfAnImageFamilyByItsDockerHubPath(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	opts := mongod.DefaultOptions().WithDocker(m).WithMongoImage(mongod.ImageCommunity).WithVersion("8.0-ubi9", "quay.io")

	require.NoError(t, mongod.PullImage(context.Background(), opts), "the image pulls")

	assert.Equal(t, []string{"quay.io/mongodb/mongodb-community-server:8.0-ubi9"}, pulled(m), "the path on Docker Hub follows the registry")
}

func TestWithVersionPullsADigestAsNameAtDigest(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithVersion(digestForTests, "docker.io")), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/mongo@" + digestForTests}, pulled(m), "a digest is joined with @")
}

func TestWithVersionUsesAnImageTheDaemonHasUnderAnyRegistrysName(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if ref == "public.ecr.aws/docker/library/mongo:7.0" {
			return dockerclient.ImageInspect{}, nil
		}
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithVersion("7.0", "docker.io", "public.ecr.aws/docker")),
		"an image the daemon has needs no pull")

	assert.Empty(t, pulled(m), "so no registry is asked")
}

func TestWithVersionIsNotCombinedWithTheImagesVariable(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	t.Setenv(mongod.EnvImages, "ghcr.io/tophergopher/dbtest/library/mongo:8.0")

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithVersion("7.0", "docker.io")), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/mongo:7.0"}, pulled(m), "an option naming a version decides the registries")
}

func TestALaterWithVersionReplacesTheEarlierRegistries(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	opts := mongod.DefaultOptions().WithDocker(m).WithVersion("8.0", "ghcr.io/tophergopher/dbtest").WithVersion("7.0").WithPullInOrder()

	require.NoError(t, mongod.PullImage(context.Background(), opts), "the image pulls")

	assert.Equal(t, []string{"docker.io/library/mongo:7.0"}, pulled(m), "the library's registries are asked again, Docker Hub first")
}

func TestAPullFromListedRegistriesThatAllLackTheImageReturnsEachFailure(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error {
		return &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create", Message: "manifest unknown"}
	}

	err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithVersion("7.0", "docker.io", "ghcr.io/tophergopher/dbtest"))

	var failed *pull.SourcesError
	assert.ErrorAs(t, err, &failed, "the error holds what each registry said")
}

func TestWithVersionAndRegistriesTakeTheImageFromTheEnvironment(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	m := pullMock(t)
	missingImage(m)
	m.ImagePullFunc = func(context.Context, string) error { return nil }
	t.Setenv(mongod.EnvImage, "mongodb/mongodb-community-server")

	require.NoError(t, mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithVersion("8.0-ubi9", "quay.io")), "the image pulls")

	assert.Equal(t, []string{"quay.io/mongodb/mongodb-community-server:8.0-ubi9"}, pulled(m), "the image is the environment's, at the version and registry given")
}
