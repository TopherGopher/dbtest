package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/internal/pull"
)

// Environment variables that configure a whole suite without editing code.
// An option overrides each one; each one overrides the default.
const (
	// EnvImage is the image to run, in any shape WithImage accepts. It is
	// read only when no option names an image.
	EnvImage = "DBTEST_POSTGRES_IMAGE"
	// EnvImages names where to pull the image from: the same image under
	// several names, comma-separated, tried in order. Nothing else is tried,
	// not even a mirror or a copy on ghcr.io. It is read only when no option
	// names an image, and cannot be set with EnvImage.
	EnvImages = "DBTEST_POSTGRES_IMAGES"
	// EnvStartTimeout is how long to wait for the server, as a Go duration:
	// "90s".
	EnvStartTimeout = "DBTEST_POSTGRES_START_TIMEOUT"
	// EnvHostIP is the address containers are reachable at; see WithHostIP.
	EnvHostIP = "DBTEST_HOST_IP"
	// EnvPullTimeout is how long a pull of a missing image may take, as a Go
	// duration: "25m". The mongod package reads it too. A longer one needs a
	// go test -timeout above it.
	EnvPullTimeout = "DBTEST_PULL_TIMEOUT"
)

const (
	// DefaultImage is the image a start runs when none is named.
	DefaultImage = officialRepository + ":18"
	// DefaultStartTimeout is how long a start waits for the server.
	DefaultStartTimeout = 60 * time.Second
	// DefaultPullTimeout is how long a pull of a missing image may take.
	DefaultPullTimeout = 9 * time.Minute

	// username and database are the superuser and the database the image
	// creates.
	username = "postgres"
	database = "postgres"
	// serverPort is the port the server listens on inside the container.
	serverPort = "5432/tcp"
	// namePrefix and nameRandomBytes shape a generated container name.
	namePrefix      = "dbtest-postgres-"
	nameRandomBytes = 4
	// passwordRandomBytes sizes a generated password.
	passwordRandomBytes = 16
)

// Options says how StartWithOptions runs a container. Begin with
// DefaultOptions and chain the With methods. Each returns a changed copy, so
// a base shared between tests is never altered by one of them:
//
//	base := postgres.DefaultOptions().WithImage("17")
//	c, err := postgres.StartWithOptions(ctx, base.WithLabel("team", "orders"))
//
// The zero value is the same as DefaultOptions.
type Options struct {
	// imageName and version are the parts of the image the caller named, so
	// that the two combine in either order. registries is where WithVersion
	// says to pull from.
	imageName    string
	version      string
	registries   []string
	port         int
	name         string
	hostIP       string
	startTimeout time.Duration
	pullTimeout  time.Duration
	pullInOrder  bool
	labels       map[string]string
	logger       dockerclient.Logger
	docker       dockerclient.Client
	// pullNotice, if set, is told the image when a start begins a pull. Run
	// sets it to write to the test's log when the caller set no logger.
	pullNotice func(image string)
	// findNetwork replaces hostaddr.FindSharedNetwork, and networkPort the
	// port dialled on a shared network, for a test that describes a start
	// made inside a container.
	findNetwork func(context.Context, dockerclient.Client) (string, error)
	networkPort int
	// err is the first value a With method could not accept. A With method
	// has nowhere to return an error, so StartWithOptions reports it.
	err error
}

// DefaultOptions returns the options Start uses: the default image, a host
// port the daemon chooses, and a one-minute wait.
func DefaultOptions() Options { return Options{} }

