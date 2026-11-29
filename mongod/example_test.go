package mongod_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
	"github.com/tophergopher/dbtest/mongod"
)

// stage stands in for Docker so the examples run anywhere. It is a fake
// daemon that says it is at 127.0.0.1 and publishes every container on a
// port where a stand-in for mongod answers. A real program passes no WithDocker,
// and Start finds the daemon itself.
type stage struct {
	*dockermock.Fake
	port int
}

func (s stage) Host() string { return "tcp://127.0.0.1:2375" }

func (s stage) ContainerInspect(ctx context.Context, id string) (dockerclient.ContainerInspect, error) {
	info, err := s.Fake.ContainerInspect(ctx, id)
	if err != nil {
		return info, err
	}
	info.NetworkSettings.Ports = map[string][]dockerclient.PortBinding{
		"27017/tcp": {{HostIP: "127.0.0.1", HostPort: strconv.Itoa(s.port)}},
	}
	return info, nil
}

// exampleDocker returns the stage, and a function that closes it.
func exampleDocker() (dockerclient.Client, func()) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	// A mongod that enforces credentials serves both kinds of example: one
	// started without credentials never asks.
	go acceptAll(listener, enforcingMongod)

	fake := dockermock.NewFake(dockermock.WithImages("docker.io/library/mongo:8.0", "docker.io/library/mongo:7.0", "mirror.corp.example/mongo:8.0"))
	return stage{Fake: fake, port: listener.Addr().(*net.TCPAddr).Port}, func() { _ = listener.Close() }
}

// Start needs no options. This example is compiled but not run, because it
// talks to a real Docker daemon.
func ExampleStart() /* --8<-- [start:start] */ {
	ctx := context.Background()

	c, err := mongod.Start(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer c.Stop(ctx)

	// Give c.URI() to a MongoDB driver. It holds any password, so log the
	// address instead.
	log.Printf("mongod is listening on %s:%d", c.Host(), c.Port())
} // --8<-- [end:start]

// Chain the options a start needs onto DefaultOptions.
func ExampleStartWithOptions() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()

	opts := mongod.DefaultOptions().WithDocker(docker).WithImage("7.0").WithReplicaSet("rs0")
	c, err := mongod.StartWithOptions(ctx, opts)
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer c.Stop(context.Background())

	fmt.Println(c.Image(), c.ReplicaSet())
	// Output: docker.io/library/mongo:7.0 rs0
}

// Run needs no options, and the test needs no cleanup of its own. This
// example is compiled but not run, because it talks to a real Docker daemon.
func ExampleRun() {
	var t *testing.T // the test's own t --8<-- [start:run]
	c := mongod.Run(t)

	// Give c.URI() to a driver. The container is removed when the test ends.
	t.Logf("mongod is listening on %s:%d", c.Host(), c.Port())
} // --8<-- [end:run]

// RunWithOptions takes the same options as StartWithOptions.
func ExampleRunWithOptions() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	t := &exampleTest{} // in a test, the test's own t
	defer t.end()

	c := mongod.RunWithOptions(t, mongod.DefaultOptions().WithDocker(docker).WithImage("7.0"))

	fmt.Println(c.Image())
	// Output: docker.io/library/mongo:7.0
}

// exampleTest stands in for a test, so that ExampleRunWithOptions runs
// outside one. end does what the end of a test does: it runs the cleanups.
type exampleTest struct {
	testing.TB
	cleanups []func()
}

func (t *exampleTest) Helper()                  {}
func (t *exampleTest) Context() context.Context { return context.Background() }
func (t *exampleTest) Cleanup(f func())         { t.cleanups = append(t.cleanups, f) }
func (t *exampleTest) Error(args ...any)        { fmt.Println(args...) }
func (t *exampleTest) Fatal(args ...any)        { panic(fmt.Sprint(args...)) }

func (t *exampleTest) end() {
	for i := len(t.cleanups) - 1; i >= 0; i-- {
		t.cleanups[i]()
	}
}

// Fetch the image once, in TestMain, so that tests starting in parallel do
// not each find it missing. An image the daemon already has is left alone.
func ExamplePullImage() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()
	opts := mongod.DefaultOptions().WithDocker(docker).WithImage("6.0")

	if err := mongod.PullImage(ctx, opts); err != nil {
		fmt.Println("cannot pull the image:", err)
		return
	}

	// A start with the same options now finds the image there.
	c, err := mongod.StartWithOptions(ctx, opts)
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer c.Stop(context.Background())

	fmt.Println(c.Image())
	// Output: docker.io/library/mongo:6.0
}

