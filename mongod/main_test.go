package mongod_test

import (
	"flag"
	"os"
	"runtime"
	"strconv"
	"testing"

	"github.com/tophergopher/dbtest/mongod"
)

// callerHostIP is DBTEST_HOST_IP as the runner set it, before TestMain
// pinned it.
var callerHostIP string

// The tests assert on images and timeouts that MONGOTEST_* variables also
// set, so a runner that sets one would fail the suite for no fault of the
// code. They are cleared for the whole binary because examples have no
// *testing.T; a test about the environment uses t.Setenv.
//
// The dial address is pinned to loopback, where the doubles listen, so that
// a mocked start gives the same result on a laptop and inside a container.
// WithHostIP still overrides it. A test of where real containers are
// reached puts back the value the runner set, kept in callerHostIP.
func TestMain(m *testing.M) {
	for _, name := range []string{mongod.EnvImage, mongod.EnvStartTimeout} {
		if err := os.Unsetenv(name); err != nil {
			panic("mongod tests: cannot clear " + name + ": " + err.Error())
		}
	}
	callerHostIP = os.Getenv(mongod.EnvHostIP)
	if err := os.Setenv(mongod.EnvHostIP, "127.0.0.1"); err != nil {
		panic("mongod tests: cannot set " + mongod.EnvHostIP + ": " + err.Error())
	}
	limitParallelTests()
	os.Exit(m.Run())
}

// limitParallelTests lets half as many parallel tests run at once as Go's
// default of one for each CPU. The integration tests start containers, which
// need CPUs of their own, and with the default the starts slowed each other
// until tests failed. A -parallel flag on the command line still wins,
// because m.Run parses the flags after this.
func limitParallelTests() {
	half := max(1, runtime.GOMAXPROCS(0)/2)
	if err := flag.Set("test.parallel", strconv.Itoa(half)); err != nil {
		panic("mongod tests: cannot limit parallel tests: " + err.Error())
	}
}
