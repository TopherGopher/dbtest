package dockerclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
)

// Every error any implementation returns is one of these sentinels or wraps
// one, so callers branch with errors.Is and never parse a message. The
// concrete types below carry the details and a suggested fix.
var (
	// ErrNotFound is matched by any 404 from the daemon: an unknown
	// container, image, exec instance or path.
	ErrNotFound = errors.New("not found")
	// ErrConflict is matched by any 409: a container name already in use, or
	// an operation already in progress on the same object.
	ErrConflict = errors.New("conflict")
	// ErrUnauthorized is matched by 401 and 403, for example a pull from a
	// registry that needs credentials, or a request a socket proxy refused.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrConnectionFailed is matched when the daemon could not be reached or
	// would not complete a TLS handshake, for example a missing socket,
	// permission denied, a refused or timed-out connection, a host name that
	// does not resolve, or a certificate either side rejects.
	ErrConnectionFailed = errors.New("cannot connect to the docker daemon")
	// ErrInvalidArgument is matched by every client-side validation failure:
	// a bad host string, image reference, id, port or option.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrAPIVersion is matched when the daemon's API window and the client's
	// do not overlap, or a feature needs a newer API than was negotiated.
	ErrAPIVersion = errors.New("unsupported docker API version")
	// ErrDaemonResponse is matched when the daemon's answer could not be
	// used, such as an unexpected status or a body that does not decode, or
	// when a request that reached the daemon broke off partway.
	ErrDaemonResponse = errors.New("unexpected response from the docker daemon")
	// ErrStream is matched when a stream, such as an exec's output or a
	// container's log, is malformed or the daemon reported an error inside it.
	ErrStream = errors.New("stream failed")
	// ErrPull is matched when the daemon reports a failure inside an image
	// pull progress stream.
	ErrPull = errors.New("image pull failed")
	// ErrRateLimited is matched when a registry refused a pull because too
	// many came from this address or account. Docker Hub limits anonymous
	// pulls this way.
	ErrRateLimited = errors.New("the registry's pull rate limit was reached")
	// ErrExecUnfinished is matched when an exec process is still reported
	// running well after its output stream closed.
	ErrExecUnfinished = errors.New("exec process did not finish")
)

// Predeclared errors for the cases whose message never varies, so callers
// can compare them directly as well as with errors.Is.
var (
	// ErrNoCommand is returned by Exec and ExecCreate when no program is
	// given.
	ErrNoCommand = InvalidArgument("command", "", "no program was given",
		`Pass the program and its arguments, for example Exec(ctx, containerID, "mongosh", "--quiet", "--eval", "1")`)
	// ErrNoFiles is returned by CopyToContainer when the file list is empty.
	ErrNoFiles = InvalidArgument("files", "", "no files were given",
		"Pass at least one File with a relative Name and its Content")
	// ErrEmptyHost is returned when the docker host string is empty.
	ErrEmptyHost = InvalidArgument("docker host", "", "the value is empty",
		"Set DOCKER_HOST to unix:///var/run/docker.sock or tcp://host:2375, or pass the client's WithHost option")
)

// InvalidArgumentError describes a value the client refused to send to the
// daemon. It matches ErrInvalidArgument.
type InvalidArgumentError struct {
	// Argument names what was wrong: "image reference", "container id",
	// "PortBindings[27017/tcp]".
	Argument string
	// Value is the offending value, when there is one worth showing.
	Value string
	// Problem says what is wrong with it.
	Problem string
	// Fix says what the caller should do instead.
	Fix string
}

// InvalidArgument builds an InvalidArgumentError. Implementations use it so
// that a rejected value reads the same whichever client produced it.
func InvalidArgument(argument, value, problem, fix string) *InvalidArgumentError {
	return &InvalidArgumentError{Argument: argument, Value: value, Problem: problem, Fix: fix}
}

func (e *InvalidArgumentError) Error() string {
	var b strings.Builder
	b.WriteString("docker: invalid ")
	b.WriteString(e.Argument)
	if e.Value != "" {
		fmt.Fprintf(&b, " %q", e.Value)
	}
	if e.Problem != "" {
		b.WriteString(": ")
		b.WriteString(e.Problem)
	}
	if e.Fix != "" {
		b.WriteString(". ")
		b.WriteString(e.Fix)
	}
	return b.String()
}

