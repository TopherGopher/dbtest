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
	require.NotEmpty(t, *waits, "the last source is waited on")
	before := (*waits)[:len(*waits)-1]
	assert.LessOrEqual(t, total(before), 9*time.Minute, "every wait but the last ends within the pull timeout, and the last runs into it")
	for _, d := range *waits {
		assert.LessOrEqual(t, d, 2*time.Minute, "no single wait is longer than two minutes")
	}
}

func TestALimitStillRefusingAtThePullTimeoutIsRemembered(t *testing.T) {
	SetRateLimitMemory(t, time.Hour)
	m := bySource(t, map[string]error{"docker.io/": rateLimited, "public.ecr.aws/": rateLimited, "mirror.example/": rateLimited})
	SetWait(t, func(ctx context.Context, _ time.Duration) error {
		<-ctx.Done() // the pull timeout ends during a wait
		return ctx.Err()
	})
	_, err := Shared(context.Background(), m, hubImage, 50*time.Millisecond, officialSources...)
	var timedOut *TimeoutError
	require.ErrorAs(t, err, &timedOut, "the pull timeout ended it")
	asked := len(pulledRefs(m))

	_, err = Shared(context.Background(), m, hubImage, time.Minute, officialSources...)

	assert.ErrorIs(t, err, dockerclient.ErrRateLimited, "a later pull is told the limit is spent")
	assert.Len(t, pulledRefs(m), asked, "without waiting on the last source again")
}
