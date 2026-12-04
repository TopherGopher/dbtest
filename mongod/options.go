package mongod

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/internal/container"
	"github.com/tophergopher/dbtest/internal/hostaddr"
	"github.com/tophergopher/dbtest/internal/pull"
)

// Environment variables that configure a whole suite without editing code.
// An option overrides each one; each one overrides the default.
const (
	// EnvImage is the image to run, in any shape WithImage accepts.
	EnvImage = "MONGOTEST_IMAGE"
	// EnvImages names where to pull the image from: the same image under
	// several names, comma-separated, tried in order. Nothing else is tried,
	// not even a mirror or a copy on ghcr.io. It is read only when no option
	// names an image or a version, and cannot be set with EnvImage.
	EnvImages = "MONGOTEST_IMAGES"
	// EnvStartTimeout is how long to wait for mongod, as a Go duration: "90s".
	EnvStartTimeout = "MONGOTEST_START_TIMEOUT"
	// EnvHostIP is the address containers are reachable at; see WithHostIP.
	EnvHostIP = "DBTEST_HOST_IP"
	// EnvPullTimeout is how long a pull of a missing image may take, as a Go
	// duration: "25m". The postgres package reads it too. A longer one needs
	// a go test -timeout above it.
	EnvPullTimeout = "DBTEST_PULL_TIMEOUT"
)

const (
	// DefaultStartTimeout is how long a start waits for mongod.
	DefaultStartTimeout = 60 * time.Second
	// DefaultPullTimeout is how long a pull of a missing image may take.
	DefaultPullTimeout = 9 * time.Minute
	// DefaultUsername is the root user when credentials are generated.
	DefaultUsername = "mongotest"
	// RequiredLabelKey and RequiredLabelValue mark every container this
	// package starts, so a stray one can be found and removed:
	//
	//	docker rm -fv $(docker ps -aq --filter label=mongotest=regression)
	RequiredLabelKey   = container.LabelKey
	RequiredLabelValue = container.LabelValue

	// mongoPort is the port mongod listens on inside the container.
	mongoPort = "27017/tcp"
	// namePrefix and nameRandomBytes shape a generated container name.
	namePrefix      = "mongotest-"
	nameRandomBytes = 4
	// secretRandomBytes sizes a generated password and replica set key.
	secretRandomBytes = 16
	// dataDir is where every supported image keeps mongod's data.
	dataDir = "/data/db"
)

// volumeNamePattern is the daemon's rule for volume names. A host path never
// matches it, so a name that does cannot mount a directory of the daemon's
// machine.
var volumeNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// Options says how StartWithOptions runs a container. Begin with
// DefaultOptions and chain the With methods. Each returns a changed copy, so
// a base shared between tests is never altered by one of them:
//
//	base := mongod.DefaultOptions().WithImage("7.0")
//	c, err := mongod.StartWithOptions(ctx, base.WithReplicaSet("rs0"))
//
// The zero value is the same as DefaultOptions.
type Options struct {
	// image holds the registry and repository the caller chose, and version
	// a version the caller named, so the two combine in either order.
	image        MongoImage
	version      string
	registries   []string
	port         int
	name         string
	hostIP       string
	replicaSet   string
	username     string
	password     string
	noAuth       bool
	tls          bool
	volume       string
	mongodArgs   []string
	startTimeout time.Duration
	pullTimeout  time.Duration
	pullInOrder  bool
	labels       map[string]string
	logger       dockerclient.Logger
	docker       dockerclient.Client
	// pullNotice, if set, is told the image when a start begins a pull. Run
	// sets it to write to the test's log when the caller set no logger.
	pullNotice func(image string)
	// findNetwork replaces hostaddr.FindSharedNetwork, resolveHost
	// hostaddr.Resolve, and networkPort the port dialled on a shared
	// network, for a test that describes a start made inside a container.
	findNetwork func(context.Context, dockerclient.Client) (string, error)
	resolveHost func(dockerHost, override string) (hostaddr.Address, error)
	networkPort int
	// err is the first value a With method could not accept. A With method
	// has nowhere to return an error, so StartWithOptions reports it.
	err error
}