// Is reports ErrInvalidArgument for every InvalidArgumentError.
func (e *InvalidArgumentError) Is(target error) bool { return target == ErrInvalidArgument }

// StatusError is returned for any non-2xx daemon response. It matches
// ErrNotFound, ErrConflict or ErrUnauthorized according to the status code,
// and ErrRateLimited for a 429 or a message that names a registry's rate
// limit.
type StatusError struct {
	StatusCode int
	// Message is the daemon's own message for the failure.
	Message string
	Method  string
	Path    string
	// FromProxy is true when a proxy in front of the daemon refused the
	// request, not the daemon itself, for example a socket proxy that does
	// not allow the endpoint. Message then holds the proxy's body, or a
	// placeholder when it sent none. It is only set for a 403 that does not
	// carry the daemon's JSON error, so a proxy that answers in that format
	// goes undetected.
	FromProxy bool
}

func (e *StatusError) Error() string {
	if e.FromProxy {
		return fmt.Sprintf("docker: a proxy in front of the docker daemon refused %s %s with status %d. %s", e.Method, e.Path, e.StatusCode, e.Hint())
	}
	msg := fmt.Sprintf("docker: the docker daemon rejected %s %s with status %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
	if hint := e.Hint(); hint != "" {
		msg += ". " + hint
	}
	return msg
}

// Hint suggests what to do about the status code. Error includes it.
func (e *StatusError) Hint() string {
	if e.FromProxy {
		return proxyHint(e.Method, e.Path)
	}
	if e.Is(ErrRateLimited) {
		return rateLimitHint
	}
	if hint := e.requestHint(); hint != "" {
		return hint
	}
	switch e.StatusCode {
	case http.StatusBadRequest:
		return "The daemon considered the request malformed; the message names the field to fix"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "Credentials were refused; log in with `docker login`, or use an image from a public registry"
	case http.StatusNotFound:
		return "Check the id, name or image tag; the object may have been removed already, or the image was never pulled"
	case http.StatusConflict:
		return "Another operation on this object is in progress or its name is taken; retry shortly, pick another name, or remove with Force"
	case http.StatusInternalServerError:
		return "The daemon, or a registry it asked, failed; retry, and if it persists check the daemon's logs (journalctl -u docker, or Docker Desktop's Troubleshoot view)"
	case http.StatusServiceUnavailable:
		return "The daemon is not ready yet; wait a moment and retry"
	}
	return ""
}

// requestHint is the advice for a status that has one likely cause on this
// request, where the status code's own advice names causes that cannot
// apply, or "" if there is none.
func (e *StatusError) requestHint() string {
	switch {
	case e.StatusCode == http.StatusNotFound && e.Path == "/images/create":
		return "The registry has no such image or tag; check the image's name and the tags its registry lists, " +
			"which Docker Hub shows at hub.docker.com/_/<name> for an official image such as postgres or mongo"
	case e.StatusCode == http.StatusConflict && e.Path == "/containers/create":
		return "A container already has this name, perhaps one a killed test left behind; " +
			"remove it with `docker rm -f <name>`, or pick another name"
	}
	return ""
}

// Is lets errors.Is match the sentinel for this status code.
func (e *StatusError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrConflict:
		return e.StatusCode == http.StatusConflict
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden
	case ErrRateLimited:
		return e.StatusCode == http.StatusTooManyRequests || rateLimited(e.Message)
	}
	return false
}

// rateLimitHint is what to do about a registry's rate limit.
const rateLimitHint = "The registry's pull rate limit was reached; wait for it to reset, or log in with `docker login` for a higher limit"

// rateLimited reports whether a daemon's message is a registry's rate limit.
// Only the text tells: the daemon reports the registry's 429 as a 500 or
// inside the pull's stream, and the registry's own code does not survive.
func rateLimited(msg string) bool {
	msg = strings.ToLower(msg)
	// "data limit exceeded" is how Amazon ECR Public refuses an anonymous
	// pull once a source address has used its allowance.
	for _, mark := range []string{"429 too many requests", "toomanyrequests", "pull rate limit", "data limit exceeded"} {
		if strings.Contains(msg, mark) {
			return true
		}
	}
	return false
}