// WithImage sets the image from a reference, changing only the parts it
// names. A lone version, one that starts with a digit, is the version. A name
// is used as written, so one named with no version means "latest". A version
// named in any call stays until another is named, so the image and the
// version may be given in either order:
//
//	"17"                       the version, of the official image if no name is given
//	"postgres:17-alpine"       the name and the version
//	"pgvector/pgvector"        the name, at the version if one was named
//
// Only images built on the official one work, such as PostGIS and pgvector,
// because the start sets the password through that image's
// POSTGRES_PASSWORD variable. Other images, such as Bitnami's, exit at start.
func (o Options) WithImage(ref string) Options {
	if _, err := parseImage("WithImage", ref); err != nil {
		return o.refused(err)
	}
	name, version := splitImage(strings.TrimSpace(ref))
	if name != "" {
		o.imageName = name
	}
	if version != "" {
		o.version = version
	}
	return o
}

// WithVersion sets the version, a tag such as "17" or "pg17", or a digest such
// as "sha256:" followed by 64 hex digits, and optionally the registries to
// pull from. A mistake surfaces at [Start], as with the other options.
//
// With no registries a pull asks the registries WithImage does. With some it
// asks exactly those, in the order given, in every round, and nothing else. A
// round asks each registry once, and a pull repeats rounds until one provides
// the image. This is the option form of [EnvImages].
//
// A registry is a host and an optional path, such as
// "ghcr.io/tophergopher/dbtest". The image's Docker Hub path is added after
// it, then the version. So the default image at "17" is
// "docker.io/library/postgres:17" under "docker.io" and
// "ghcr.io/tophergopher/dbtest/library/postgres:17" under that registry.
// The image must be one the registry holds. Registries are refused for an
// image that names a registry of its own.
//
// Like WithImage it changes the version and leaves the image as it was, in
// either order. A later call replaces both the version and the registries.
// Unlike in the mongod package, a version means the environment's image,
// [EnvImage], is not read: with no image named, the official one runs.
func (o Options) WithVersion(version string, registries ...string) Options {
	if err := checkVersion(version); err != nil {
		return o.refused(err)
	}
	if err := checkRegistries(registries); err != nil {
		return o.refused(err)
	}
	o.version, o.registries = version, slices.Clone(registries)
	return o
}

// WithPort publishes the server on a fixed host port. Prefer the default,
// where the daemon chooses: another process can take a port you found free
// before the container binds it.
func (o Options) WithPort(port int) Options {
	o.port = port
	return o
}

// WithName names the container instead of generating a name.
func (o Options) WithName(name string) Options {
	o.name = name
	return o
}

// WithHostIP states the address or hostname containers are reachable at, for
// a network the detection gets wrong. Setting it always publishes the port.
// Without it the first of these that applies is used:
//
//   - the DBTEST_HOST_IP environment variable;
//   - the server's address on the network of this process's container,
//     when that container is on the same daemon and WithPort is not set,
//     with nothing published;
//   - the daemon's own host, when the daemon is remote (tcp, http, https, ssh);
//   - loopback, when this process shares the daemon host's network;
//   - the default gateway, when this process is in a container not on the
//     host network, because the port is published on the host outside it.
func (o Options) WithHostIP(host string) Options {
	if host == "" {
		return o.refused(ErrEmptyHostIP)
	}
	o.hostIP = host
	return o
}

// WithStartTimeout sets how long a start waits for the server. Zero means
// [EnvStartTimeout], or [DefaultStartTimeout] if that is unset. A pull of a
// missing image is not counted: the wait begins again once the image is
// there.
func (o Options) WithStartTimeout(d time.Duration) Options {
	o.startTimeout = d
	return o
}

// WithPullTimeout sets how long a pull of a missing image may take, by a
// start or by PullImage. Zero means [EnvPullTimeout], or [DefaultPullTimeout]
// if that is unset.
func (o Options) WithPullTimeout(d time.Duration) Options {
	o.pullTimeout = d
	return o
}

// WithPullInOrder makes a pull of a missing image ask its registries in a
// fixed order every round: the registry the image names first, then Docker
// Hub, its mirror and ghcr.io. By default each round takes a new random
// order. A call that joins a pull another call started uses that call's
// order.
func (o Options) WithPullInOrder() Options {
	o.pullInOrder = true
	return o
}

