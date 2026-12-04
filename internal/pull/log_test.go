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
)

func TestEveryAttemptIsLoggedWithItsRegistryAndRound(t *testing.T) {
	m := bySource(t, nil)
	hub := failingFor(1, rateLimited)
	m.ImagePullFunc = func(_ context.Context, ref string) error {
		if strings.HasPrefix(ref, "docker.io/") {
			return hub()
		}
		return notOnMirror
	}
	logger := &recordingLogger{t: t}
	request := official(time.Minute)
	request.Logger = logger

	_, err := Shared(context.Background(), m, request)

	require.NoError(t, err, "Docker Hub serves the image in the second round")
	assert.Equal(t, []string{hubImage, mirrorImage, secondImage, hubImage}, logger.attempts(), "a record for every attempt")
	assert.Len(t, logger.with("round", 1), 3, "three attempts in the first round")
	assert.Len(t, logger.with("round", 2), 1, "one in the second")
	assert.NotEmpty(t, logger.with("wait", nil), "the wait before the second round is logged")
	assert.NotEmpty(t, logger.with("registries", nil), "and so is the start of the pull, with where it will look")
}

func TestACallerThatJoinsAPullIsToldItIsWaitingOnIt(t *testing.T) {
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
	first, second := &recordingLogger{t: t}, &recordingLogger{t: t}
	done := make(chan error)
	go func() {
		request := official(time.Minute)
		request.Logger = first
		_, err := Shared(context.Background(), m, request)
		done <- err
	}()
	within(t, started)
	go func() {
		request := official(time.Minute)
		request.Logger = second
		_, err := Shared(context.Background(), m, request)
		done <- err
	}()
	require.Eventually(t, func() bool { return Waiters(m.Host(), hubImage) == 2 }, time.Second, time.Millisecond, "the second caller joins")
	let()
	require.NoError(t, within(t, done), "the pull serves the first caller")
	require.NoError(t, within(t, done), "and the second")

	assert.NotEmpty(t, first.with("registries", nil), "the caller that started the pull is told it is pulling")
	assert.Empty(t, first.with("waiting", nil), "and not that it is waiting on someone else")
	assert.NotEmpty(t, second.with("waiting", true), "the caller that joined is told it is waiting on a pull in progress")
	assert.Empty(t, second.with("registries", nil), "and not that it started one")
}

func TestNoRecordReachesTheLoggerOfACallerThatHasLeft(t *testing.T) {
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	SetWait(t, func(ctx context.Context, d time.Duration) error {
		select {
		case <-time.After(time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	leaver, stayer := &recordingLogger{t: t}, &recordingLogger{t: t}
	stayed := make(chan struct{})
	stayCtx, stop := context.WithCancel(context.Background())
	t.Cleanup(func() { stop(); <-stayed })
	go func() {
		request := official(time.Minute)
		request.Logger = stayer
		_, _ = Shared(stayCtx, m, request)
		close(stayed)
	}()
	require.Eventually(t, func() bool { return len(stayer.attempts()) > 0 }, 5*time.Second, time.Millisecond, "the pull starts")
	ctx, cancel := context.WithCancel(context.Background())
	left := make(chan struct{})
	go func() {
		request := official(time.Minute)
		request.Logger = leaver
		_, _ = Shared(ctx, m, request)
		leaver.close() // its test would end here: any later record fails this test
		close(left)
	}()
	require.Eventually(t, func() bool { return Waiters(m.Host(), hubImage) == 2 }, 5*time.Second, time.Millisecond, "the second caller joins")

	cancel()
	within(t, left)
	after := len(stayer.attempts())

	require.Eventually(t, func() bool { return len(stayer.attempts()) > after+3 }, 5*time.Second, time.Millisecond,
		"the pull goes on for the caller that stayed, and the caller that left is told none of it")
	assert.NotEmpty(t, leaver.with("waiting", true), "the caller that left was told it joined")
}