// proxyHint says which settings of a socket proxy allow the request.
func proxyHint(method, path string) string {
	settings := proxySettings(method, path)
	if len(settings) == 0 {
		return "Allow the request in the proxy's configuration"
	}
	return "If it is a socket proxy such as tecnativa/docker-socket-proxy, allow the request by setting " +
		strings.Join(settings, "=1 and ") + "=1 in the proxy container's environment"
}

// proxySettings names the settings of a socket proxy such as
// tecnativa/docker-socket-proxy that allow a request. Such a proxy allows
// each part of the API with a setting named for the first segment of its
// path, and every method but GET and HEAD with POST.
func proxySettings(method, path string) []string {
	var settings []string
	if section := proxySection(path); section != "" {
		settings = append(settings, section)
	}
	if method != http.MethodGet && method != http.MethodHead {
		settings = append(settings, "POST")
	}
	return settings
}

// proxySection names the setting for the part of the API a path is in: its
// first segment after any API version, in capitals, without the leading
// underscore of /_ping. It returns "" when that segment is not a setting
// name.
func proxySection(path string) string {
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(segments) > 1 && isAPIVersionSegment(segments[0]) {
		segments = segments[1:]
	}
	name := strings.ToUpper(strings.TrimPrefix(segments[0], "_"))
	if !isSettingName(name) {
		return ""
	}
	return name
}

// isAPIVersionSegment reports whether a path segment is an API version
// prefix such as v1.44.
func isAPIVersionSegment(s string) bool {
	rest, ok := strings.CutPrefix(s, "v")
	major, _ := splitAPIVersion(rest)
	return ok && major >= 0
}

// isSettingName reports whether s is made only of capitals, digits and
// underscores, as an environment variable's name is.
func isSettingName(s string) bool {
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return s != ""
}

// IsNotFound reports whether err is a 404 from the daemon. It is the check
// callers make most often, usually to pull an image and retry.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// ResponseError is returned when a reply could not be used, such as an
// unexpected status or a body that does not decode, or when a request that
// reached the daemon broke off partway. It matches ErrDaemonResponse.
type ResponseError struct {
	Method string
	Path   string
	// Problem says what went wrong with the request or its response.
	Problem string
	// Fix says what to do about it.
	Fix string
	Err error
}

// DecodeError reports that a daemon response could not be decoded.
func DecodeError(method, path string, err error) *ResponseError {
	return &ResponseError{Method: method, Path: path, Problem: "could not decode the daemon's response", Err: err, Fix: apiVersionFix}
}

// RequestFailed reports a request to host that failed after its connection
// was made, such as an upload whose connection the daemon closed. It matches
// ErrDaemonResponse, not ErrConnectionFailed, because something answered at
// host.
func RequestFailed(method, path, host string, err error) *ResponseError {
	return &ResponseError{Method: method, Path: path, Problem: "the request to " + host + " failed after connecting", Err: err,
		Fix: "Unless the cause is in what was sent, check that the daemon is still running (`docker info`) and retry; its logs may say why (journalctl -u docker, or Docker Desktop's Troubleshoot view)"}
}

// UnexpectedStatus reports a success status the endpoint does not document.
func UnexpectedStatus(method, path string, code int) *ResponseError {
	return &ResponseError{Method: method, Path: path, Problem: fmt.Sprintf("unexpected status %d", code), Fix: apiVersionFix}
}

func (e *ResponseError) Error() string {
	msg := fmt.Sprintf("docker: %s %s: %s", e.Method, e.Path, e.Problem)
	if e.Err != nil {
		msg += ": " + withoutRequestURL(e.Err)
	}
	if e.Fix != "" {
		msg += ". " + e.Fix
	}
	return msg
}

// withoutRequestURL is err's message without the *url.Error that net/http
// wraps around a transport failure, whose request URL is a placeholder for
// a socket and repeats what the message already says.
func withoutRequestURL(err error) string {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err.Error()
	}
	return err.Error()
}

