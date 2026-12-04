package pull

import (
	"context"
	"time"
)

// These let tests, here and in the image packages, observe and steer pulls
// without sleeping or reading messages.

// Waiters reports how many callers are waiting on the pull of image from the
// daemon at host, so a test can tell when every caller has joined it.
func Waiters(host, image string) int {
	pulls.Lock()
	defer pulls.Unlock()
	if p := pulls.inProgress[pullKey{host: host, image: image}]; p != nil {
		return len(p.waiting)
	}
	return 0
}

// SetWait replaces the wait between rounds until the test ends, so a test
// of the rounds does not sleep for real.
func SetWait(t interface{ Cleanup(func()) }, wait func(ctx context.Context, d time.Duration) error) {
	pulls.Lock()
	saved := pullWait
	pullWait = wait
	pulls.Unlock()
	t.Cleanup(func() {
		pulls.Lock()
		defer pulls.Unlock()
		pullWait = saved
	})
}

// SetShuffle replaces how a round's registries are put in a random order,
// until the test ends, so a test can tell which order a round used.
func SetShuffle(t interface{ Cleanup(func()) }, fn func(n int, swap func(i, j int))) {
	pulls.Lock()
	saved := shuffle
	shuffle = fn
	pulls.Unlock()
	t.Cleanup(func() {
		pulls.Lock()
		defer pulls.Unlock()
		shuffle = saved
	})
}
