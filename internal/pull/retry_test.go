package pull

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
)

// recordWaits replaces the wait between attempts with one that returns at
// once, as if the time had passed, and returns the waits asked for. Once the
// waits add up to more than timeout, it ends the wait as the pull timeout
// would.
func recordWaits(t *testing.T, timeout time.Duration) *[]time.Duration {
	var waits []time.Duration
	SetWait(t, func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		if total(waits) > timeout {
			return context.DeadlineExceeded
		}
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
	waits := recordWaits(t, 9*time.Minute)

	_, err := Shared(context.Background(), m, hubImage, 9*time.Minute, officialSources...)

	require.ErrorIs(t, err, context.DeadlineExceeded, "the last source is tried until the pull timeout")
	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "and the error names its refusal")
	assert.Greater(t, countRef(pulledRefs(m), secondImage), shortAttempts, "the last source is tried for longer than one with another after it")
	for _, d := range *waits {
		assert.LessOrEqual(t, d, 2*time.Minute, "no single wait is longer than two minutes")
	}
}

func TestALimitStillRefusingAtThePullTimeoutIsRemembered(t *testing.T) {
	SetRateLimitMemory(t, time.Hour)
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	recordWaits(t, 9*time.Minute)
	_, err := Shared(context.Background(), m, hubImage, 9*time.Minute, officialSources...)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the limit refused until the pull timeout")
	asked := len(pulledRefs(m))

	_, err = Shared(context.Background(), m, hubImage, time.Minute, officialSources...)

	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "a later pull is told the limit is spent")
	assert.Len(t, pulledRefs(m), asked, "without waiting on the last source again")
}

func TestALimitCutOffAfterAFewAttemptsIsNotRemembered(t *testing.T) {
	SetRateLimitMemory(t, time.Hour)
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	waits := 0
	SetWait(t, func(context.Context, time.Duration) error {
		if waits++; waits < 3 {
			return nil
		}
		return context.DeadlineExceeded // a short pull timeout ends the third wait
	})
	_, err := Shared(context.Background(), m, hubImage, 9*time.Minute, officialSources...)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the pull timeout cut it off")
	asked := countRef(pulledRefs(m), secondImage)

	recordWaits(t, 9*time.Minute)
	_, err = Shared(context.Background(), m, hubImage, 9*time.Minute, officialSources...)

	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "the last source refuses again")
	assert.Greater(t, countRef(pulledRefs(m), secondImage), asked, "because three refusals were not remembered, it is asked again")
}