// DefaultOptions returns the options Start uses: the official image at its
// default version, a host port the daemon chooses, and a one-minute wait.
func DefaultOptions() Options { return Options{} }

// WithImage sets the image from a reference. Only the parts it names change,
// and a name with no registry is taken to be Docker Hub's. A name given with
// no version runs its latest tag, as it does for Docker, so WithImage("mongo")
// runs mongo:latest. Only a start that names no image, such as Start(ctx),
// runs the pinned mongo:8.0:
//
//	"8.0"                                    the version
//	"mongodb/mongodb-atlas-local"            the image, at its latest tag unless a version was named
//	"mirror.corp.example/mongo"              the same image from a mirror, likewise
//	"public.ecr.aws/docker/library/mongo:8"  everything
func (o Options) WithImage(ref string) Options {
	parsed, err := parseImage("WithImage", ref)
	if err != nil {
		return o.refused(err)
	}
	return o.WithMongoImage(parsed)
}

// WithMongoImage sets the image from a value, such as one of the known
// images. Like WithImage it changes only the parts the value names.
//
// A version named anywhere stays until another is named, even when the image
// changes after it:
//
//	mongod.DefaultOptions().WithImage("7.0").WithMongoImage(mongod.ImagePublicECR)   // public ECR's mongo:7.0
//	mongod.DefaultOptions().WithMongoImage(mongod.ImagePublicECR).WithImage("7.0")   // the same
//
// So WithImage("mongo:7.0").WithMongoImage(mongod.ImageCommunity) is refused
// with a [NoSuchVersionError]: the community image publishes no tag "7.0".
func (o Options) WithMongoImage(img MongoImage) Options {
	img = img.qualified()
	if img.Repository != "" {
		o.image.Registry, o.image.Repository = img.Registry, img.Repository
	}
	if img.Version != "" {
		o.version = img.Version
	}
	return o
}

// WithVersion sets the version, a tag such as "7.0" or "8.0-ubi9", or a digest
// such as "sha256:" followed by 64 hex digits, and optionally the registries
// to pull from. A mistake surfaces at [Start], as with the other options.
//
// With no registries a pull asks the registries WithImage does. With some it
// asks exactly those, in the order given, in every round, and nothing else. A
// round asks each registry once, and a pull repeats rounds until one provides
// the image. This is the option form of [EnvImages].
//
// A registry is a host and an optional path, such as
// "ghcr.io/tophergopher/dbtest". The image's Docker Hub path is added after
// it, then the version. So the default image at "8.0" is
// "docker.io/library/mongo:8.0" under "docker.io" and
// "ghcr.io/tophergopher/dbtest/library/mongo:8.0" under that registry. The
// image must be one the registry holds: ECR Public has only Docker's official
// images. Registries are refused for an image that names a registry of its
// own.
//
// Like WithImage it changes the version and leaves the image as it was, in
// either order. A later call replaces both the version and the registries.
// MONGOTEST_IMAGE can still supply the image. WithMongoImage(ImageCommunity)
// or ImageEnterprise with a plain "8.0" is refused with [ErrNoSuchVersion],
// because those repositories have only tags that name an OS, such as
// "8.0-ubi9".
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

// WithPort publishes mongod on a fixed host port. Prefer the default, where
// the daemon chooses: a port found free can be taken before the container
// binds it, which parallel tests hit regularly.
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
//   - mongod's address on the network of this process's container, when
//     that container is on the same daemon and neither WithPort nor WithTLS
//     is set, with nothing published;
//   - the daemon's own host, when the daemon is remote (tcp, http, https, ssh);
//   - loopback, when this process shares the daemon host's network;
//   - the default gateway, when this process is in a container not on the
//     host network, because the port is published on the host outside it.
//
// The shared network fails where containers on it cannot reach each other,
// as on a bridge with icc=false, Docker's setting that stops containers on a
// network talking to each other. The start then times out with
// [ErrNotReady], and its error names the address to pass here instead.
func (o Options) WithHostIP(host string) Options {
	if host == "" {
		return o.refused(ErrEmptyHostIP)
	}
	o.hostIP = host
	return o
}

