// Package pull fetches images for the packages that start containers, such
// as mongod. Callers in one process that need the same image from the same
// daemon share one pull. A pull that fails for a temporary reason is tried
// again. A pull that one registry cannot serve moves on to the image's
// mirrors, in order.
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

// pullKey identifies a pull: the daemon's address and the image reference.
// pullKey names a pull: the daemon, the image, and for a listed pull every
// entry, so that pulls of one image from different lists stay apart.
type pullKey struct{ host, image, list string }

// sharedPull is one pull in progress.
type sharedPull struct {
	cancel   context.CancelFunc
	done     chan struct{} // closed once ref, err and timedOut are set
	ref      string        // the reference the image was pulled as
	err      error
	timedOut bool          // set when the starting caller's pull timeout ended the pull
	timeout  time.Duration // that pull timeout
	deadline time.Time     // when that pull timeout ends the pull
	waiters  int           // guarded by pulls
	image    string        // the reference asked for
	sources  []string      // where to pull it from, in order
	listed   bool          // the caller named every source, so none is the image's own registry
	// failures holds the sources that have failed so far, current is the
	// source being pulled, and last is its latest failure. All three are
	// guarded by pulls. A caller that leaves during the pull is told of them.
	failures []SourceFailure
	current  string
	last     error
	// pause waits between attempts. It is read once, when the pull starts,
	// so a test that replaces pullWait cannot race a pull still running.
	pause func(ctx context.Context, d time.Duration) error
}

// pulls holds the pulls in progress. A pull is removed when it ends or when
// its last waiter leaves, so no caller joins a pull that has failed or that
// nobody wants.
var pulls = struct {
	sync.Mutex
	inProgress map[pullKey]*sharedPull
	// spent holds each source a rate limit has refused, and when to try it
	// again.
	spent map[pullKey]*spentLimitError
}{inProgress: make(map[pullKey]*sharedPull), spent: make(map[pullKey]*spentLimitError)}

// rateLimitMemory is how long a source is skipped after its rate limit
// refuses a pull. Meanwhile, a pull with no other source fails at once.
// Tests change it.
var rateLimitMemory = 5 * time.Minute

// Shared pulls image, or joins a pull of it from the same daemon that is
// already in progress, and waits for it within ctx and timeout. If image's
// own registry cannot serve it, Shared tries each mirror's name for it in
// turn, and uses a mirror's copy the daemon already has. Callers that share
// a pull share the first caller's mirrors.
//
// Shared returns the name the image has on the daemon, which is the
// mirror's name when a mirror served it. A pull cut short by timeout
// returns a *TimeoutError. One that failed at more than one source returns
// a *SourcesError.
func Shared(ctx context.Context, docker dockerclient.Client, image string, timeout time.Duration, mirrors ...Mirror) (string, error) {
	key := pullKey{host: docker.Host(), image: image}
	p := join(ctx, docker, key, timeout, false, sources(image, mirrors...)...)
	defer leave(key, p)
	return p.wait(ctx, timeout)
}

