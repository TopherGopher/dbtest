// Package dockerclienttest holds the suites every dockerclient
// implementation is held to: one conformance suite that asserts they behave
// the same way, and one benchmark suite that measures them on the same
// scale.
//
// An implementation runs both from its own test file:
//
//	func newClient(tb testing.TB) dockerclient.Client {
//		d := dockermock.NewDaemon()
//		tb.Cleanup(d.Close)
//		d.ServeFake(conformanceFake())
//		c, err := dockerapi.New(dockerapi.WithHost(d.Host()))
//		require.NoError(tb, err)
//		return c
//	}
//
//	func TestConformance(t *testing.T) {
//		dockerclienttest.Conformance(t, newClient)
//	}
//
//	func BenchmarkClient(b *testing.B) {
//		dockerclienttest.Benchmarks(b, newClient)
//	}
//
// The daemon behind the client must report what the suite expects: the
// image's user and health check, the container's log, a failed pull of
// TestFailingImage, and the output and exit code of each command. A
// dockermock.Fake does once its fields are set:
//
//	func conformanceFake() *dockermock.Fake {
//		f := dockermock.NewFake()
//		f.ImageUser, f.Health = dockerclienttest.TestImageUser, dockerclienttest.TestImageHealth
//		f.Log, f.ErrLog = dockerclienttest.TestContainerLog, dockerclienttest.TestContainerErrLog
//		f.PullFunc, f.ExecFunc = dockerclienttest.TestPullFunc, dockerclienttest.TestExecFunc
//		return f
//	}
//
// The factory must return a client whose daemon starts empty and keeps
// state: the suite pulls an image, creates a container from it, starts it,
// inspects it, execs in it and removes it, then checks it is gone. Point a
// real client at a dockermock.Daemon wired with ServeFake, or hand back a
// dockermock.Fake directly.
//
// Because the same assertions run against every implementation, a difference
// in behaviour shows up as a failure rather than as a surprise the first
// time somebody swaps their client.
package dockerclienttest