// WithReplicaSet starts mongod as a single-member replica set with this
// name, which is what transactions and change streams need. The start
// initiates the set and returns once it accepts writes, which adds about
// half a second. That uses the shell in the image, mongosh or the legacy
// mongo, so an image with neither fails with [ErrNotInitiated].
func (o Options) WithReplicaSet(name string) Options {
	if name == "" {
		return o.refused(ErrEmptyReplicaSet)
	}
	o.replicaSet = name
	return o
}

// WithAuth creates a root user and makes mongod require authentication.
// [Container.URI] then includes the credentials.
//
// Creating the user makes a start a few seconds slower, so by default
// credentials are only generated when other machines or containers can
// reach mongod.
// Anyone who can use the Docker daemon can read them, so do not reuse a
// password that matters.
func (o Options) WithAuth(username, password string) Options {
	o.username, o.password, o.noAuth = username, password, false
	return o
}

// WithoutAuth runs mongod without authentication even where other machines
// or containers can reach it. Use it only on a network you trust.
func (o Options) WithoutAuth() Options {
	o.username, o.password, o.noAuth = "", "", true
	return o
}

// WithTLS makes mongod accept only TLS connections, with a certificate made
// for this container. [Container.URI] names a file holding the certificate
// authority in tlsCAFile, so a client given only the URI connects. The file
// is in os.TempDir, which TMPDIR sets, on the machine the test runs on, and
// only the user who ran the test can read it. It is removed with the
// container, and a process that is killed leaves it behind. The port is always published, because the
// certificate must name the address clients dial, and the container has no
// network address until it starts. An image that takes no mongod flags, such
// as Atlas Local, refuses it with [ErrUnsupportedForImage].
func (o Options) WithTLS() Options {
	o.tls = true
	return o
}

// WithNamedVolume keeps mongod's data in the Docker volume with this name,
// so a later start with the same name finds it again. Docker creates the
// volume on first use. Nothing in this package removes it: remove it with
// docker volume rm <name>, or pass a new name to start afresh.
//
// The root user and password are those of the first start, and a later
// start with other credentials fails with [ErrVolumeCredentialsChanged]. A
// volume works with one container at a time, and only with the MongoDB
// release that created it and the next one; otherwise the start fails with
// [ErrContainerExited].
//
// Inside a container, against a remote daemon, or with WithHostIP, pass
// WithAuth or WithoutAuth as well. A start there would generate a password,
// which the volume could not keep, so it returns [ErrVolumeNeedsCredentials].
func (o Options) WithNamedVolume(name string) Options {
	switch {
	case name == "":
		return o.refused(ErrEmptyVolumeName)
	case !volumeNamePattern.MatchString(name):
		return o.refused(invalidVolumeName(name))
	}
	o.volume = name
	return o
}

// WithMongodArgs passes extra flags to mongod, after any given before.
func (o Options) WithMongodArgs(args ...string) Options {
	o.mongodArgs = append(slices.Clone(o.mongodArgs), args...)
	return o
}

// WithStartTimeout sets how long a start waits for mongod. A pull of a
// missing image is not counted: the wait begins again once the image is there.
func (o Options) WithStartTimeout(d time.Duration) Options {
	o.startTimeout = d
	return o
}

// WithPullTimeout sets how long a pull of a missing image may take, by a
// start or by PullImage. Zero means EnvPullTimeout, or DefaultPullTimeout if
// that is unset. A call that joins a pull another call started waits no
// longer than that call's timeout.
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
// nil leaves the logger as it was. If Ctrl-C stops the process and the
// container cannot be removed, the logger also gets an Error record naming
// it.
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