// This is the body of a TestMain that pulls the image before any test
// starts. It is compiled but not run, because it talks to a real Docker
// daemon.
func ExamplePullImage_testMain() {
	var m *testing.M // TestMain's own m --8<-- [start:pull-test-main]
	if err := mongod.PullImage(context.Background(), mongod.DefaultOptions()); err != nil {
		log.Fatal(err)
	}
	m.Run()
} // --8<-- [end:pull-test-main]

// A With method returns a copy, so tests can add to a shared base without
// changing it for each other.
func ExampleOptions() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()
	base := mongod.DefaultOptions().WithDocker(docker).WithImage("7.0")

	withSet, err := mongod.StartWithOptions(ctx, base.WithReplicaSet("rs0"))
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer withSet.Stop(context.Background())

	plain, err := mongod.StartWithOptions(ctx, base)
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer plain.Stop(context.Background())

	fmt.Printf("%s %q\n", withSet.Image(), withSet.ReplicaSet())
	fmt.Printf("%s %q\n", plain.Image(), plain.ReplicaSet())
	// Output:
	// docker.io/library/mongo:7.0 "rs0"
	// docker.io/library/mongo:7.0 ""
}

// A version on its own keeps the default image, and a repository on its own
// keeps the default version, which is how to pull through a mirror.
func ExampleOptions_WithImage() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()

	older, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker).WithImage("7.0"))
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer older.Stop(context.Background())

	mirrored, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker).WithImage("mirror.corp.example/mongo"))
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer mirrored.Stop(context.Background())

	fmt.Println(older.Image())
	fmt.Println(mirrored.Image())
	// Output:
	// docker.io/library/mongo:7.0
	// mirror.corp.example/mongo:8.0
}

func ExampleOptions_WithAuth() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()

	c, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker).WithAuth("admin", "p@ssword"))
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer c.Stop(context.Background())

	// c.URI() carries the credentials, encoded, so it is all a driver needs.
	// Printing the container itself hides the password.
	fmt.Println(c.Username())
	fmt.Println("password printed:", strings.Contains(fmt.Sprint(c), "p@ssword"))
	// Output:
	// admin
	// password printed: false
}

// A lone word is a version if it starts with a digit or is "latest", and a
// repository otherwise. A name with no registry is Docker Hub's, and is
// spelled out in full.
func ExampleParseMongoImage() {
	for _, ref := range []string{"8.0", "latest", "mongo", "localhost:5000/team/mongo:8"} {
		image, err := mongod.ParseMongoImage(ref)
		if err != nil {
			fmt.Println("cannot parse:", err)
			return
		}
		fmt.Printf("registry=%q repository=%q version=%q\n", image.Registry, image.Repository, image.Version)
	}
	// Output:
	// registry="" repository="" version="8.0"
	// registry="" repository="" version="latest"
	// registry="docker.io" repository="library/mongo" version=""
	// registry="localhost:5000" repository="team/mongo" version="8"
}

// Every error matches a sentinel, so a caller never reads a message.
func ExampleStartWithOptions_errors() {
	ctx := context.Background()

	_, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithMongoImage(mongod.ImageCommunity.WithVersion("8")))
	fmt.Println("no such version:", errors.Is(err, mongod.ErrNoSuchVersion))

	_, err = mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithMongoImage(mongod.ImageAtlasLocal).WithMongodArgs("--quiet"))
	var unsupported *mongod.UnsupportedForImageError
	if errors.As(err, &unsupported) {
		fmt.Println("remove:", unsupported.Option)
	}
	// Output:
	// no such version: true
	// remove: WithMongodArgs
}

// Reaping removes every container the process started and did not stop.
func ExampleReapRunningContainers() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()

	if _, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker)); err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	// Nothing stops the container.

	fmt.Println("reaped:", mongod.ReapRunningContainers(ctx) == nil)
	// Output: reaped: true
}

// This is the body of a TestMain that removes, after the tests, any container
// a test forgot to stop. It is compiled but not run, because it talks to a
// real Docker daemon.
func ExampleReapRunningContainers_testMain() {
	var m *testing.M // TestMain's own m --8<-- [start:reap-test-main]
	m.Run()
	if err := mongod.ReapRunningContainers(context.Background()); err != nil {
		log.Print(err)
	}
} // --8<-- [end:reap-test-main]

// busy is a daemon that refuses to remove any container.
type busy struct{ dockerclient.Client }

func (busy) ContainerRemove(context.Context, string, dockerclient.RemoveOptions) error {
	return errors.New("device or resource busy")
}

// When a container cannot be removed, the error names it, so that it can be
// removed by hand.
func ExampleReapRunningContainers_errors() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()

	opts := mongod.DefaultOptions().WithDocker(busy{docker}).WithName("orders-db")
	if _, err := mongod.StartWithOptions(ctx, opts); err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}

	err := mongod.ReapRunningContainers(ctx)
	var re *mongod.ReapError
	if errors.As(err, &re) {
		for _, failed := range re.Failures {
			fmt.Println("still running:", failed.Name)
		}
	}
	// Output: still running: orders-db
}