// apiVersionFix is what to do about a response the client cannot read.
const apiVersionFix = "This usually means the daemon speaks a different API version than negotiated; check `docker version` and any DOCKER_API_VERSION pin"

func (e *ResponseError) Unwrap() error        { return e.Err }
func (e *ResponseError) Is(target error) bool { return target == ErrDaemonResponse }

// ConnectionError describes a failure to reach the daemon at all. It matches
// ErrConnectionFailed.
type ConnectionError struct {
	Host string
	// Problem says what went wrong at the transport level.
	Problem string
	// Fix says what the caller should check.
	Fix string
	Err error
}

// ConnectionFailed builds a ConnectionError.
func ConnectionFailed(host, problem, fix string, cause error) *ConnectionError {
	return &ConnectionError{Host: host, Problem: problem, Fix: fix, Err: cause}
}

func (e *ConnectionError) Error() string {
	msg := fmt.Sprintf("docker: cannot connect to the docker daemon at %s: %s", e.Host, e.Problem)
	if e.Fix != "" {
		msg += ". " + e.Fix
	}
	return msg
}

func (e *ConnectionError) Unwrap() error        { return e.Err }
func (e *ConnectionError) Is(target error) bool { return target == ErrConnectionFailed }

// WrapConnectionError turns a dial or round-trip failure into a
// ConnectionError whose message says what to do about it, following the
// docker CLI's wording. Context errors are returned untouched so callers can
// compare them directly, and an error that is not a connection problem is
// returned unchanged. A StatusError is the daemon's answer, so it too is
// returned unchanged, unless it is the answer Go's HTTP server gives to plain
// HTTP on its TLS port. Every implementation routes transport failures and
// daemon answers through this, so the guidance is the same whichever client
// is in use.
func WrapConnectionError(host string, err error) error {
	if err == nil || isContextError(err) {
		return err
	}
	if sentPlainHTTPToTLS(host, err) {
		return ConnectionFailed(host, "it accepts only TLS, but the request was sent as plain HTTP", tlsFix, err)
	}
	if errors.Is(err, http.ErrSchemeMismatch) {
		return ConnectionFailed(host, "it does not use TLS, but the request was sent over TLS",
			"Unset DOCKER_TLS_VERIFY or remove the docker context's TLS files, and address the daemon as tcp:// rather than https://, or use its TLS port (usually 2376)", err)
	}
	if errors.As(err, new(*StatusError)) {
		return err
	}
	return wrapTransportError(host, err)
}

// tlsFix is what to do when the daemon expects TLS and the client did not
// use it.
const tlsFix = "Turn TLS on: set DOCKER_TLS_VERIFY=1, and put the daemon's ca.pem, with cert.pem and key.pem if it wants a client certificate, " +
	"in DOCKER_CERT_PATH or ~/.docker. Or use a docker context that has those files"

// goTLSAnswer is the body Go's HTTP server, which the Docker daemon and
// Podman are built on, sends with status 400 to plain HTTP on its TLS port.
const goTLSAnswer = "Client sent an HTTP request to an HTTPS server."

// sentPlainHTTPToTLS reports whether err shows that plain HTTP reached a
// port that speaks only TLS: Go's 400 to a request sent to a plain tcp://
// address, or a TLS record read back where an HTTP response should be.
func sentPlainHTTPToTLS(host string, err error) bool {
	var status *StatusError
	if errors.As(err, &status) {
		return isGoTLSAnswer(status) && plainTCP(host)
	}
	return tlsRecordAsHTTP(err.Error())
}

// isGoTLSAnswer reports whether a status is Go's answer to plain HTTP on a
// TLS port. Only the body tells: the answer carries no headers.
func isGoTLSAnswer(e *StatusError) bool {
	return e.StatusCode == http.StatusBadRequest && e.Message == goTLSAnswer
}

// plainTCP reports whether host is a TCP address reached without TLS by
// default.
func plainTCP(host string) bool {
	host = strings.ToLower(host)
	return strings.HasPrefix(host, "tcp://") || strings.HasPrefix(host, "http://")
}

