package pull

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
)

// recordWaits replaces the wait between attempts with one that returns at
// once, and returns the waits asked for.
func recordWaits(t *testing.T) *[]time.Duration {
	var waits []time.Duration
	SetWait(t, func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	})
	return &waits
}

func total(waits []time.Duration) time.Duration {
	var sum time.Duration
	for _, d := range waits {
		sum += d
	}
	return sum
}

func TestTheLastSourceIsRetriedUntilThePullTimeout(t *testing.T) {
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	waits := recordWaits(t)

	_, err := Shared(context.Background(), m, hubImage, 9*time.Minute, officialSources...)

	require.ErrorIs(t, err, dockerclient.ErrRateLimited, "every source refused")
	var timedOut *TimeoutError
	assert.False(t, errors.As(err, &timedOut), "the registry's refusal is returned before the pull timeout ends")
	assert.Greater(t, countRef(pulledRefs(m), secondImage), shortAttempts, "the last source is tried for longer than one with another after it")
	assert.LessOrEqual(t, total(*waits), 9*time.Minute, "the waits end within the pull timeout")
	for _, d := range *waits {
		assert.LessOrEqual(t, d, 2*time.Minute, "no single wait is longer than two minutes")
	}
}
