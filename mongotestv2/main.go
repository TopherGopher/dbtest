package mongotestv2

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
)

// Main starts a MongoDB container, calls use with it, runs the package's
// tests, stops the container, and returns the exit code. Use it in TestMain
// to share one server across a package's tests: unlike a deferred Stop, it
// stops the server before os.Exit ends the process.
//
//	func TestMain(m *testing.M) {
//		os.Exit(mongotestv2.Main(m, func(inst *mongotestv2.Instance) {
//			server = inst
//		}))
//	}
//
// If the server cannot start, Main prints the error and returns 1 without
// calling use or running a test. If it cannot be stopped, Main prints the
// error and the container's name, and a run that passed returns 1. use must
// not be nil.
func Main(m *testing.M, use func(*Instance)) int {
	return MainWithOptions(m, DefaultOptions(), use)
}

// MainWithOptions is Main with options.
func MainWithOptions(m *testing.M, opts Options, use func(*Instance)) int {
	start := func() (*Instance, error) { return StartWithOptions(context.Background(), opts) }
	return runMain(m.Run, start, stopMain, use, os.Stderr)
}

// stopMain stops the server Main started. An error names the container, so
// that it can be removed by hand.
func stopMain(inst *Instance) error {
	err := inst.Stop(context.Background())
	if err != nil {
		return fmt.Errorf("cannot stop the server: %w. If container %s is still running, remove it with docker rm -fv %[2]s", err, inst.Container.Name())
	}
	return nil
}

// runMain is Main with its steps passed in, so that it can be tested without
// a *testing.M or a server. Whatever it prints goes to stderr.
func runMain(run func() int, start func() (*Instance, error), stop func(*Instance) error, use func(*Instance), stderr io.Writer) int {
	inst, err := start()
	if err != nil {
		fmt.Fprintf(stderr, "mongotestv2: cannot start MongoDB: %v\n", err)
		return 1
	}
	use(inst)
	code := run()
	if err := stop(inst); err != nil {
		fmt.Fprintf(stderr, "mongotestv2: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}
