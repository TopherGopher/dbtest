package pull

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
)

func TestEachRegistryIsAskedOnceARoundUntilOneServesTheImage(t *testing.T) {
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": notOnMirror})

	ref, err := Shared(context.Background(), m, official(time.Minute))

	require.NoError(t, err, "the last registry serves the image")
	assert.Equal(t, secondImage, ref, "the image is on the daemon under the registry it came from")
	assert.Equal(t, []string{hubImage, mirrorImage, secondImage}, pulledRefs(m), "each registry once, in order")
}

func TestRoundsRepeatUntilTheImageArrives(t *testing.T) {
	m := bySource(t, nil)
	hub, mirror, second := failingFor(2, rateLimited), failingFor(2, registryDown), failingFor(9, rateLimited)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		switch {
		case strings.HasPrefix(ref, "docker.io/"):
			return hub()
		case strings.HasPrefix(ref, "public.ecr.aws/"):
			return mirror()
		}
		return second()
	}

	ref, err := Shared(context.Background(), m, official(9*time.Minute))

	require.NoError(t, err, "Docker Hub serves the image once its limit clears")
	assert.Equal(t, hubImage, ref, "from Docker Hub")
	assert.Equal(t, []string{hubImage, mirrorImage, secondImage, hubImage, mirrorImage, secondImage, hubImage}, pulledRefs(m),
		"every registry once a round, round after round, until one serves it")
}

func TestARegistryWithoutTheImageIsNotAskedAgain(t *testing.T) {
	m := bySource(t, nil)
	hub := failingFor(1, rateLimited)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		switch {
		case strings.HasPrefix(ref, "docker.io/"):
			return hub()
		case strings.HasPrefix(ref, "public.ecr.aws/"):
			return notOnMirror
		}
		return rateLimited
	}

	_, err := Shared(context.Background(), m, official(9*time.Minute))

	require.NoError(t, err, "Docker Hub serves the image in the second round")
	assert.Equal(t, []string{hubImage, mirrorImage, secondImage, hubImage}, pulledRefs(m),
		"ECR said it has no such image, so the second round leaves it out")
}

func TestThePullStopsWhenNoRoundCouldHelp(t *testing.T) {
	cases := map[string]struct {
		failures map[string]error
		want     error
		asked    []string
	}{
		"no registry has the image": {map[string]error{"docker.io/": dockerclient.ErrNotFound, "public.ecr.aws/": notOnMirror, "mirror.example/": dockerclient.ErrUnauthorized},
			dockerclient.ErrNotFound, []string{hubImage, mirrorImage, secondImage}},
		"the daemon is gone at Docker Hub": {map[string]error{"docker.io/": daemonGone},
			dockerclient.ErrConnectionFailed, []string{hubImage}},
		"the daemon is gone at ECR": {map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": daemonGone},
			dockerclient.ErrConnectionFailed, []string{hubImage, mirrorImage}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := bySource(t, tc.failures)

			_, err := Shared(context.Background(), m, official(9*time.Minute))

			assert.ErrorIs(t, err, tc.want, "the failure that stopped the pull")
			assert.Equal(t, tc.asked, pulledRefs(m), "no second round, and no registry after the daemon went")
		})
	}
}

func TestThePullStopsAtItsTimeout(t *testing.T) {
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": registryDown})
	waits := recordWaits(t)

	_, err := Shared(context.Background(), m, official(9*time.Minute))

	var timedOut *TimeoutError
	require.ErrorAs(t, err, &timedOut, "the pull timeout ended it")
	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "and it says why the registries refused")
	assert.ErrorIs(t, err, registryDown, "each of them")
	require.NotEmpty(t, *waits, "there were waits between rounds")
	beforeLast := (*waits)[:len(*waits)-1]
	assert.LessOrEqual(t, total(beforeLast), 9*time.Minute, "every round starts within the pull timeout")
	refs := pulledRefs(m)
	rounds := countRef(refs, hubImage)
	assert.Greater(t, rounds, 4, "round after round")
	assert.Equal(t, rounds, countRef(refs, secondImage), "every registry is asked in every round")
	for _, d := range *waits {
		assert.LessOrEqual(t, d, 2*time.Minute, "no wait between rounds is longer than two minutes")
	}
}

func TestEachRoundTakesARandomOrderUnlessAskedForTheFixedOne(t *testing.T) {
	reversing(t)
	random := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	request := official(time.Minute)
	request.InOrder = false
	_, _ = Shared(context.Background(), random, request)
	inOrder := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	inOrder.HostFunc = func() string { return t.Name() + "/in order" }
	_, _ = Shared(context.Background(), inOrder, official(time.Minute))

	assert.Equal(t, []string{secondImage, mirrorImage, hubImage}, pulledRefs(random)[:3], "a random order by default")
	assert.Equal(t, []string{hubImage, mirrorImage, secondImage}, pulledRefs(inOrder)[:3], "the fixed order when asked for")
}

