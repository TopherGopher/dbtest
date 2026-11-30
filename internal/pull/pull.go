// Package pull fetches images for the packages that start containers, such
// as mongod. Callers in one process that need the same image from the same
// daemon share one pull. A pull asks every registry that has the image once
// a round, in a random order unless asked for a fixed one, and keeps going
// round after round until the image arrives or the pull timeout ends.
package pull

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tophergopher/dbtest/dockerclient"
)

// Request says which image to pull and how.
type Request struct {
	// Image is the reference asked for. If it names Docker Hub or one of
	// Mirrors, the same image is pulled from Docker Hub and every mirror
	// too. Any other registry is the only one asked.
	Image string
	// List, when set, names the image on several registries, in the order
	// to ask them every round, and nothing else is asked. Image is then
	// ignored.
	List []string
	// Mirrors are the registries that serve Docker Hub's images.
	Mirrors []Mirror
	// InOrder asks the registries in the same order every round: Image's,
	// then Docker Hub, then each mirror. Otherwise each round takes a new
	// random order.
	InOrder bool
	// Timeout ends the pull.
	Timeout time.Duration
	// Logger gets a record of each attempt while the caller waits. Nil
	// discards them.
	Logger dockerclient.Logger
}

// pullKey names a pull: the daemon, the image by its Docker Hub name when it
// has one, and for a listed pull every entry, so that pulls of one image
// from different lists stay apart.
type pullKey struct{ host, image, list string }

// key returns the pull that r shares with other callers on host.
func (r Request) key(host string) pullKey {
	if len(r.List) > 0 {
		return pullKey{host: host, image: r.List[0], list: strings.Join(r.List, ",")}
	}
	if path, ok := r.hubPath(); ok {
		return pullKey{host: host, image: "docker.io/" + path}
	}
	return pullKey{host: host, image: r.Image}
}

// names returns every name the image has, in the fixed order: the name
// asked for, then Docker Hub's, then each mirror's. A Docker Hub name is
// spelled out in full, so "mongo:8.0" is "docker.io/library/mongo:8.0".
func (r Request) names() []string {
	if len(r.List) > 0 {
		return r.List
	}
	path, ok := r.hubPath()
	if !ok {
		return []string{r.Image}
	}
	hub := "docker.io/" + path
	names := []string{r.Image}
	if _, onHub := dockerHubPath(r.Image); onHub {
		names[0] = hub
	}
	for _, name := range append([]string{hub}, r.mirrorNames(hub)...) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// hubPath returns the image's path on Docker Hub, whichever known
// registry's name it is given by.
func (r Request) hubPath() (string, bool) {
	if path, ok := dockerHubPath(r.Image); ok {
		return path, true
	}
	for _, m := range r.Mirrors {
		if path, ok := m.path(r.Image); ok {
			return path, true
		}
	}
	return "", false
}

// mirrorNames returns each mirror's name for the image Docker Hub calls hub.
func (r Request) mirrorNames(hub string) []string {
	var names []string
	for _, m := range r.Mirrors {
		if name, ok := m.Name(hub); ok {
			names = append(names, name)
		}
	}
	return names
}

// waiter is one caller waiting on a pull.
type waiter struct{ logger dockerclient.Logger }

// sharedPull is one pull in progress.
type sharedPull struct {
	ctx      context.Context // bounded by the starting caller's pull timeout
	cancel   context.CancelFunc
	done     chan struct{} // closed once ref, err and timedOut are set
	ref      string        // the reference the image was pulled as
	err      error
	timedOut bool          // set when the starting caller's pull timeout ended the pull
	timeout  time.Duration // that pull timeout
	deadline time.Time     // when that pull timeout ends the pull
	image    string        // the image, by its first name
	sources  []string      // every name it has, in the fixed order
	inOrder  bool          // every round asks sources in their fixed order
	// waiting holds the callers waiting on the pull, and failures the
	// latest failure of each source. Both are guarded by pulls.
	waiting  map[*waiter]struct{}
	failures map[string]error
	// logMu is held while a record is written and while a caller leaves,
	// so no record reaches the logger of a caller that has left.
	logMu sync.Mutex
	// pause and shuffle are read once, when the pull starts, so a test
	// that replaces them cannot race a pull still running.
	pause   func(ctx context.Context, d time.Duration) error
	shuffle func(n int, swap func(i, j int))
}

// pulls holds the pulls in progress. A pull is removed when it ends or when
// its last waiter leaves, so no caller joins a pull that has failed or that
// nobody wants.
var pulls = struct {
	sync.Mutex
	inProgress map[pullKey]*sharedPull
}{inProgress: make(map[pullKey]*sharedPull)}

// Shared pulls the image r asks for, or joins a pull of it from the same
// daemon that is already in progress, and waits for it within ctx and
// r.Timeout. Callers that share a pull share the first caller's registries
// and order.
//
// Shared returns the name the image has on the daemon. A pull cut short by
// the timeout returns a *TimeoutError. One that failed at more than one
// registry returns a *SourcesError.
func Shared(ctx context.Context, docker dockerclient.Client, r Request) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err // a caller that has given up starts nothing
	}
	key := r.key(docker.Host())
	w := &waiter{logger: r.Logger}
	if w.logger == nil {
		w.logger = dockerclient.NopLogger()
	}
	p, started := join(ctx, key, r, w)
	defer leave(key, p, w)
	if started {
		w.logger.Info("Pulling the image. Others that need it meanwhile wait for this pull.",
			"image", p.image, "registries", p.sources, "inOrder", p.inOrder)
		go p.run(docker, key)
	} else {
		w.logger.Info("Waiting for a pull of the image that is already in progress.", "image", p.image, "waiting", true)
	}
	return p.wait(ctx, r.Timeout)
}

