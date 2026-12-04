package pgtest_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerapi"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
	"github.com/tophergopher/dbtest/pgtest"
	"github.com/tophergopher/dbtest/postgres"
)

// writeAndRead creates a table through db, writes a row through pool, and
// reads it back through db, so both clients are shown to reach one server.
func writeAndRead(t testing.TB, db *sql.DB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	_, err := db.ExecContext(ctx, "CREATE TABLE people (name text)")
	require.NoError(t, err, "database/sql can create a table")
	_, err = pool.Exec(ctx, "INSERT INTO people VALUES ($1)", "Diana")
	require.NoError(t, err, "the pool can write to it")
	var name string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT name FROM people").Scan(&name), "database/sql reads what the pool wrote")
	assert.Equal(t, "Diana", name, "and both reach the same database")
}

func TestIntegrationRunGivesAConnectedPoolAndDB(t *testing.T) {
	inst := pgtest.Run(t)

	writeAndRead(t, inst.DB, inst.Pool)
	assert.NotNil(t, inst.Container, "the instance has the container it started")
}

func TestIntegrationRunRemovesTheContainerWhenTheTestEnds(t *testing.T) {
	var inst *pgtest.Instance
	ran := t.Run("a test that uses a server", func(t *testing.T) {
		inst = pgtest.Run(t)
		require.True(t, containerExists(t, inst.Container.ID()), "the container runs during the test")
	})
	require.True(t, ran, "the test that uses a server passes, so it has an instance")

	assert.False(t, containerExists(t, inst.Container.ID()), "the container is removed once the test has ended")
	assert.Error(t, inst.Pool.Ping(context.Background()), "and the pool is closed")
	assert.Error(t, inst.DB.Ping(), "and so is the database/sql handle")
}

func TestIntegrationAttachConnectsWithoutStartingAnything(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	c, err := postgres.Start(ctx)
	require.NoError(t, err, "a server to attach to starts")
	t.Cleanup(func() { _ = c.Stop(context.Background()) })

	inst, err := pgtest.Attach(ctx, c.URI())

	require.NoError(t, err, "attaching to a running server succeeds")
	writeAndRead(t, inst.DB, inst.Pool)
	assert.Nil(t, inst.Container, "an attached instance has no container")
	assert.Equal(t, c.URI(), inst.URI(), "and its URI is the one it was given")
	require.NoError(t, inst.Stop(ctx), "stopping it closes the clients")
	again, err := pgtest.Attach(ctx, c.URI())
	require.NoError(t, err, "and leaves the server running")
	assert.NoError(t, again.Stop(ctx), "the second instance stops too")
}

// leaks are the usual ways a test keeps a connection past its end.
var leaks = map[string]func(t testing.TB, inst *pgtest.Instance){
	"pgx rows never closed": func(t testing.TB, inst *pgtest.Instance) {
		_, err := inst.Pool.Query(context.Background(), "SELECT 1")
		require.NoError(t, err, "the query runs")
	},
	"database/sql rows never closed": func(t testing.TB, inst *pgtest.Instance) {
		_, err := inst.DB.QueryContext(context.Background(), "SELECT 1")
		require.NoError(t, err, "the query runs")
	},
	"a transaction never ended": func(t testing.TB, inst *pgtest.Instance) {
		_, err := inst.Pool.Begin(context.Background())
		require.NoError(t, err, "the transaction begins")
	},
}

func TestIntegrationStopReportsAConnectionStillInUse(t *testing.T) {
	server := pgtest.Run(t)
	for name, leak := range leaks {
		t.Run(name, func(t *testing.T) {
			inst, err := pgtest.Attach(context.Background(), server.URI())
			require.NoError(t, err, "a second instance attaches to the server")
			leak(t, inst)

			// A TestMain stops with a context that never ends, so Stop must
			// not wait on the held connection.
			stopped := make(chan error, 1)
			go func() { stopped <- inst.Stop(context.Background()) }()
			select {
			case err := <-stopped:
				assert.ErrorIs(t, err, pgtest.ErrConnectionsHeld, "a connection still held is reported, so the leak can be found")
			case <-time.After(10 * time.Second):
				require.FailNow(t, "Stop waits for a connection the test will never release")
			}
			assert.NoError(t, inst.Stop(context.Background()), "a second Stop returns at once, without the error again")
		})
	}
}

func TestIntegrationStopReportsAHeldConnectionAndStillRemovesTheContainer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	inst, err := pgtest.Start(ctx)
	require.NoError(t, err, "a container starts")
	t.Cleanup(func() { _ = inst.Stop(context.Background()) })
	_, err = inst.Pool.Query(ctx, "SELECT 1")
	require.NoError(t, err, "the query runs")

	err = inst.Stop(ctx)

	assert.ErrorIs(t, err, pgtest.ErrConnectionsHeld, "the held connection is reported")
	assert.False(t, containerExists(t, inst.Container.ID()), "and the container is removed all the same")
}