// Format prints the options with the password hidden, whatever the verb, so
// that logging an Options cannot leak it.
func (o Options) Format(f fmt.State, _ rune) {
	password := ""
	if o.password != "" {
		password = redactedPassword
	}
	fmt.Fprintf(f, "mongod.Options{image: %q, name: %q, port: %d, hostIP: %q, replicaSet: %q, username: %q, password: %q, "+
		"noAuth: %t, tls: %t, volume: %q, mongodArgs: %q, startTimeout: %s, pullTimeout: %s, pullInOrder: %t, labels: %v}",
		o.image.WithVersion(o.version).Reference(), o.name, o.port, o.hostIP, o.replicaSet, o.username, password,
		o.noAuth, o.tls, o.volume, o.mongodArgs, o.startTimeout, o.pullTimeout, o.pullInOrder, o.labels)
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
	// hostSource says what decided the address to dial, for the error a
	// start that runs out of time returns. A start sets it.
	hostSource string
	// network and publishHost are the reach's, for that error's advice.
	network, publishHost string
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
	c := config{Options: opts}
	if c.name == "" {
		c.name, c.generatedName = namePrefix+randomHex(nameRandomBytes), true
	}
	if c.logger == nil {
		c.logger = dockerclient.NopLogger()
	}

	var err error
	if c.image, c.sources, err = resolveImages(c.image.WithVersion(c.version)); err != nil {
		return config{}, err
	}
	if len(c.sources) > 0 {
		c.sourcesBy = EnvImages
	}
	if len(c.registries) > 0 {
		if c.image, c.sources, err = fromRegistries(c.image, c.registries); err != nil {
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
// MONGOTEST_IMAGES is set. Then the image is its first entry, and sources
// lists every entry for a pull to try.
func resolveImages(image MongoImage) (MongoImage, []string, error) {
	listed := os.Getenv(EnvImages)
	if image != (MongoImage{}) || strings.TrimSpace(listed) == "" {
		image, err := resolveImage(image)
		return image, nil, err
	}
	if strings.TrimSpace(os.Getenv(EnvImage)) != "" {
		return MongoImage{}, nil, bothImageVariables(listed)
	}
	images, err := parseImageList(listed)
	if err != nil {
		return MongoImage{}, nil, err
	}
	sources := make([]string, len(images))
	for i, image := range images {
		sources[i] = image.Reference()
	}
	return images[0], sources, nil
}

// parseImageList reads MONGOTEST_IMAGES: references separated by commas,
// each in any shape WithImage accepts. Blank entries are skipped.
func parseImageList(raw string) ([]MongoImage, error) {
	var images []MongoImage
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
		if image, err = withDefaults(image); err != nil {
			return nil, environmentError(EnvImages, entry, err)
		}
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, environmentError(EnvImages, raw, ErrEmptyImage)
	}
	return images, nil
}

// resolveImage fills in what the options left open. An option that names a
// repository decides the image. Otherwise MONGOTEST_IMAGE does, with any
// version the options gave, and after that the defaults.
func resolveImage(image MongoImage) (MongoImage, error) {
	if image.Repository == "" {
		fromEnv, err := imageFromEnv()
		if err != nil {
			return MongoImage{}, err
		}
		image.Registry, image.Repository = fromEnv.Registry, fromEnv.Repository
		if image.Version == "" {
			image.Version = fromEnv.Version
		}
	}
	return withDefaults(image)
}

// withDefaults fills in the parts an image leaves out. An image with no
// repository is the default, at the default version. An image with one runs
// its latest tag, as Docker reads a name with no tag.
func withDefaults(image MongoImage) (MongoImage, error) {
	switch {
	case image.Repository == "":
		image.Registry, image.Repository = registryDockerHub, repositoryOfficial
		if image.Version == "" {
			image.Version = defaultVersion
		}
	case image.Version == "":
		image.Version = "latest"
	}
	// Everything given as text was checked when it was parsed, so only the
	// fields of an image value can make a reference docker would refuse.
	if _, err := dockerclient.ParseImageRef(image.Reference()); err != nil {
		return MongoImage{}, &imageRefError{source: "WithMongoImage", ref: image.Reference(), reason: errNotAnImage}
	}
	return image, nil
}

// imageFromEnv reads MONGOTEST_IMAGE, or returns no image if it is unset.
func imageFromEnv() (MongoImage, error) {
	ref := os.Getenv(EnvImage)
	if ref == "" {
		return MongoImage{}, nil
	}
	image, err := parseImage(EnvImage, ref)
	if errors.Is(err, ErrEmptyImage) {
		// Only spaces. Say so in the variable's own words.
		return MongoImage{}, environmentError(EnvImage, ref, err)
	}
	return image, err
}

// resolveStartTimeout takes the timeout from the option, then
// MONGOTEST_START_TIMEOUT, then the default.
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
		return 0, environmentError(name, raw, errNotADuration)
	}
	return d, nil
}