// TimeoutError is a pull that the pull timeout cut short. It matches
// context.DeadlineExceeded and the daemon's own error.
type TimeoutError struct {
	Timeout time.Duration
	Err     error
}

func (e *TimeoutError) Error() string {
	return fmt.Sprintf("the pull did not finish within %s (%v)", e.Timeout, e.Err)
}

func (e *TimeoutError) Unwrap() []error { return []error{context.DeadlineExceeded, e.Err} }

// join returns the pull in progress for key, creating one if there is none,
// and counts w as waiting on it. started reports whether w created it, and
// so must run it.
func join(ctx context.Context, key pullKey, r Request, w *waiter) (p *sharedPull, started bool) {
	pulls.Lock()
	defer pulls.Unlock()
	p = pulls.inProgress[key]
	if p == nil {
		p, started = newPull(ctx, key, r), true
		pulls.inProgress[key] = p
	}
	p.waiting[w] = struct{}{}
	return p, started
}

// newPull returns a pull bounded by the caller's pull timeout but not by
// its context, so the caller can leave without failing others waiting on
// it.
func newPull(ctx context.Context, key pullKey, r Request) *sharedPull {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.Timeout)
	deadline, _ := bounded.Deadline()
	return &sharedPull{ctx: bounded, cancel: cancel, done: make(chan struct{}), timeout: r.Timeout, deadline: deadline,
		image: key.image, sources: r.names(), inOrder: r.InOrder || len(r.List) > 0,
		waiting: map[*waiter]struct{}{}, failures: map[string]error{}, pause: pullWait, shuffle: shuffle}
}

// run pulls the image and records the result.
func (p *sharedPull) run(docker dockerclient.Client, key pullKey) {
	defer p.cancel()
	p.ref, p.err = p.fetch(p.ctx, docker)
	p.timedOut = p.err != nil && (errors.Is(p.ctx.Err(), context.DeadlineExceeded) || errors.Is(p.err, errNoTimeLeft))
	finish(key, p)
	close(p.done)
}

// leave stops counting w as waiting. The last to leave cancels the pull
// and forgets it, under the same lock join takes, so no caller joins a pull
// that is being cancelled.
func leave(key pullKey, p *sharedPull, w *waiter) {
	p.logMu.Lock()
	defer p.logMu.Unlock()
	pulls.Lock()
	defer pulls.Unlock()
	delete(p.waiting, w)
	if len(p.waiting) > 0 {
		return
	}
	forgetLocked(key, p)
	p.cancel()
}

// finish removes p from the pulls in progress.
func finish(key pullKey, p *sharedPull) {
	pulls.Lock()
	defer pulls.Unlock()
	forgetLocked(key, p)
}

// forgetLocked removes p from the pulls in progress, unless a newer pull has
// already taken its place. The caller holds the lock.
func forgetLocked(key pullKey, p *sharedPull) {
	if pulls.inProgress[key] == p {
		delete(pulls.inProgress, key)
	}
}

