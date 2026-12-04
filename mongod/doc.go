// Package mongod starts and stops MongoDB containers for tests.
//
//	c := mongod.Run(t)
//	client, err := mongo.Connect(options.Client().ApplyURI(c.URI()))
//
// That runs docker.io/library/mongo:8.0, the official image, waits up to a
// minute for mongod, and removes the container when the test ends. If MongoDB
// does not start, [Run] fails the test. The package imports no MongoDB
// driver: hand [Container.URI] to whichever one you use. See
// [Options.WithTLS] for the CA file the URI names with TLS.
//
// Outside a test, call [Start] rather than Run, and stop the container
// yourself:
//
//	c, err := mongod.Start(ctx)
//	if err != nil {
//		return err
//	}
//	defer c.Stop(context.Background())
//
// # Options
//
// [RunWithOptions] and [StartWithOptions] take [Options], built by chaining
// With methods onto [DefaultOptions]. Each returns a copy, so a shared base is
// never changed:
//
//	base := mongod.DefaultOptions().WithImage("7.0")
//	c, err := mongod.StartWithOptions(ctx, base.WithReplicaSet("rs0"))
//
// These settings can also come from the environment, so CI can configure a
// whole suite. An option overrides the variable:
//
//	MONGOTEST_IMAGE           the image, in any shape WithImage accepts
//	MONGOTEST_IMAGES          the image on several registries, comma-separated,
//	                          in the order to pull from them
//	MONGOTEST_START_TIMEOUT   how long to wait for mongod, such as "90s"
//	DBTEST_PULL_TIMEOUT       how long a pull may take, such as "25m"
//	DBTEST_HOST_IP            the address containers are reachable at
//
// # Images
//
// dbtest supports MongoDB 4.4 and newer. The known images:
//
//	ImageDockerHub    docker.io/library/mongo                     the default
//	ImagePublicECR    public.ecr.aws/docker/library/mongo         ECR Public's copy of the default
//	ImageCommunity    docker.io/mongodb/mongodb-community-server  no bare version tags
//	ImageEnterprise   docker.io/mongodb/mongodb-enterprise-server needs a licence
//	ImageAtlasLocal   docker.io/mongodb/mongodb-atlas-local       Atlas Search; own replica set
//
// An image named without a version, a known one included, runs its latest
// tag, as Docker reads a name with no tag. Only a start that names no image
// runs docker.io/library/mongo:8.0. Name a version to run a fixed server:
// WithImage("7.0"), or [Options.WithVersion].
//
// Every image is named in full, registry included, so nothing depends on a
// daemon's default registry. A short name such as "mongo:7" is accepted
// wherever an image is, and is taken to be Docker Hub's.
//
// A version and an image can be named apart, in either order. A version
// stays until another is named, so both of these run public ECR's mongo:7.0:
//
//	mongod.DefaultOptions().WithImage("7.0").WithMongoImage(mongod.ImagePublicECR)
//	mongod.DefaultOptions().WithMongoImage(mongod.ImagePublicECR).WithImage("7.0")
//
// A start pulls an image the daemon does not have. Calls to Start and
// [PullImage] in one process that need the same image share one pull. The
// same image is on several registries: Docker Hub; a mirror, which is Amazon
// ECR Public for a Docker official image such as mongo and quay.io for an
// image under mongodb/; and a copy under ghcr.io/tophergopher/dbtest of
// every image the packages pull by default or this project's tests use. A
// pull asks each of them once, in a random order, then again in a new order,
// until one provides the image or the pull timeout ends. Each wait between
// rounds is random, under a limit that starts at two seconds and doubles
// each round, up to two minutes.
// [Options.WithPullInOrder] asks them in a fixed order instead: the registry
// the image names, then Docker Hub, its mirror and ghcr.io. A pull stops
// early only when the daemon cannot be reached or no registry has the image.
//
// An image named on any other registry is pulled from there alone. So is
// each entry of MONGOTEST_IMAGES, in its order, with nothing added, and so
// are the registries given to [Options.WithVersion]. Use any of them to keep
// pulls to registries of your choosing.
//
// An image keeps the name of the registry that provided it, such as
// public.ecr.aws/docker/library/mongo:8.0. The container runs under that
// name, and [Container.Image] returns it. Every registry serves the same
// image, with the same digest, so the tag is enough.
//
// If no registry provides the image, the error says why each one failed. It
// matches [github.com/tophergopher/dbtest/dockerclient.ErrRateLimited] if any
// of them was a rate limit. [Options.WithLogger] gets a record of every
// attempt.
//
// Call PullImage in TestMain, so the download happens before any test
// starts. A pull may take up to nine minutes, and does not count against the
// wait for mongod. [Options.WithPullTimeout] or [EnvPullTimeout] changes the
// limit. A longer one needs a go test -timeout above it.
//
// Two mistakes are refused up front, because the containers they produce
// fail without naming the cause: a bare version such as "8.0" for
// ImageCommunity or ImageEnterprise ([ErrNoSuchVersion]), and WithReplicaSet
// or WithMongodArgs for Atlas Local ([ErrUnsupportedForImage]). An image this
// package does not know is treated like the official one.
//
// # When a start returns
//
// A start returns once mongod has answered a command on the address in the
// URI, so the first command a caller sends works. An image that creates a
// user or a replica set first runs a temporary mongod, then replaces it;
// the start waits for the final one, and for the image's own health check
// if it declares one. That check can pass while the temporary mongod still
// answers. So once it passes, the start waits a few seconds and asks again
// on the same connection. If that connection has dropped, the temporary
// mongod has gone, and the start keeps waiting. With [Options.WithReplicaSet] it also initiates the
// set and waits until it accepts writes.
//
// # Many containers at once
//
// At most 8 containers per CPU start at once in a process, and further
// starts wait their turn. A start counts against the limit until it
// returns, so the limit caps how many containers are starting, not how many
// are running. The wait counts against the context passed to the start, not
// against the start timeout. [SetMaxConcurrentStarts] changes the limit.
//
// A start that has to pull its image holds one of the limited start slots
// while it pulls, which can take minutes, and other starts wait behind it.
// Call [PullImage] in TestMain, so the daemon has the images before any
// test starts, or give the start's context a deadline that allows for the
// pull.
//
// # Where to connect
//
// mongod is not always reachable at loopback. A start dials the first of
// these that applies: mongod's address on the network of this process's
// container, with nothing published; or a port the daemon publishes, on a
// remote daemon's host, on loopback for a local daemon, or at the default
// gateway. [Options.WithHostIP] lists the rules, and overrides them when the
// detection is wrong.
//
// # Who can connect
//
// A container published on 127.0.0.1 runs mongod without authentication,
// because only this machine can reach it. When its port is published on
// every interface, or it joins a network shared with this process's
// container, others can reach it, so the start creates a root user,
// "mongotest", with a random password. [Container.URI] includes
// the credentials when there are any, so a test that takes its URI from the
// container runs unchanged either way.
//
//	mongod.DefaultOptions().WithAuth("admin", "secret")   // always these
//	mongod.DefaultOptions().WithoutAuth()                 // never any
//
// Creating the user makes a start a few seconds slower. Anyone who can use
// the Docker daemon can read the credentials, and traffic is not encrypted.
//
// # Cleaning up
//
// Stop removes the container. A container that is never stopped is still
// removed if the process gets SIGINT or SIGTERM, and the process then exits
// as the signal would make it, whatever handlers the program installed. A
// program with its own shutdown calls [DisableSignalHandler].
// [ReapRunningContainers]
// removes this process's containers on demand: call it after m.Run in
// TestMain. SIGKILL cannot be handled, so its containers are left running.
// Each container carries the label [RequiredLabelKey]=[RequiredLabelValue],
// so it can be found and removed with its anonymous volumes:
//
//	docker rm -fv $(docker ps -aq --filter label=mongotest=regression)
//
// A volume from [Options.WithNamedVolume] holds data the caller asked to
// keep, so none of these removes it.
package mongod