// tlsRecordAsHTTP reports whether msg is net/http's complaint about a
// response that starts with a TLS alert (0x15) or handshake (0x16) record.
// Over TLS those bytes are never seen, so the client must have sent plain
// HTTP.
func tlsRecordAsHTTP(msg string) bool {
	return strings.Contains(msg, `malformed HTTP response "\x15\x03`) ||
		strings.Contains(msg, `malformed HTTP response "\x16\x03`)
}

// isContextError reports whether err is the caller's own cancellation or
// deadline.
func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// wrapTransportError is WrapConnectionError for a failure in the transport.
func wrapTransportError(host string, err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return ConnectionFailed(host, "permission denied",
			"Add your user to the docker group (sudo usermod -aG docker $USER, then log in again), or point DOCKER_HOST at a socket you can access", err)
	case errors.Is(err, fs.ErrNotExist):
		return ConnectionFailed(host, "the socket does not exist",
			"Start the docker daemon (or Docker Desktop, Colima, Podman with its docker socket), or set DOCKER_HOST to where it listens", err)
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return ConnectionFailed(host, "the daemon's certificate is not trusted ("+certErr.Error()+")",
			"Check that ca.pem holds the CA certificate that signed the daemon's certificate, and that the daemon's certificate names the host it was reached at and has not expired. "+
				"The ca.pem used is the one in the docker context's TLS files, if the context has them, else the one in DOCKER_CERT_PATH (by default ~/.docker). "+
				"The certificate is verified even when the context sets SkipTLSVerify", err)
	}
	if refusedHandshake(err) {
		return ConnectionFailed(host, "the daemon refused the TLS handshake ("+RootCause(err).Error()+")",
			"The daemon probably wants a client certificate signed by a CA it trusts: put cert.pem and key.pem beside ca.pem, in DOCKER_CERT_PATH or in the docker context's TLS files", err)
	}
	msg := err.Error()
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return ConnectionFailed(host, "the host name does not resolve ("+dnsErr.Error()+")",
			"Check the host name in DOCKER_HOST, or in the docker context's endpoint (`docker context inspect`)", err)
	}
	// Match the concrete conditions, never the net.Error interface.
	// http.Client.Do wraps everything it returns in *url.Error, and
	// *url.Error satisfies net.Error, so an interface check classifies every
	// transport failure as an unreachable daemon. A tar writer failing
	// halfway through an upload would be reported as "start the docker
	// daemon", which is both wrong and unhelpful.
	if isConnectionProblem(err) || strings.Contains(msg, "connection refused") {
		return ConnectionFailed(host, RootCause(err).Error(),
			"Is the docker daemon running? Start it, or set DOCKER_HOST to a daemon that is", err)
	}
	return err
}

// refusedHandshake reports whether the daemon sent a TLS alert, which
// crypto/tls reports as a "remote error". Over TLS 1.3 a refused client
// certificate arrives this way after the handshake seemed to succeed.
func refusedHandshake(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "remote error"
}

// isConnectionProblem reports whether err is a genuine failure to reach the
// daemon, rather than any error that happened to travel through the
// transport. A write or read that fails on an open connection, with a broken
// pipe or a reset, happened after the daemon was reached, so of the network
// operations only opening the connection counts. A timeout counts wherever
// it happened.
func isConnectionProblem(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) && (opErr.Op == "dial" || opErr.Op == "proxyconnect") {
		return true
	}
	for _, target := range []error{
		syscall.ECONNREFUSED, syscall.ECONNABORTED,
		syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ENETDOWN,
		syscall.ETIMEDOUT,
		os.ErrDeadlineExceeded,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	// A timeout is a connection problem whatever produced it, but ask the
	// error rather than assuming: *url.Error delegates Timeout to whatever
	// it wraps, so a non-network cause answers false here.
	var nErr net.Error
	return errors.As(err, &nErr) && nErr.Timeout()
}

// RootCause unwraps err all the way down. Transport errors arrive wrapped in
// url.Error, whose message repeats a placeholder request URL that means
// nothing to the reader.
func RootCause(err error) error {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err
		}
		err = u
	}
}