// validate rejects a configuration that cannot work, before anything is
// created, so the error can name the option to change.
func (c config) validate() error {
	hasUsername, hasPassword := c.username != "", c.password != ""
	switch {
	case c.port < 0 || c.port > 65535:
		return invalidPort(c.port)
	case c.startTimeout < 0:
		return invalidStartTimeout(c.startTimeout)
	case c.pullTimeout < 0:
		return invalidPullTimeout(c.pullTimeout)
	case hasUsername != hasPassword:
		return ErrIncompleteCredentials
	case !creatable(c.username) || !creatable(c.password):
		return ErrUnusableCredentials
	case !c.image.hasBareVersionTags() && isBareVersion(c.image.Version):
		return &NoSuchVersionError{Image: c.image}
	case c.replicaSet != "" && c.image.ReplicaSetPreconfigured():
		return &UnsupportedForImageError{Image: c.image, Option: "WithReplicaSet", Reason: reasonPreconfiguredReplicaSet}
	case len(c.mongodArgs) > 0 && !c.image.acceptsMongodArgs():
		return &UnsupportedForImageError{Image: c.image, Option: "WithMongodArgs", Reason: reasonCommandIsEntrypoint}
	case c.tls && !c.image.acceptsMongodArgs():
		return &UnsupportedForImageError{Image: c.image, Option: "WithTLS", Reason: reasonNoTLSFlags}
	case c.volume != "" && c.image.ReplicaSetPreconfigured():
		return &UnsupportedForImageError{Image: c.image, Option: "WithNamedVolume", Reason: reasonVolumeUntried}
	}
	return nil
}

// creatable reports whether every image can create a user from a username
// or password. See ErrUnusableCredentials.
func creatable(credential string) bool {
	return !strings.ContainsAny(credential, "\\`") && !strings.Contains(credential, "${")
}

// isBareVersion reports whether a tag is only digits and dots, such as "8"
// or "8.0.30", with no OS variant after it.
func isBareVersion(version string) bool {
	if version == "" {
		return false
	}
	for _, c := range version {
		if !isDigit(c) && c != '.' {
			return false
		}
	}
	return isDigit(rune(version[0]))
}

// isDigit reports whether c is an ASCII digit.
func isDigit(c rune) bool { return c >= '0' && c <= '9' }

// randomHex returns n random bytes in hex, which needs no escaping in a
// container name, a connection string or a key file. rand.Read cannot fail
// on the Go version this module requires.
func randomHex(n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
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
	if _, err := dockerclient.ParseImageRef(MongoImage{Repository: repositoryOfficial, Version: version}.Reference()); err != nil {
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

// fromRegistries names the image on each registry, in order, and returns the
// first as the image and every one as the names a pull tries.
func fromRegistries(image MongoImage, registries []string) (MongoImage, []string, error) {
	if image.Registry != registryDockerHub {
		return MongoImage{}, nil, registriesForAnotherRegistry(image)
	}
	var first MongoImage
	sources := make([]string, len(registries))
	for i, registry := range registries {
		named := MongoImage{Registry: registry, Repository: image.Repository, Version: image.Version}
		if _, err := dockerclient.ParseImageRef(named.Reference()); err != nil {
			return MongoImage{}, nil, badRegistry(registry, "does not make an image reference docker accepts, "+named.Reference())
		}
		if i == 0 {
			first = named
		}
		sources[i] = named.Reference()
	}
	return first, sources, nil
}
