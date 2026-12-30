// Package pgtest gives a test a PostgreSQL server in a Docker container, and
// two clients already connected to it: a pgx pool and a *sql.DB.
//
//	func TestOrders(t *testing.T) {
//		db := pgtest.Run(t).DB
//		...
//	}
//
// Run starts the container, connects, and removes the container when the
// test ends. To start a server without a driver, use
// [github.com/tophergopher/dbtest/postgres].
//
// To share one server across a package's tests, call [Main] in TestMain,
// and [Instance.DatabaseFor] in each test for a database of its own.
package pgtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/tophergopher/dbtest/postgres"
)

// Options configures a start. Its With methods return a changed copy, as in
// pgtest.DefaultOptions().WithImage("17").
type Options = postgres.Options

// DefaultOptions returns the options Start uses.
func DefaultOptions() Options { return postgres.DefaultOptions() }

// Instance is a PostgreSQL server and two clients connected to it. Stop
// closes both and removes the container.
type Instance struct {
	// Pool is pgx's connection pool, connected to the server's default
	// database, which every test on the instance shares; use DatabaseFor
	// for a test's own. It holds at most 4 connections, or one per CPU if
	// that is more. For more, open your own pool with MaxConns set.
	Pool *pgxpool.Pool
	// DB is database/sql through pgx's driver, not lib/pq. It draws its
	// connections from Pool, and reaches the same shared database. To test
	// with lib/pq, open your own with sql.Open("postgres", inst.URI()).
	DB *sql.DB
	// Container is the container the instance started, or nil for one from
	// Attach.
	Container *postgres.Container

	// config is kept parsed rather than as the URI, so that printing an
	// Instance shows no password.
	config  *pgxpool.Config
	stopped atomic.Bool
}

// Start starts a PostgreSQL container with the default options and connects
// to it. Call Stop when done. In TestMain, use [Main] instead.
func Start(ctx context.Context) (*Instance, error) {
	return StartWithOptions(ctx, DefaultOptions())
}

// StartWithOptions starts a PostgreSQL container and connects to it. If the
// clients cannot connect, the container is removed. A PG* variable that pgx
// cannot use fails the start with [ErrInvalidEnvironment].
func StartWithOptions(ctx context.Context, opts Options) (*Instance, error) {
	c, err := postgres.StartWithOptions(ctx, opts)
	if err != nil {
		return nil, err
	}
	inst, err := Attach(ctx, c.URI())
	if err != nil {
		return nil, errors.Join(containerURIError(err), c.Stop(ctx))
	}
	inst.Container = c
	return inst, nil
}

// containerURIError explains a failure to read the container's own
// connection string, which is always well formed: if PG* variables are set,
// one of them is the cause. Any other error is returned as it is.
func containerURIError(err error) error {
	names := pgVariables()
	if errors.Is(err, ErrInvalidURI) && len(names) > 0 {
		return &environmentError{names: names}
	}
	return err
}

// Run starts a PostgreSQL container for a test and connects to it, and
// removes it when the test ends. Any failure fails the test, including an
// unreachable Docker daemon: it is never skipped. A connection the test
// still holds when it ends fails it too. With no logger set, a start that has
// to pull the image says so in the test's log, even when it shares the pull
// with another start.
func Run(tb testing.TB) *Instance {
	tb.Helper()
	return RunWithOptions(tb, DefaultOptions())
}

// RunWithOptions is Run with options.
func RunWithOptions(tb testing.TB, opts Options) *Instance {
	tb.Helper()
	c := postgres.RunWithOptions(tb, opts)
	inst, err := Attach(tb.Context(), c.URI())
	if err != nil {
		tb.Fatal(err)
	}
	inst.Container = c
	// postgres.RunWithOptions removes the container. This cleanup runs before
	// it, so the clients are closed first.
	tb.Cleanup(func() {
		tb.Helper()
		if err := inst.closeClients(); err != nil {
			tb.Error(err)
		}
	})
	return inst
}

// Attach connects to a PostgreSQL server that is already running, such as a
// CI service container. Its instance has no container, and Stop only closes
// the clients. Like libpq, pgx fills in what the URI leaves out from the PG*
// variables, ~/.pgpass and pg_service.conf. A server that does not answer is
// given up on after 30 seconds. connect_timeout in the URI, or
// PGCONNECT_TIMEOUT, replaces that, and ctx can end the wait sooner. A
// connect_timeout of 0, which libpq reads as no limit, gets the 30 seconds.
// DatabaseFor needs PostgreSQL 13 or later.
func Attach(ctx context.Context, uri string) (*Instance, error) {
	// pgx would fill a blank URI in from the environment.
	if strings.TrimSpace(uri) == "" {
		return nil, ErrInvalidURI
	}
	config, err := pgxpool.ParseConfig(uri)
	if err != nil {
		// pgx's reason is left out: its masking of the password is best
		// effort, and a malformed URI is where it fails.
		return nil, ErrInvalidURI
	}
	// pgxpool would otherwise allow a server that never answers 2 minutes.
	if config.ConnConfig.ConnectTimeout == 0 {
		config.ConnConfig.ConnectTimeout = attachConnectTimeout
	}
	pool, err := connect(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("%w: %w. Check that the server is running and reachable at the URI", ErrNotConnected, err)
	}
	return &Instance{Pool: pool, DB: stdlib.OpenDBFromPool(pool), config: config}, nil
}

// attachConnectTimeout limits each connection attempt of Attach when neither
// the URI nor PGCONNECT_TIMEOUT sets connect_timeout. It is a variable so a
// test can shorten it.
var attachConnectTimeout = 30 * time.Second

// connect opens a pool from a copy of config and pings the server once, so a
// URI that leads nowhere is reported here rather than at the first query.
func connect(ctx context.Context, config *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, config.Copy())
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// URI returns the connection string the instance connected with. It
// includes the password, so keep it out of logs. Any pgxpool setting is
// removed, so a client other than pgxpool can read it.
func (inst *Instance) URI() string { return withoutPoolSettings(inst.config.ConnString()) }

// Stop closes DB and Pool, then removes the container if the instance started
// one. If a connection is still in use, Stop does not wait for it: it returns
// an error that matches [ErrConnectionsHeld] and removes the container all the
// same. It can be called again.
func (inst *Instance) Stop(ctx context.Context) error {
	if inst == nil {
		return nil
	}
	return errors.Join(inst.closeClients(), inst.Container.Stop(ctx))
}

// closeClients closes the pool and the DB once, however often it is called,
// and reports a connection the test still holds.
func (inst *Instance) closeClients() error {
	if inst.stopped.CompareAndSwap(false, true) && inst.Pool != nil {
		return closeClients(inst.DB, inst.Pool)
	}
	return nil
}