// WithLabel adds a label to the container.
func (o Options) WithLabel(key, value string) Options {
	labels := make(map[string]string, len(o.labels)+1)
	maps.Copy(labels, o.labels)
	labels[key] = value
	o.labels = labels
	return o
}

// WithLogger sends what a start does to a logger. *slog.Logger works, and
// nil leaves the logger as it was.
func (o Options) WithLogger(l dockerclient.Logger) Options {
	if l != nil {
		o.logger = l
	}
	return o
}

// WithDocker uses a specific Docker client, such as a double from dockermock.
func (o Options) WithDocker(client dockerclient.Client) Options {
	o.docker = client
	return o
}

// refused remembers the first value a With method could not accept.
func (o Options) refused(err error) Options {
	if o.err == nil {
		o.err = err
	}
	return o
}

// config is a set of options made ready for a start: the defaults and the
// environment filled in, and the result checked.
type config struct {
	Options
	// generatedName says the container's name was made up here, so no
	// other container can have it.
	generatedName bool
	// password is the superuser's, generated for each start.
	password string
	// hostSource says what decided the address to dial, for the error a
	// start that runs out of time returns. A start sets it.
	hostSource string
	// image is the image to run, as the options and the environment left it.
	image string
	// sources is every name a pull tries, in order, when EnvImages or
	// WithVersion's registries gave them, and sourcesBy says which.
	sources   []string
	sourcesBy string
}

// newConfig fills in what the options left open, from the environment and
// then the defaults, and checks the result. It contacts nothing.
func newConfig(opts Options) (config, error) {
	if opts.err != nil {
		return config{}, opts.err
	}
	c := config{Options: opts, password: randomHex(passwordRandomBytes)}
	if c.name == "" {
		c.name, c.generatedName = namePrefix+randomHex(nameRandomBytes), true
	}
	if c.logger == nil {
		c.logger = dockerclient.NopLogger()
	}
	var err error
	if c.image, c.sources, err = resolveImages(c.Options); err != nil {
		return config{}, err
	}
	if len(c.sources) > 0 {
		c.sourcesBy = EnvImages
	}
	if len(c.registries) > 0 {
		if c.image, c.sources, err = fromRegistries(c.imageName, c.version, c.registries); err != nil {
			return config{}, err
		}
		c.sourcesBy = "WithVersion"
	}
	if c.startTimeout, err = resolveStartTimeout(c.startTimeout); err != nil {
		return config{}, err
	}
	if c.pullTimeout, err = resolveDuration(c.pullTimeout, EnvPullTimeout, DefaultPullTimeout); err != nil {
		return config{}, err
	}
	return c, c.validate()
}

// resolveImages is resolveImage, unless no option names an image and
// [EnvImages] is set. Then the image is its first entry, and sources lists
// every entry for a pull to try.
func resolveImages(opts Options) (string, []string, error) {
	listed := os.Getenv(EnvImages)
	if opts.namesAnImage() || strings.TrimSpace(listed) == "" {
		image, err := resolveImage(opts)
		return image, nil, err
	}
	if strings.TrimSpace(os.Getenv(EnvImage)) != "" {
		return "", nil, bothImageVariables(listed)
	}
	sources, err := parseImageList(listed)
	if err != nil {
		return "", nil, err
	}
	return sources[0], sources, nil
}

// parseImageList reads [EnvImages]: references separated by commas, each in
// any shape WithImage accepts. Blank entries are skipped.
func parseImageList(raw string) ([]string, error) {
	var images []string
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.ContainsAny(entry, "; \t") {
			return nil, notOneImage(EnvImages, entry)
		}
		image, err := parseImage(EnvImages, entry)
		if err != nil {
			return nil, err
		}
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, invalidImage(EnvImages, raw)
	}
	return images, nil
}