// info writes a record to the logger of every caller waiting on the pull.
func (p *sharedPull) info(msg string, kv ...any) {
	p.logMu.Lock()
	defer p.logMu.Unlock()
	pulls.Lock()
	loggers := make([]dockerclient.Logger, 0, len(p.waiting))
	for w := range p.waiting {
		loggers = append(loggers, w.logger)
	}
	pulls.Unlock()
	for _, l := range loggers {
		l.Info(msg, kv...)
	}
}

// wait returns the pull's result, or this caller's own error if its context
// or its pull timeout ends first. If a pull timeout ended it, rather than a
// context, the error is a *TimeoutError. A caller that joined a pull waits
// no longer than the pull timeout of the caller that started it.
func (p *sharedPull) wait(ctx context.Context, timeout time.Duration) (string, error) {
	// A caller whose time ends no sooner than the pull's waits for the pull
	// itself, so that it sees the pull's own result. pullGrace still frees
	// it if a Docker client ignores the pull's context.
	limit := timeout
	if until := time.Until(p.deadline); until <= timeout {
		limit = until + pullGrace
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-p.done:
		if p.timedOut {
			return "", &TimeoutError{Timeout: p.timeout, Err: p.err}
		}
		return p.ref, p.err
	case <-ctx.Done():
		return "", withCause(ctx.Err(), p.failed())
	case <-timer.C:
		return "", &TimeoutError{Timeout: timeout, Err: withCause(context.DeadlineExceeded, p.failed())}
	}
}

// fetch asks the registries round after round until one provides the image,
// and returns the name it has on the daemon. A copy the daemon already has,
// under any of the image's names, is used without asking a registry.
func (p *sharedPull) fetch(ctx context.Context, docker dockerclient.Client) (string, error) {
	if ref, ok := p.onDaemon(ctx, docker); ok {
		p.info("Using the image already on the daemon.", "image", p.image, "ref", ref)
		return ref, nil
	}
	waits := newWaits(ctx)
	left := p.sources
	for round := 1; ; round++ {
		ref, still, err := p.round(ctx, docker, left, round)
		if ref != "" || err != nil {
			return ref, err
		}
		if len(still) == 0 {
			return "", p.failed()
		}
		left = still
		d, more := waits.next()
		if more {
			p.info("Asking the registries again after a wait.", "image", p.image, "wait", d, "afterRound", round)
		}
		// The last wait runs into the pull timeout, so the pull lasts as long
		// as its timeout and a caller arriving meanwhile can still join it.
		if err := p.pause(ctx, d); err != nil {
			return "", withCause(err, p.failed())
		}
		if !more {
			return "", withCause(errNoTimeLeft, p.failed())
		}
	}
}

// round asks each of sources once, and returns the name of the one that
// provided the image, or the sources worth asking again. A failure that no
// later round could get past, such as the daemon going away, is returned as
// err.
func (p *sharedPull) round(ctx context.Context, docker dockerclient.Client, sources []string, n int) (ref string, still []string, err error) {
	for _, source := range p.order(sources) {
		err := p.attempt(ctx, docker, source, n)
		switch {
		case err == nil:
			return source, nil, nil
		case stops(ctx, err):
			return "", nil, p.failed()
		case temporary(err):
			still = append(still, source)
		}
	}
	// A registry that does not have the image, or refuses it for good, is
	// left out of later rounds.
	return "", p.inFixedOrder(still), nil
}

// attempt asks source for the image once, and records how it went.
func (p *sharedPull) attempt(ctx context.Context, docker dockerclient.Client, source string, n int) error {
	err := docker.ImagePull(ctx, source)
	if err == nil {
		p.info("Pulled the image.", "image", p.image, "registry", source, "round", n)
		return nil
	}
	pulls.Lock()
	p.failures[source] = err
	pulls.Unlock()
	p.info("A registry could not provide the image.", "image", p.image, "registry", source, "round", n, "error", err)
	return err
}

// order returns sources in the order to ask them this round.
func (p *sharedPull) order(sources []string) []string {
	if p.inOrder {
		return sources
	}
	shuffled := slices.Clone(sources)
	p.shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	return shuffled
}

// inFixedOrder returns some of the pull's sources in their fixed order.
func (p *sharedPull) inFixedOrder(some []string) []string {
	var ordered []string
	for _, source := range p.sources {
		if slices.Contains(some, source) {
			ordered = append(ordered, source)
		}
	}
	return ordered
}