func TestIntegrationRunFailsTheTestThatHoldsAConnection(t *testing.T) {
	test := &recorder{TB: t}
	inst := pgtest.Run(test)
	_, err := inst.Pool.Query(context.Background(), "SELECT 1")
	require.NoError(t, err, "the query runs")

	test.end()

	assert.True(t, test.Failed(), "a connection held past the test's end fails the test")
	assert.False(t, containerExists(t, inst.Container.ID()), "and the container is removed all the same")
}

func TestIntegrationStopCanBeCalledAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	inst, err := pgtest.Start(ctx)
	require.NoError(t, err, "a container starts")
	t.Cleanup(func() { _ = inst.Stop(context.Background()) })

	require.NoError(t, inst.Stop(ctx), "stopping succeeds")

	assert.False(t, containerExists(t, inst.Container.ID()), "and removes the container")
	assert.NoError(t, inst.Stop(ctx), "a second call is harmless, as from a defer and a cleanup")
}

func TestAttachRefusesAnEmptyURI(t *testing.T) {
	// pgx would fill an empty string in from PG* variables and defaults, and
	// connect to whatever server those name.
	t.Setenv("PGHOST", "127.0.0.1")

	for _, uri := range []string{"", "   "} {
		_, err := pgtest.Attach(context.Background(), uri)

		assert.ErrorIs(t, err, pgtest.ErrInvalidURI, "an unset DATABASE_URL (%q) is reported, not filled in from the environment", uri)
		assert.ErrorIs(t, err, pgtest.ErrNotConnected, "and it matches ErrNotConnected, as mongotest.Attach's does")
	}
}

func TestAttachToNothingIsNotConnected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)

	_, err := pgtest.Attach(ctx, "postgres://someone:hunter2@127.0.0.1:1/app?connect_timeout=2")

	require.ErrorIs(t, err, pgtest.ErrNotConnected, "a server that cannot be reached is reported at once, not on the first query")
	assert.NotContains(t, err.Error(), "hunter2", "and a well-formed URI's password stays out of the error")
}

func TestAttachRefusesAURIItCannotRead(t *testing.T) {
	for _, uri := range []string{
		"postgres://someone:hunter2@127.0.0.1:notaport/app",
		// pgx's own masking stops at the space and quotes "two".
		"host=db user=someone password=hunter two dbname=app",
	} {
		_, err := pgtest.Attach(context.Background(), uri)

		require.ErrorIs(t, err, pgtest.ErrInvalidURI, "a URI pgx cannot read is told apart from a server that cannot be reached")
		assert.ErrorIs(t, err, pgtest.ErrNotConnected, "though it matches ErrNotConnected too, as mongotest.Attach's does")
		assert.NotContains(t, err.Error(), "hunter", "and no part of the password is in the error, so it is safe to log")
		assert.NotContains(t, err.Error(), "two", "not even the part pgx fails to mask")
	}
}

func TestIntegrationStartNamesAPGVariableThatBreaksTheConnectionString(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"unknown service", map[string]string{
			"PGSERVICE":     "nosuch",
			"PGSERVICEFILE": filepath.Join(t.TempDir(), "absent.conf"),
		}},
		{"unreadable timeout", map[string]string{"PGCONNECT_TIMEOUT": "abc"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// t.Setenv forbids t.Parallel, so these run one after the other.
			t.Setenv("PGPASSWORD", "hunter2")
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			t.Cleanup(cancel)

			name := fmt.Sprintf("pgtest-env-%d", time.Now().UnixNano())

			_, err := pgtest.StartWithOptions(ctx, pgtest.DefaultOptions().WithName(name))

			require.ErrorIs(t, err, pgtest.ErrInvalidEnvironment, "a bad PG* variable is reported as the environment's fault")
			assert.NotErrorIs(t, err, pgtest.ErrInvalidURI, "and not as a URI the caller gave")
			assert.NotContains(t, err.Error(), "hunter2", "no value is shown")
			assert.False(t, containerNamed(t, name), "and the container is removed")
		})
	}
}

func TestIntegrationPrintingAnInstanceHidesThePassword(t *testing.T) {
	inst := pgtest.Run(t)

	assert.NotContains(t, fmt.Sprintf("%+v", inst), inst.Container.Password(),
		"logging an instance, or a failed assertion that dumps one, does not show the password")
}

func TestIntegrationStopClosesTheClients(t *testing.T) {
	server := pgtest.Run(t)
	inst, err := pgtest.Attach(context.Background(), server.URI())
	require.NoError(t, err, "a second instance attaches to the server")

	require.NoError(t, inst.Stop(context.Background()), "stopping succeeds")

	assert.Error(t, inst.Pool.Ping(context.Background()), "the pool is closed while the server is still up, so it holds no connection to it")
	assert.Error(t, inst.DB.Ping(), "and so is the database/sql handle")
}