// APIVersionError describes a version mismatch with the daemon. It matches
// ErrAPIVersion.
type APIVersionError struct {
	// Product is the daemon's own description of itself, for example
	// "Docker Engine - Community" or "Podman Engine 5.7.1". When set, the
	// message names it instead of "the docker daemon", because telling
	// someone running Podman to upgrade docker sends them nowhere.
	Product string
	// ServerMin and ServerMax are the daemon's window, when known.
	ServerMin, ServerMax string
	// ClientMax is the newest version the client can speak.
	ClientMax string
	// ClientMin is the oldest version the client can speak.
	ClientMin string
	// Feature and Required are set when one feature, rather than the client
	// as a whole, needs a newer API than Negotiated.
	Feature, Required, Negotiated string
}

func (e *APIVersionError) Error() string {
	// The subject names the daemon as specifically as we can. The fix
	// clause then refers back to it, rather than repeating the name.
	daemon, upgrade := "the docker daemon", "the docker daemon"
	if e.Product != "" {
		daemon, upgrade = e.Product, "the daemon"
	}
	if e.Feature != "" {
		// Here the sentence already ends with what to upgrade, so an
		// unidentified daemon is just "the daemon" rather than repeating.
		subject := "the daemon"
		if e.Product != "" {
			subject = e.Product
		}
		return fmt.Sprintf("docker: %s requires docker API %s or newer but %s negotiated %s. Upgrade %s, or drop the %s option",
			e.Feature, e.Required, subject, e.Negotiated, upgrade, e.Feature)
	}
	if e.ServerMin != "" && e.ClientMax != "" && compareAPIVersions(e.ServerMin, e.ClientMax) > 0 {
		return fmt.Sprintf("docker: %s requires API %s or newer but this client supports at most %s. Upgrade dbtest, or set DOCKER_API_VERSION to a version the daemon accepts if you know it works",
			daemon, e.ServerMin, e.ClientMax)
	}
	return fmt.Sprintf("docker: %s only supports API %s or older but this client needs at least %s. Upgrade %s",
		daemon, e.ServerMax, e.ClientMin, upgrade)
}

func (e *APIVersionError) Is(target error) bool { return target == ErrAPIVersion }

// compareAPIVersions compares two "major.minor" strings numerically, so that
// 1.9 sorts below 1.44. A malformed string sorts lowest.
func compareAPIVersions(a, b string) int {
	am, an := splitAPIVersion(a)
	bm, bn := splitAPIVersion(b)
	switch {
	case am != bm:
		if am < bm {
			return -1
		}
		return 1
	case an != bn:
		if an < bn {
			return -1
		}
		return 1
	}
	return 0
}

func splitAPIVersion(v string) (major, minor int) {
	before, after, ok := strings.Cut(v, ".")
	if !ok {
		return -1, -1
	}
	major, err1 := atoi(before)
	minor, err2 := atoi(after)
	if !err1 || !err2 {
		return -1, -1
	}
	return major, minor
}

// atoi parses a non-negative decimal number, reporting whether it was valid.
func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

// StreamError describes a malformed stream, such as an exec's output or a
// container's log, or an error the daemon sent inside one. It matches ErrStream.
type StreamError struct {
	Problem string
	Err     error
}

func (e *StreamError) Error() string {
	msg := "docker: " + e.Problem
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *StreamError) Unwrap() error        { return e.Err }
func (e *StreamError) Is(target error) bool { return target == ErrStream }

// PullError is a failure the daemon reported inside a pull progress stream.
// It matches ErrPull. The HTTP status is 200 in this case, so the error only
// exists because the stream was read to the end.
type PullError struct {
	Ref     string
	Message string
	Err     error
}

func (e *PullError) Error() string {
	msg := fmt.Sprintf("docker: pulling %s failed: %s", e.Ref, e.Message)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	if rateLimited(e.Message) {
		return msg + ". " + rateLimitHint
	}
	return msg + ". Check the image name and tag exist on the registry and that this host can reach it"
}

func (e *PullError) Unwrap() error { return e.Err }

// Is matches ErrPull, and ErrRateLimited when the registry refused the pull
// for its rate limit.
func (e *PullError) Is(target error) bool {
	return target == ErrPull || (target == ErrRateLimited && rateLimited(e.Message))
}
