package mongod_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
	"github.com/tophergopher/dbtest/mongod"
)

// noWait makes the waits between pull attempts end at once.
func noWait(context.Context, time.Duration) error { return nil }

// waitForever makes a wait between pull attempts last until its context
// ends, as a long backoff would.
func waitForever(ctx context.Context, _ time.Duration) error {
	<-ctx.Done()
	return ctx.Err()
}

// Failures as the daemon reports them; see dockerclient's tests for where
// each wording comes from.
var (
	rateLimitedWhenResolving = &dockerclient.StatusError{StatusCode: 500, Method: "POST", Path: "/images/create",
		Message: `unknown: failed to resolve reference "docker.io/library/mongo:8.0": unexpected status from HEAD request to https://registry-1.docker.io/v2/library/mongo/manifests/8.0: 429 Too Many Requests`}
	rateLimitedInTheStream = &dockerclient.PullError{Ref: "docker.io/library/mongo:8.0",
		Message: "error from registry: You have reached your unauthenticated pull rate limit. https://www.docker.com/increase-rate-limit"}
	registryDown = &dockerclient.StatusError{StatusCode: 500, Method: "POST", Path: "/images/create",
		Message: `unknown: failed to resolve reference "docker.io/library/mongo:8.0": unexpected status from HEAD request: 503 Service Unavailable`}
)

// noMirrorImage is on Docker Hub, but in no repository a mirror or the copy
// job serves, so Docker Hub is the only registry a pull of it asks.
const noMirrorImage = "bitnami/mongodb:8.0"

// failingThen makes m's pulls fail with err the given number of times, and
// then succeed.
func failingThen(m *dockermock.Mock, err error, failures int) {
	pulls := 0
	m.ImagePullFunc = func(context.Context, string) error {
		pulls++
		if pulls <= failures {
			return err
		}
		return nil
	}
}

func TestAPullThatFailsForATemporaryReasonIsTriedAgain(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	temporary := map[string]error{
		"a rate limit when resolving the tag": rateLimitedWhenResolving,
		"a rate limit in the stream":          rateLimitedInTheStream,
		"a 429 status":                        &dockerclient.StatusError{StatusCode: 429, Message: "too many requests"},
		"a registry that is down":             registryDown,
		"a gateway that timed out": &dockerclient.StatusError{StatusCode: 500,
			Message: `unknown: failed to resolve reference "docker.io/library/mongo:8.0": unexpected status from HEAD request: 504 Gateway Timeout`},
		"a connection that timed out": &dockerclient.PullError{Ref: "docker.io/library/mongo:8.0", Message: "read tcp 172.17.0.1:43210->104.18.0.1:443: i/o timeout"},
		"a dropped download":          &dockerclient.PullError{Ref: "docker.io/library/mongo:8.0", Message: "short read: expected 100 bytes but got 50: unexpected EOF"},
	}
	for name, failure := range temporary {
		t.Run(name, func(t *testing.T) {
			m := pullMock(t)
			missingImage(m)
			failingThen(m, failure, 2)

			err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithImage(noMirrorImage))

			assert.NoError(t, err, "a temporary failure that clears is not reported")
			assert.Len(t, m.CallsTo("ImagePull"), 3, "the pull was tried until it succeeded")
		})
	}
}

func TestAPullThatARetryCannotFixFailsAtOnce(t *testing.T) {
	mongod.SetPullWait(t, noWait)
	permanent := map[string]error{
		"a missing tag":       &dockerclient.StatusError{StatusCode: 404, Message: "manifest for mongo:0.1 not found"},
		"refused credentials": &dockerclient.StatusError{StatusCode: 401, Message: "authentication required"},
		"access denied, as a 500": &dockerclient.StatusError{StatusCode: 500,
			Message: "pull access denied, repository does not exist or may require authorization: authorization failed: no basic auth credentials"},
		"access denied, in the stream": &dockerclient.PullError{Ref: "docker.io/library/mongo:8.0", Message: "error from registry: denied"},
		"an unreachable daemon":        &dockerclient.ConnectionError{Host: "unix:///var/run/docker.sock", Problem: "no such file"},
	}
	for name, failure := range permanent {
		t.Run(name, func(t *testing.T) {
			m := pullMock(t)
			missingImage(m)
			failingThen(m, failure, 2)

			err := mongod.PullImage(context.Background(), mongod.DefaultOptions().WithDocker(m).WithImage(noMirrorImage))

			assert.ErrorIs(t, err, failure, "the failure is reported")
			assert.Len(t, m.CallsTo("ImagePull"), 1, "without trying again, which would only fail the same way and cost time")
		})
	}
}

func TestRetryingStopsWhenTheTimeRunsOut(t *testing.T) {
	cases := map[string]struct {
		opts   mongod.Options
		cancel bool
		want   error
	}{
		"the pull timeout ends": {opts: mongod.DefaultOptions().WithImage(noMirrorImage).WithPullTimeout(50 * time.Millisecond), want: context.DeadlineExceeded},
		"the context ends":      {opts: mongod.DefaultOptions().WithImage(noMirrorImage), cancel: true, want: context.Canceled},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// The time runs out while the pull waits to try again.
			mongod.SetPullWait(t, func(pullCtx context.Context, _ time.Duration) error {
				if tc.cancel {
					cancel()
				}
				return waitForever(pullCtx, 0)
			})
			m := pullMock(t)
			missingImage(m)
			m.ImagePullFunc = func(context.Context, string) error { return registryDown }

			err := receive(t, pullInBackground(ctx, tc.opts.WithDocker(m)))

			require.ErrorIs(t, err, tc.want, "retrying stops when the caller's time runs out")
			assert.ErrorIs(t, err, registryDown, "and the error still says why the pull failed")
			assert.Len(t, m.CallsTo("ImagePull"), 1, "no attempt is made once the time is up")
		})
	}
}