func TestEveryRoundGetsANewRandomOrder(t *testing.T) {
	var rounds int
	SetShuffle(t, func(n int, swap func(i, j int)) {
		rounds++
		for i := 0; i < rounds%n; i++ { // rotate by the round number
			for j := 0; j < n-1; j++ {
				swap(j, j+1)
			}
		}
	})
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	request := official(time.Minute)
	request.InOrder = false

	_, _ = Shared(context.Background(), m, request)

	refs := pulledRefs(m)
	require.GreaterOrEqual(t, len(refs), 6, "at least two rounds")
	assert.True(t, eachOnce(refs[:3], []string{hubImage, mirrorImage, secondImage}), "the first round asks each registry once")
	assert.True(t, eachOnce(refs[3:6], []string{hubImage, mirrorImage, secondImage}), "so does the second")
	assert.NotEqual(t, refs[:3], refs[3:6], "in another order")
}

func TestAReferenceNamingAKnownRegistryIsPulledFromEveryRegistry(t *testing.T) {
	m := bySource(t, map[string]error{"public.ecr.aws/": rateLimited, "docker.io/": rateLimited, "ghcr.io/": rateLimited})
	request := Request{Image: mirrorImage, Mirrors: []Mirror{OfficialImages, Copies}, InOrder: true, Timeout: time.Minute}

	_, err := Shared(context.Background(), m, request)

	require.Error(t, err, "every registry refused")
	assert.Equal(t, []string{mirrorImage, hubImage, copyImage}, pulledRefs(m)[:3],
		"the same image on Docker Hub and ghcr.io is tried too, after the registry the reference names")
}

func TestAnImageOnAnUnknownRegistryIsPulledFromThereAlone(t *testing.T) {
	const own = "registry.corp.example/mongo:8.0"
	m := bySource(t, map[string]error{own: registryDown})

	_, err := Shared(context.Background(), m, Request{Image: own, Mirrors: officialSources, Timeout: time.Minute})

	require.ErrorIs(t, err, registryDown, "its own registry is down")
	refs := pulledRefs(m)
	assert.Equal(t, len(refs), countRef(refs, own), "no other registry is asked")
	assert.Greater(t, len(refs), 1, "it is asked again each round")
}

func TestTheSameImageNamedOnTwoRegistriesSharesOnePull(t *testing.T) {
	m := bySource(t, nil)
	release, started := make(chan struct{}), make(chan struct{})
	var once sync.Once
	let := func() { once.Do(func() { close(release) }) }
	t.Cleanup(let)
	var calls atomic.Int32
	m.ImagePullFunc = func(context.Context, string) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil
	}
	done := make(chan error)
	go func() {
		_, err := Shared(context.Background(), m, official(time.Minute))
		done <- err
	}()
	within(t, started)
	go func() {
		request := official(time.Minute)
		request.Image = mirrorImage
		_, err := Shared(context.Background(), m, request)
		done <- err
	}()
	require.Eventually(t, func() bool { return Waiters(m.Host(), hubImage) == 2 }, time.Second, time.Millisecond,
		"the caller naming ECR joins the pull of Docker Hub's name for the same image")
	let()

	assert.NoError(t, within(t, done), "the pull serves one caller")
	assert.NoError(t, within(t, done), "and the other")
	assert.Equal(t, int32(1), calls.Load(), "with one request between them")
}

func TestACopyOnTheDaemonUnderAnyNameIsUsedWithoutAskingARegistry(t *testing.T) {
	m := bySource(t, nil)
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if ref == secondImage {
			return dockerclient.ImageInspect{}, nil
		}
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}

	ref, err := Shared(context.Background(), m, official(time.Minute))

	require.NoError(t, err, "the image is already on the daemon")
	assert.Equal(t, secondImage, ref, "under the second mirror's name")
	assert.Empty(t, pulledRefs(m), "so no registry is asked")
}

func TestAListedPullKeepsItsOrderInEveryRound(t *testing.T) {
	reversing(t)
	m := bySource(t, nil)
	listed := failingFor(1, rateLimited)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "ghcr.io/") {
			return listed()
		}
		return rateLimited
	}
	refs := []string{copyImage, hubImage}

	ref, err := Shared(context.Background(), m, Request{List: refs, Timeout: time.Minute})

	require.NoError(t, err, "the first entry serves the image in the second round")
	assert.Equal(t, copyImage, ref, "under its own name")
	assert.Equal(t, []string{copyImage, hubImage, copyImage}, pulledRefs(m), "the listed order, every round, with nothing added")
}