// failed returns the latest failure of each source that has failed, in the
// fixed order, or nil if none has.
func (p *sharedPull) failed() error {
	pulls.Lock()
	defer pulls.Unlock()
	var failures []SourceFailure
	for _, source := range p.sources {
		if err, ok := p.failures[source]; ok {
			failures = append(failures, SourceFailure{Ref: source, Err: err})
		}
	}
	return failedAt(p.image, failures)
}

// onDaemon returns the first of the image's names the daemon already has.
func (p *sharedPull) onDaemon(ctx context.Context, docker dockerclient.Client) (string, bool) {
	for _, source := range p.sources {
		if _, err := docker.ImageInspect(ctx, source); err == nil {
			return source, true
		}
	}
	return "", false
}

// withCause adds the latest failures, if there were any, to the error that
// ended the wait. Both match with errors.Is.
func withCause(ended, last error) error {
	if last == nil {
		return ended
	}
	return fmt.Errorf("%w; the last attempts failed: %w", ended, last)
}

// stops reports whether no later attempt could help: the pull's time is up,
// or the daemon cannot be reached.
func stops(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, dockerclient.ErrConnectionFailed)
}

// errNoTimeLeft ends a pull whose last wait, which runs into the pull
// timeout, returned a moment before the deadline passed. The pull timed out
// all the same.
var errNoTimeLeft = fmt.Errorf("the next round would start after the pull timeout: %w", context.DeadlineExceeded)

// Each wait between rounds is random, up to a ceiling that doubles from
// firstWait to maxWait, so that many processes do not ask at the same moment
// and a rate limit that takes minutes to clear is outlasted.
const (
	firstWait = 2 * time.Second
	maxWait   = 2 * time.Minute
)

// waits chooses the wait before each round.
type waits struct {
	ceiling  time.Duration
	start    time.Time
	deadline time.Time
	waited   time.Duration
}

func newWaits(ctx context.Context) *waits {
	deadline, _ := ctx.Deadline()
	return &waits{ceiling: firstWait, start: time.Now(), deadline: deadline}
}

// next returns the wait before the next round, and false if that round
// would start after the deadline.
func (w *waits) next() (time.Duration, bool) {
	d := rand.N(w.ceiling)
	w.ceiling = min(w.ceiling*2, maxWait)
	// Time passes during the waits and the pulls, but a test's waits return
	// at once, so whichever has taken longer counts.
	spent := max(time.Since(w.start), w.waited)
	w.waited += d
	return d, w.deadline.IsZero() || w.start.Add(spent+d).Before(w.deadline)
}

// pullGrace is how long past the pull's deadline a caller waits for the
// pull to end, in case a Docker client does not stop when its context ends.
// Tests shorten it.
var pullGrace = 5 * time.Second

// pullWait waits d, or until ctx ends. Tests replace it.
var pullWait = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// shuffle puts a round's registries in a random order. Tests replace it.
var shuffle = rand.Shuffle

// temporaryFailures are the parts of a daemon's message that say a pull may
// work if tried again: a registry that answered with a 5xx, and a download
// that was cut off.
var temporaryFailures = []string{
	"500 internal server error", "502 bad gateway", "503 service unavailable", "504 gateway timeout",
	"unexpected eof", "connection reset by peer", "i/o timeout", "tls handshake timeout",
}

// temporary reports whether a failed pull may work if tried again: a rate
// limit, or a registry failure that may pass. The daemon gives registry
// failures no type of their own: it reports them as a 500, or inside the
// pull's stream, alongside failures no retry can fix, such as "pull access
// denied". Only its message tells them apart.
func temporary(err error) bool {
	if errors.Is(err, dockerclient.ErrRateLimited) {
		return true
	}
	msg := strings.ToLower(failureMessage(err))
	for _, mark := range temporaryFailures {
		if strings.Contains(msg, mark) {
			return true
		}
	}
	return false
}

// failureMessage returns the daemon's message for a pull that failed in the
// registry: a 5xx answer, or a failure inside the pull's stream. Anything
// else has no message worth reading.
func failureMessage(err error) string {
	var status *dockerclient.StatusError
	if errors.As(err, &status) && status.StatusCode >= http.StatusInternalServerError {
		return status.Message
	}
	var pull *dockerclient.PullError
	if errors.As(err, &pull) {
		return pull.Message
	}
	return ""
}