func TestIntegrationStopDoesNotCountRowsOnTheirWayBack(t *testing.T) {
	server := pgtest.Run(t)
	// database/sql closes the Rows of a cancelled context in a goroutine of
	// its own, as it does for a test that queried with t.Context(). Each run
	// gives that goroutine the chance to lose the race.
	for range 5 {
		inst, err := pgtest.Attach(context.Background(), server.URI())
		require.NoError(t, err, "a second instance attaches to the server")
		ctx, cancel := context.WithCancel(context.Background())
		_, err = inst.DB.QueryContext(ctx, "SELECT 1")
		require.NoError(t, err, "the query runs")
		cancel()

		assert.NoError(t, inst.Stop(context.Background()), "Rows that database/sql is closing are not reported as held")
	}
}

func TestAStartWithNoDaemonIsAConnectionFailure(t *testing.T) {
	nowhere, err := dockerapi.New(dockerapi.WithHost("unix:///nonexistent/docker.sock"))
	require.NoError(t, err, "a client for a daemon that is not there can be made")

	inst, err := pgtest.StartWithOptions(context.Background(), pgtest.DefaultOptions().WithDocker(nowhere))
	t.Cleanup(func() { _ = inst.Stop(context.Background()) })

	assert.ErrorIs(t, err, dockerclient.ErrConnectionFailed, "callers can detect an unreachable daemon with errors.Is")
}

func TestRunFailsAndDoesNotSkipWhenTheStartFails(t *testing.T) {
	nowhere, err := dockerapi.New(dockerapi.WithHost("unix:///nonexistent/docker.sock"))
	require.NoError(t, err, "a client for a daemon that is not there can be made")
	test := &recorder{TB: t}
	returned := false

	inGoroutine(func() {
		pgtest.RunWithOptions(test, pgtest.DefaultOptions().WithDocker(nowhere))
		returned = true
	})
	test.end()

	assert.True(t, test.Failed(), "a start that fails fails the test")
	assert.False(t, test.Skipped(), "and never skips it, so a broken setup cannot pass unnoticed")
	assert.False(t, returned, "and ends it, so no caller is handed a nil instance")
}

func TestStoppingANilInstanceDoesNothing(t *testing.T) {
	var inst *pgtest.Instance

	assert.NoError(t, inst.Stop(context.Background()), "a failed start's nil instance can be stopped from a defer")
	assert.NoError(t, (&pgtest.Instance{}).Stop(context.Background()), "and so can an instance with no clients")
}

// pullThenFail is a daemon that lacks the image and then refuses to create
// the container, so a start pulls and fails. Its address is its own, so no
// other test shares its pull.
func pullThenFail(t testing.TB) *dockermock.Mock {
	t.Helper()
	t.Setenv(postgres.EnvImages, "") // CI sets it for the integration tests
	m := &dockermock.Mock{HostFunc: t.Name}
	m.ImageInspectFunc = func(context.Context, string) (dockerclient.ImageInspect, error) {
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}
	creates := 0
	m.ContainerCreateFunc = func(context.Context, string, dockerclient.ContainerConfig) (string, []string, error) {
		creates++
		if creates == 1 {
			return "", nil, dockerclient.ErrNotFound
		}
		return "", nil, errors.New("the daemon refused the create")
	}
	return m
}

// A first run pulls for minutes, so with no logger the test's own log says
// so, and a failed start reports itself in the words of the package that
// started the container.
func TestRunTellsTheTestsLogThatItIsPullingWhenNoLoggerIsSet(t *testing.T) {
	test := &recorder{TB: t}

	inGoroutine(func() { pgtest.RunWithOptions(test, pgtest.DefaultOptions().WithDocker(pullThenFail(t))) })
	test.end()

	require.Len(t, test.logged, 1, "the pull is announced once, and nothing else is logged")
	assert.Contains(t, test.logged[0], "docker.io/library/postgres:18", "naming the image")
	require.Len(t, test.failures, 1, "the failed start fails the test")
	var failed *postgres.StartError
	require.ErrorAs(t, errors.Join(test.errs...), &failed, "the failure is the start error of the package that started the container")
	assert.Equal(t, postgres.OpCreate, failed.Op, "and says the container could not be created")
}

// A caller who set a logger gets every line there, and the test's log stays
// as it was.
func TestRunLeavesTheTestsLogAloneWhenALoggerIsSet(t *testing.T) {
	test := &recorder{TB: t}
	logger := &imageLogger{}
	opts := pgtest.DefaultOptions().WithDocker(pullThenFail(t)).WithLogger(logger)

	inGoroutine(func() { pgtest.RunWithOptions(test, opts) })
	test.end()

	assert.Empty(t, test.logged, "nothing goes to the test's log")
	assert.Contains(t, logger.images(), "docker.io/library/postgres:18", "the logger gets the pulling line")
}

// imageLogger keeps the image of every info line that names one.
type imageLogger struct {
	mu     sync.Mutex
	logged []any
}

func (l *imageLogger) Debug(string, ...any) {}
func (l *imageLogger) Warn(string, ...any)  {}
func (l *imageLogger) Error(string, ...any) {}

func (l *imageLogger) Info(_ string, kv ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == "image" {
			l.logged = append(l.logged, kv[i+1])
		}
	}
}

func (l *imageLogger) images() []any {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]any(nil), l.logged...)
}