func TestAListedPullDoesNotJoinAnUnlistedPullOfItsFirstEntry(t *testing.T) {
	m := bySource(t, nil)
	release, started := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var calls atomic.Int32
	m.ImagePullFunc = func(ctx context.Context, ref string) error {
		if ref != secondImage {
			return nil
		}
		if calls.Add(1) == 1 {
			close(started)
			<-release // the unlisted pull of the first entry hangs
			return nil
		}
		return notOnMirror
	}
	go func() { _, _ = Shared(context.Background(), m, Request{Image: secondImage, Timeout: time.Minute}) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		require.Fail(t, "the unlisted pull never asked for the image")
	}

	ref, err := Shared(context.Background(), m, Request{List: []string{secondImage, hubImage}, Timeout: time.Second})

	require.NoError(t, err, "the listed pull has its own registries, so the second entry serves it")
	assert.Equal(t, hubImage, ref, "rather than waiting on a pull that only knows the first entry")
}

func TestWhenEveryRegistryFailsEachFailureIsReported(t *testing.T) {
	m := bySource(t, map[string]error{"docker.io/": dockerclient.ErrUnauthorized, "public.ecr.aws/": notOnMirror, "mirror.example/": dockerclient.ErrNotFound})

	_, err := Shared(context.Background(), m, official(time.Minute))

	var failed *SourcesError
	require.ErrorAs(t, err, &failed, "one error for every registry")
	require.Len(t, failed.Failures, 3, "a failure for each registry")
	assert.Equal(t, []string{hubImage, mirrorImage, secondImage},
		[]string{failed.Failures[0].Ref, failed.Failures[1].Ref, failed.Failures[2].Ref}, "in the order they were tried")
	assert.ErrorIs(t, err, dockerclient.ErrUnauthorized, "Docker Hub's refusal")
	assert.ErrorIs(t, err, notOnMirror, "ECR's missing image")
	assert.NotErrorIs(t, err, dockerclient.ErrRateLimited, "no rate limit was among the failures")
}

func TestACallerThatLeavesIsToldWhyThePullHasNotSucceeded(t *testing.T) {
	m := bySource(t, map[string]error{"docker.io/": rateLimited})
	release, reached := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	m.ImagePullFunc = func(ctx context.Context, ref string) error {
		if strings.HasPrefix(ref, "docker.io/") {
			return rateLimited
		}
		close(reached)
		<-release // ECR never answers while the caller waits
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-reached
		cancel()
	}()

	_, err := Shared(ctx, m, official(time.Minute))

	assert.ErrorIs(t, err, context.Canceled, "the caller gave up")
	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "and it learns Docker Hub refused")
}

func TestACallerIsFreedWhenTheDockerClientIgnoresTheTimeout(t *testing.T) {
	m := bySource(t, nil)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	m.ImagePullFunc = func(context.Context, string) error {
		<-release // a client that never returns, whatever its context says
		return nil
	}
	saved := pullGrace
	pullGrace = 10 * time.Millisecond
	t.Cleanup(func() { pullGrace = saved })

	_, err := Shared(context.Background(), m, official(50*time.Millisecond))

	var timedOut *TimeoutError
	assert.ErrorAs(t, err, &timedOut, "the caller returns at the pull timeout, not when the client does")
}

func TestAListedPullUsesAnyEntryTheDaemonHasWithoutAskingARegistry(t *testing.T) {
	m := bySource(t, nil)
	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		if ref == hubImage {
			return dockerclient.ImageInspect{}, nil // an earlier run pulled the second entry
		}
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}

	ref, err := Shared(context.Background(), m, Request{List: []string{copyImage, hubImage}, Timeout: time.Minute})

	require.NoError(t, err, "the image is on the daemon")
	assert.Equal(t, hubImage, ref, "under the second entry's name")
	assert.Empty(t, pulledRefs(m), "so no registry is asked, not even the first entry's")
}

func TestAPullWhoseTimeEndsPartWayThroughARoundAsksNoLaterRegistry(t *testing.T) {
	m := bySource(t, nil)
	m.ImagePullFunc = func(ctx context.Context, ref string) error {
		if strings.HasPrefix(ref, "docker.io/") {
			return rateLimited
		}
		<-ctx.Done() // ECR never answers
		return ctx.Err()
	}

	_, err := Shared(context.Background(), m, official(50*time.Millisecond))

	var timedOut *TimeoutError
	require.ErrorAs(t, err, &timedOut, "the pull timeout ended it")
	assert.Equal(t, []string{hubImage, mirrorImage}, pulledRefs(m), "the second mirror is not asked once the time is up")
}