// SharedList is Shared for an image the caller names on several registries,
// in the order to try them, with no mirrors added. A first entry that is
// missing or private does not stop the pull, since the next entry is the
// same image elsewhere. It returns the entry that served the image. refs
// must not be empty.
func SharedList(ctx context.Context, docker dockerclient.Client, refs []string, timeout time.Duration) (string, error) {
	key := pullKey{host: docker.Host(), image: refs[0], list: strings.Join(refs, ",")}
	p := join(ctx, docker, key, timeout, true, refs...)
	defer leave(key, p)
	return p.wait(ctx, timeout)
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

// join returns the pull in progress for key, starting one if there is none,
// and counts the caller as waiting on it.
func join(ctx context.Context, docker dockerclient.Client, key pullKey, timeout time.Duration, listed bool, from ...string) *sharedPull {
	pulls.Lock()
	defer pulls.Unlock()
	p := pulls.inProgress[key]
	if p == nil {
		p = startPull(ctx, docker, key, timeout, listed, from...)
		pulls.inProgress[key] = p
	}
	p.waiters++
	return p
}

// startPull starts a pull bounded by the caller's pull timeout but not by its
// context, so the caller can leave without failing others waiting on it.
func startPull(ctx context.Context, docker dockerclient.Client, key pullKey, timeout time.Duration, listed bool, from ...string) *sharedPull {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	deadline, _ := bounded.Deadline()
	p := &sharedPull{cancel: cancel, done: make(chan struct{}), timeout: timeout, deadline: deadline,
		pause: pullWait, image: key.image, sources: from, listed: listed}
	go func() {
		defer cancel()
		p.ref, p.err = p.fetch(bounded, docker, key.host)
		p.timedOut = p.err != nil && (errors.Is(bounded.Err(), context.DeadlineExceeded) || errors.Is(p.err, errFinalWait))
		finish(key, p)
		close(p.done)
	}()
	return p
}

// leave stops counting a caller as waiting. The last to leave cancels the
// pull and forgets it, under the same lock join takes, so no caller joins a
// pull that is being cancelled.
func leave(key pullKey, p *sharedPull) {
	pulls.Lock()
	defer pulls.Unlock()
	if p.waiters--; p.waiters > 0 {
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

// remember records that a rate limit refused the source in key, so later
// pulls skip it for rateLimitMemory.
func remember(key pullKey, refusal error) {
	pulls.Lock()
	defer pulls.Unlock()
	pulls.spent[key] = &spentLimitError{err: refusal, until: time.Now().Add(rateLimitMemory)}
}

// spentFor returns the refusal recorded for key, or nil if there is none or
// it has expired.
func spentFor(key pullKey) *spentLimitError {
	pulls.Lock()
	defer pulls.Unlock()
	spent := pulls.spent[key]
	if spent != nil && time.Now().Before(spent.until) {
		return spent
	}
	delete(pulls.spent, key)
	return nil
}

// spentLimitError is the failure recorded for a source skipped because its
// rate limit refused an earlier pull. It wraps that pull's error, so it
// matches ErrRateLimited.
type spentLimitError struct {
	err   error
	until time.Time
}

func (e *spentLimitError) Error() string {
	return fmt.Sprintf("%v; this registry's rate limit refused an earlier pull of the image, "+
		"so it is not asked again until %s. Try again after that time", e.err, e.until.Format(time.TimeOnly))
}

func (e *spentLimitError) Unwrap() error { return e.err }

// forgetLocked removes p from the pulls in progress, unless a newer pull has
// already taken its place. The caller holds the lock.
func forgetLocked(key pullKey, p *sharedPull) {
	if pulls.inProgress[key] == p {
		delete(pulls.inProgress, key)
	}
}

// wait returns the pull's result, or this caller's own error if its context
// or its pull timeout ends first. If a pull timeout ended it, rather than a
// context, the error is a *TimeoutError. A caller that joined a pull waits
// no longer than the pull timeout of the caller that started it.
func (p *sharedPull) wait(ctx context.Context, timeout time.Duration) (string, error) {
	// A caller whose time ends no sooner than the pull's waits for the pull
	// itself, so that it sees the pull's own result: a refusal the pull
	// remembers is recorded before the caller returns. pullGrace still frees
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
		return "", withCause(ctx.Err(), p.lastFailure())
	case <-timer.C:
		return "", &TimeoutError{Timeout: timeout, Err: withCause(context.DeadlineExceeded, p.lastFailure())}
	}
}

// lastFailure returns why the pull has not succeeded yet, or nil if nothing
// has failed: each source that has failed, and the latest failure of the one
// being pulled. A caller that leaves during a wait is told this.
func (p *sharedPull) lastFailure() error {
	pulls.Lock()
	defer pulls.Unlock()
	failures := slices.Clone(p.failures)
	if p.last != nil {
		failures = append(failures, SourceFailure{Ref: p.current, Err: p.last})
	}
	return failedAt(p.image, failures)
}

// begin records that source is now being pulled.
func (p *sharedPull) begin(source string) {
	pulls.Lock()
	defer pulls.Unlock()
	p.current, p.last = source, nil
}

// fail records that source could not provide the image.
func (p *sharedPull) fail(source string, err error) {
	pulls.Lock()
	defer pulls.Unlock()
	p.failures = append(p.failures, SourceFailure{Ref: source, Err: err})
	p.current, p.last = "", nil
}

// failed returns the error for every source that has failed.
func (p *sharedPull) failed() error {
	pulls.Lock()
	defer pulls.Unlock()
	return failedAt(p.image, slices.Clone(p.failures))
}

// withCause adds the last attempt's failure, if there was one, to the error
// that ended the wait. Both match with errors.Is.
func withCause(ended, last error) error {
	if last == nil {
		return ended
	}
	return fmt.Errorf("%w; the last attempt failed: %w", ended, last)
}

// fetch tries each source in turn until one provides the image, and returns
// the name it has on the daemon. It uses a mirror's copy the daemon already
// has, and skips a source whose rate limit refused a recent pull. A rate
// limit can last hours, so it is not waited out while another source
// remains. Other temporary failures are retried at the same source first.
func (p *sharedPull) fetch(ctx context.Context, docker dockerclient.Client, host string) (string, error) {
	if ref, ok := p.listedOnDaemon(ctx, docker); ok {
		return ref, nil
	}
	for i, source := range p.sources {
		if i > 0 && onDaemon(ctx, docker, source) {
			return source, nil
		}
		key := pullKey{host: host, image: source}
		if spent := spentFor(key); spent != nil {
			p.fail(source, spent)
			continue
		}
		another := i < len(p.sources)-1
		p.begin(source)
		attempts, err := p.pullWithRetries(ctx, docker, source, another)
		if err == nil {
			return source, nil
		}
		p.fail(source, err)
		if refusedForLong(err, another, attempts) {
			remember(key, err)
		}
		if !fallsThrough(ctx, err, i == 0 && !p.listed) {
			break
		}
	}
	return "", p.failed()
}

// listedOnDaemon returns the first entry of a listed pull that the daemon
// already has, so that no registry is asked for an image already there
// under a later entry's name.
func (p *sharedPull) listedOnDaemon(ctx context.Context, docker dockerclient.Client) (string, bool) {
	if !p.listed {
		return "", false
	}
	for _, source := range p.sources {
		if onDaemon(ctx, docker, source) {
			return source, true
		}
	}
	return "", false
}

// onDaemon reports whether the daemon has the image ref names.
func onDaemon(ctx context.Context, docker dockerclient.Client, ref string) bool {
	_, err := docker.ImageInspect(ctx, ref)
	return err == nil
}

// refusedForLong reports whether to remember a rate limit's refusal: when
// another source remains, or when the limit refused at least as many
// attempts as a source with another after it would make. A pull that its
// callers or a short timeout cut off sooner is not remembered, so the next
// pull asks again.
func refusedForLong(err error, another bool, attempts int) bool {
	if !errors.Is(err, dockerclient.ErrRateLimited) {
		return false
	}
	return another || attempts >= shortAttempts
}

// fallsThrough reports whether a failure at one source sends the pull to the
// next. It does not when the daemon cannot be reached or the pull's time is
// up, since no source can help then. Nor does it when the image's own
// registry refuses the image for good, such as a missing or private one,
// since the mirrors only copy that registry.
func fallsThrough(ctx context.Context, err error, ownRegistry bool) bool {
	switch {
	case ctx.Err() != nil, errors.Is(err, dockerclient.ErrConnectionFailed):
		return false
	case errors.Is(err, dockerclient.ErrRateLimited), temporary(err):
		return true
	}
	return !ownRegistry
}

// The daemon already retries a failed request a few times within a second
// or two. These waits are longer. Each is random, up to a ceiling that
// doubles from firstPullWait, so that many processes do not retry at the same
// moment. At a source with another after it, a pull gives up after
// shortAttempts, or shortTime if slow attempts use it up first, so that a
// registry that is down does not keep it from the next one. At the last source it keeps trying until the
// next wait would pass the pull timeout, to outlast a rate limit that takes
// minutes to clear, such as ECR Public's limit for clients that are not
// logged in.
const (
	shortAttempts = 6
	shortTime     = time.Minute
	firstPullWait = 2 * time.Second
	shortMaxWait  = 30 * time.Second
	lastMaxWait   = 2 * time.Minute
)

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

// pullWithRetries pulls image, trying again after a temporary failure, and
// returns how many attempts it made. With another, a rate limit's refusal is
// returned at once, so the caller can try the next source. When ctx ends
// during a wait, the error matches both the context's error and the last
// attempt's failure.
func (p *sharedPull) pullWithRetries(ctx context.Context, docker dockerclient.Client, image string, another bool) (int, error) {
	r := newRetries(ctx, another)
	for {
		err := docker.ImagePull(ctx, image)
		if err != nil {
			pulls.Lock()
			p.last = err
			pulls.Unlock()
		}
		if !worthRetrying(err, another) {
			return r.attempts, err
		}
		d, more := r.next()
		if !more && !r.untilDeadline {
			return r.attempts, err
		}
		if waitErr := p.pause(ctx, d); waitErr != nil {
			return r.attempts, withCause(waitErr, err)
		}
		if !more {
			return r.attempts, withCause(errFinalWait, err)
		}
		r.attempts++
	}
}

// worthRetrying reports whether to try a failed pull again where it failed.
func worthRetrying(err error, another bool) bool {
	if another && errors.Is(err, dockerclient.ErrRateLimited) {
		return false
	}
	return temporary(err)
}

// errFinalWait ends a pull whose final wait at the last source ended a
// moment before the pull timeout's deadline passed. The pull timed out all
// the same.
var errFinalWait = fmt.Errorf("the pull timeout ended during the final wait: %w", context.DeadlineExceeded)

// retries chooses the wait before each attempt at one source, and when to
// stop. attempts counts the attempts made.
type retries struct {
	attempts int
	ceiling  time.Duration
	max      time.Duration
	// untilDeadline is set for the last source, which stops at the pull
	// timeout's deadline rather than after shortAttempts.
	untilDeadline bool
	start         time.Time
	deadline      time.Time
	waited        time.Duration
}

// newRetries returns the schedule for a source. A pull always has a
// deadline. If ctx has none, the last source keeps the short schedule.
func newRetries(ctx context.Context, another bool) *retries {
	r := &retries{attempts: 1, ceiling: firstPullWait, max: shortMaxWait, start: time.Now()}
	if deadline, ok := ctx.Deadline(); ok && !another {
		r.untilDeadline, r.max, r.deadline = true, lastMaxWait, deadline
	}
	return r
}

// next returns the wait before the next attempt, and false if no attempt
// should follow it. At the last source, the final wait runs into the pull
// timeout, so the pull ends as a timeout that names the last failure.
func (r *retries) next() (time.Duration, bool) {
	d := rand.N(r.ceiling)
	r.ceiling = min(r.ceiling*2, r.max)
	// Time passes during the waits and the pulls, but a test's waits return
	// at once, so whichever has taken longer counts.
	spent := max(time.Since(r.start), r.waited)
	r.waited += d
	if !r.untilDeadline {
		return d, r.attempts < shortAttempts && spent+d < shortTime
	}
	return d, r.start.Add(spent + d).Before(r.deadline)
}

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