// namesAnImage reports whether an option gave a name or a version, which
// the environment's image does not then replace.
func (o Options) namesAnImage() bool { return o.imageName != "" || o.version != "" }

// resolveImage takes the image from the options, then [EnvImage], then the
// default.
func resolveImage(opts Options) (string, error) {
	if opts.namesAnImage() {
		return opts.builtImage(), nil
	}
	raw := strings.TrimSpace(os.Getenv(EnvImage))
	if raw == "" {
		return DefaultImage, nil
	}
	return parseImage(EnvImage, raw)
}

// builtImage joins the image's name and version: the official image if no
// name was given, and the name as written if no version was.
func (o Options) builtImage() string {
	switch {
	case o.imageName == "":
		return joinVersion(officialRepository, o.version)
	case o.version == "":
		return o.imageName
	}
	return joinVersion(o.imageName, o.version)
}

// joinVersion joins a name and a version with ":" for a tag and "@" for a
// digest, which has a colon after its algorithm that a tag cannot contain.
func joinVersion(name, version string) string {
	if strings.Contains(version, ":") {
		return name + "@" + version
	}
	return name + ":" + version
}

// fromRegistries names the image on each registry, in order, and returns the
// first as the image and every one as the names a pull tries.
func fromRegistries(name, version string, registries []string) (string, []string, error) {
	if name == "" {
		name = officialRepository
	}
	path, onHub := pull.HubRepository(name)
	if !onHub {
		return "", nil, registriesForAnotherRegistry(name)
	}
	sources := make([]string, len(registries))
	for i, registry := range registries {
		sources[i] = joinVersion(registry+"/"+path, version)
		if _, err := dockerclient.ParseImageRef(sources[i]); err != nil {
			return "", nil, badRegistry(registry, "does not make an image reference docker accepts, "+sources[i])
		}
	}
	return sources[0], sources, nil
}

// checkVersion says whether a version can be a tag or a digest.
func checkVersion(version string) error {
	switch {
	case version == "":
		return ErrEmptyVersion
	case strings.ContainsAny(version, "/@"):
		return badVersion(version, "has a / or an @ in it, which a tag or a digest does not")
	case isVersionWithV(version):
		return badVersion(version, "is not a version, because it starts with a v")
	}
	if _, err := dockerclient.ParseImageRef(joinVersion(officialRepository, version)); err != nil {
		return badVersion(version, "is not a tag or a digest docker can use")
	}
	return nil
}

// checkRegistries says whether each registry is a host and, optionally, a
// path. Whether it makes a reference is checked once the image is known.
func checkRegistries(registries []string) error {
	for _, registry := range registries {
		if problem := pull.RegistryProblem(registry); problem != "" {
			return badRegistry(registry, problem)
		}
	}
	return nil
}

// resolveStartTimeout takes the timeout from the option, then
// [EnvStartTimeout], then the default.
func resolveStartTimeout(fromOption time.Duration) (time.Duration, error) {
	return resolveDuration(fromOption, EnvStartTimeout, DefaultStartTimeout)
}

// resolveDuration takes a duration from the option, then the variable name,
// then the default. A variable that is set must be a positive duration.
func resolveDuration(fromOption time.Duration, name string, fallback time.Duration) (time.Duration, error) {
	if fromOption != 0 {
		return fromOption, nil
	}
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, invalidDurationVariable(name, raw)
	}
	return d, nil
}

// validate rejects a configuration that cannot work, before anything is
// created, so the error can name the option to change.
func (c config) validate() error {
	switch {
	case c.port < 0 || c.port > 65535:
		return invalidPort(c.port)
	case c.startTimeout < 0:
		return invalidStartTimeout(c.startTimeout)
	case c.pullTimeout < 0:
		return invalidPullTimeout(c.pullTimeout)
	}
	return nil
}

// randomHex returns n random bytes in hex, which needs no escaping in a
// container name or a connection string. rand.Read cannot fail on the Go
// version this module requires.
func randomHex(n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}
