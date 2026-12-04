package pull

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
)

const (
	hubImage    = "docker.io/library/mongo:8.0"
	mirrorImage = "public.ecr.aws/docker/library/mongo:8.0"
	copyImage   = "ghcr.io/tophergopher/dbtest/library/mongo:8.0"
	// secondImage is hubImage on a second mirror, which only these tests
	// have, so that a pull can be followed across more than one mirror.
	secondImage = "mirror.example/library/mongo:8.0"
)

// officialSources gives an official image two mirrors: ECR, then the second.
var officialSources = []Mirror{OfficialImages, HubMirror("library", "mirror.example")}

var (
	rateLimited = &dockerclient.PullError{Ref: hubImage,
		Message: "error from registry: You have reached your unauthenticated pull rate limit. https://www.docker.com/increase-rate-limit"}
	registryDown = &dockerclient.StatusError{StatusCode: 500, Method: "POST", Path: "/images/create",
		Message: "Get \"https://registry-1.docker.io/v2/\": 503 Service Unavailable"}
	notOnMirror = &dockerclient.StatusError{StatusCode: 404, Method: "POST", Path: "/images/create",
		Message: "manifest unknown"}
	daemonGone = &dockerclient.ConnectionError{Host: "unix:///var/run/docker.sock", Err: errors.New("connection refused")}
)

// official is a request for hubImage from Docker Hub and both mirrors, in
// that order every round.
func official(timeout time.Duration) Request {
	return Request{Image: hubImage, Mirrors: officialSources, InOrder: true, Timeout: timeout}
}

// bySource is a daemon that has no image and answers each pull by the
// registry the reference names: the error for the first prefix it starts
// with, or success if none matches. Waits between rounds return at once.
func bySource(t testing.TB, failures map[string]error) *dockermock.Mock {
	SetWait(t, func(context.Context, time.Duration) error { return nil })
	return &dockermock.Mock{
		HostFunc: t.Name,
		ImageInspectFunc: func(context.Context, string) (dockerclient.ImageInspect, error) {
			return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
		},
		ImagePullFunc: func(_ context.Context, ref string) error {
			for prefix, err := range failures {
				if strings.HasPrefix(ref, prefix) {
					return err
				}
			}
			return nil
		},
	}
}

// failingFor is a pull that fails with err until it has been asked times
// times, then succeeds.
func failingFor(times int, err error) func() error {
	var mu sync.Mutex
	asked := 0
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		if asked++; asked <= times {
			return err
		}
		return nil
	}
}

// within returns the next value from ch, failing the test rather than
// hanging if none comes.
func within[T any](t testing.TB, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived within five seconds")
		var zero T
		return zero
	}
}

// pulledRefs returns the references m was asked to pull, in order.
func pulledRefs(m *dockermock.Mock) []string {
	var refs []string
	for _, call := range m.CallsTo("ImagePull") {
		refs = append(refs, call.Args[0].(string))
	}
	return refs
}

// countRef returns how many of refs are ref.
func countRef(refs []string, ref string) int {
	n := 0
	for _, r := range refs {
		if r == ref {
			n++
		}
	}
	return n
}

// recordWaits replaces the wait between rounds with one that returns at
// once, as if the time had passed, and returns the waits asked for. The pull
// counts that time, so it still stops at its deadline.
func recordWaits(t testing.TB) *[]time.Duration {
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

// reversing makes every random order the reverse of the fixed one, so a test
// can tell which order a round used.
func reversing(t testing.TB) {
	SetShuffle(t, func(n int, swap func(i, j int)) {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			swap(i, j)
		}
	})
}

// record is one call to a recordingLogger.
type record struct {
	level string
	kv    map[string]any
}

// recordingLogger keeps every record it is given. Once closed, a record is a
// failure of the test that owns it, as writing to an ended test's log would
// be.
type recordingLogger struct {
	t       testing.TB
	mu      sync.Mutex
	records []record
	closed  bool
}

func (l *recordingLogger) log(level string, kv []any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		l.t.Errorf("a %s record reached a logger whose caller had left: %v", level, kv)
		return
	}
	fields := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		if key, ok := kv[i].(string); ok {
			fields[key] = kv[i+1]
		}
	}
	l.records = append(l.records, record{level: level, kv: fields})
}

func (l *recordingLogger) Debug(_ string, kv ...any) { l.log("debug", kv) }
func (l *recordingLogger) Info(_ string, kv ...any)  { l.log("info", kv) }
func (l *recordingLogger) Warn(_ string, kv ...any)  { l.log("warn", kv) }
func (l *recordingLogger) Error(_ string, kv ...any) { l.log("error", kv) }

// close makes any later record fail the test.
func (l *recordingLogger) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
}

// with returns the records that have key, and value if value is not nil.
func (l *recordingLogger) with(key string, value any) []record {
	l.mu.Lock()
	defer l.mu.Unlock()
	var found []record
	for _, r := range l.records {
		v, ok := r.kv[key]
		if ok && (value == nil || v == value) {
			found = append(found, r)
		}
	}
	return found
}

// attempts returns the registry of each attempt the logger was told of, in
// order.
func (l *recordingLogger) attempts() []string {
	var registries []string
	for _, r := range l.with("registry", nil) {
		if _, ok := r.kv["round"]; ok {
			registries = append(registries, r.kv["registry"].(string))
		}
	}
	return registries
}

// eachOnce reports whether refs holds every one of want exactly once.
func eachOnce(refs, want []string) bool {
	return len(refs) == len(want) && !slices.ContainsFunc(want, func(w string) bool { return countRef(refs, w) != 1 })
}