// RunScript runs JavaScript in the container's MongoDB shell and returns what
// it printed. Here a stand-in daemon plays the shell.
func ExampleContainer_RunScript() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	docker.(stage).ExecFunc = func(_ string, cmd []string) dockerclient.ExecResult {
		return dockerclient.ExecResult{Stdout: "1\n"}
	}
	ctx := context.Background()

	c, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker))
	if err != nil {
		fmt.Println("start:", err)
		return
	}
	defer c.Stop(ctx)

	// --8<-- [start:run-script]
	ok, err := c.RunScript(ctx, "db.runCommand({ping: 1}).ok")
	if err != nil {
		// A *ScriptError's fields hold all the shell wrote; the message
		// quotes the start of it.
		panic(err)
	}
	fmt.Println("ping ok:", ok)
	// Output: ping ok: 1
} // --8<-- [end:run-script]

// tlsStage is the stage for a container started with TLS: once the start
// copies its certificate in, a stand-in for mongod answers over TLS with it.
type tlsStage struct {
	stage
	listener net.Listener
}

func (s *tlsStage) CopyToContainer(ctx context.Context, id, dir string, files []dockerclient.File) error {
	for _, f := range files {
		cert, err := tls.X509KeyPair(f.Content, f.Content)
		if err != nil {
			continue
		}
		listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
		if err != nil {
			return err
		}
		go acceptAll(listener, enforcingMongod)
		s.listener, s.port = listener, listener.Addr().(*net.TCPAddr).Port
	}
	return s.Fake.CopyToContainer(ctx, id, dir, files)
}

// exampleTLSDocker returns a stage whose mongod speaks TLS, and a function
// that closes it.
func exampleTLSDocker() (dockerclient.Client, func()) {
	plain, closePlain := exampleDocker()
	docker := &tlsStage{stage: plain.(stage)}
	return docker, func() {
		closePlain()
		if docker.listener != nil {
			_ = docker.listener.Close()
		}
	}
}

// With WithTLS, mongod accepts only TLS. A driver needs both the URI, which
// says tls=true, and TLSConfig, which trusts the certificate made for the
// container, applied in that order:
//
//	options.Client().ApplyURI(c.URI()).SetTLSConfig(c.TLSConfig())
func ExampleOptions_WithTLS() {
	docker, closeDocker := exampleTLSDocker()
	defer closeDocker()
	ctx := context.Background()

	c, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker).WithTLS())
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer c.Stop(ctx)

	conn, err := tls.Dial("tcp", net.JoinHostPort(c.Host(), strconv.Itoa(c.Port())), c.TLSConfig())
	if err != nil {
		fmt.Println("the server is not trusted:", err)
		return
	}
	defer conn.Close()
	fmt.Println("trusted:", conn.ConnectionState().HandshakeComplete)
	// Output: trusted: true
}

// A later start with the same name finds the data this one writes. Stop
// keeps the volume; docker volume rm cart-tests removes it, and a new name
// starts afresh.
func ExampleOptions_WithNamedVolume() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	ctx := context.Background()

	c, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker).WithNamedVolume("cart-tests"))
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer c.Stop(ctx)

	fmt.Println(c.Volume())
	// Output: cart-tests
}

// A suite that loads a large data set does it once: the first run loads it
// and leaves a marker, and later runs on the same volume find the marker and
// skip the load. Here a stand-in daemon plays a shell that finds no marker.
func ExampleOptions_WithNamedVolume_loadOnce() {
	docker, closeDocker := exampleDocker()
	defer closeDocker()
	docker.(stage).ExecFunc = func(_ string, cmd []string) dockerclient.ExecResult {
		return dockerclient.ExecResult{Stdout: "0\n"}
	}
	ctx := context.Background()

	c, err := mongod.StartWithOptions(ctx, mongod.DefaultOptions().WithDocker(docker).WithNamedVolume("cart-fixtures"))
	if err != nil {
		fmt.Println("cannot start mongod:", err)
		return
	}
	defer c.Stop(ctx)

	loaded, err := c.RunScript(ctx, `db.getSiblingDB("cart").fixtures.countDocuments({loaded: true})`)
	if err != nil {
		fmt.Println(err)
		return
	}
	if loaded == "0" {
		fmt.Println("loading the data set")
		// Load the data here, then leave the marker.
		if _, err := c.RunScript(ctx, `db.getSiblingDB("cart").fixtures.insertOne({loaded: true})`); err != nil {
			fmt.Println(err)
			return
		}
	}
	// Output: loading the data set
}
