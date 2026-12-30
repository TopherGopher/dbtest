package pgtest_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/pgtest"
	"github.com/tophergopher/dbtest/postgres"
)

// createIn creates a table in a test's database and writes a row to it.
func createIn(t testing.TB, d *pgtest.Database) {
	t.Helper()
	ctx := context.Background()
	_, err := d.DB.ExecContext(ctx, "CREATE TABLE people (name text)")
	require.NoError(t, err, "the test's database takes a table")
	_, err = d.Pool.Exec(ctx, "INSERT INTO people VALUES ('Diana')")
	require.NoError(t, err, "and a row in it")
}

func TestIntegrationDatabaseForGivesEachCallItsOwn(t *testing.T) {
	inst := pgtest.Run(t)

	first, second := inst.DatabaseFor(t), inst.DatabaseFor(t)
	createIn(t, first)

	assert.NotEqual(t, first.Name(), second.Name(), "two calls for the same test get different databases")
	_, err := second.DB.ExecContext(context.Background(), "SELECT * FROM people")
	assert.Error(t, err, "and the second does not see a table made in the first")
}

func TestIntegrationDatabaseForConnectsBothClientsToTheTestsDatabase(t *testing.T) {
	inst := pgtest.Run(t)
	d := inst.DatabaseFor(t)

	var fromDB, fromPool string
	require.NoError(t, d.DB.QueryRowContext(context.Background(), "SELECT current_database()").Scan(&fromDB), "database/sql can query")
	require.NoError(t, d.Pool.QueryRow(context.Background(), "SELECT current_database()").Scan(&fromPool), "the pool can query")

	assert.Equal(t, d.Name(), fromDB, "database/sql is connected to the test's database")
	assert.Equal(t, d.Name(), fromPool, "and so is the pool")
}

func TestIntegrationDatabaseForTakesAnyTestName(t *testing.T) {
	inst := pgtest.Run(t)

	// Each case holds a character a database name cannot keep, is mixed
	// case, or is longer than the server's 63 bytes. None relies on a space, because
	// t.Run turns spaces into underscores.
	for _, name := range []string{
		"v1.5",
		"Orders",
		`a_"quoted"_word`,
		"drop_table;--",
		"a name that is a whole sentence, as long as people really write them in a table of cases",
		strings.Repeat("é", 40),
	} {
		t.Run(name, func(t *testing.T) {
			createIn(t, inst.DatabaseFor(t))
		})
	}
}

func TestIntegrationDatabaseForServesParallelTests(t *testing.T) {
	inst := pgtest.Run(t)

	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			createIn(t, inst.DatabaseFor(t))
		})
	}
}

func TestIntegrationDatabaseForDropsTheDatabaseWhenTheTestEnds(t *testing.T) {
	inst := pgtest.Run(t)

	var name string
	ran := t.Run("a test that writes", func(t *testing.T) {
		d := inst.DatabaseFor(t)
		name = d.Name()
		createIn(t, d)
		require.True(t, databaseExists(t, inst.Pool, name), "the database is there during the test")
	})
	require.True(t, ran, "the test that writes passes, so its database was there")

	assert.False(t, databaseExists(t, inst.Pool, name), "and is dropped once the test has ended")
}

func TestIntegrationDatabaseForReportsAHeldConnectionAndStillDrops(t *testing.T) {
	inst := pgtest.Run(t)
	test := &recorder{TB: t}
	d := inst.DatabaseFor(test)
	_, err := d.Pool.Query(context.Background(), "SELECT 1")
	require.NoError(t, err, "the query runs")

	test.end()

	assert.True(t, test.Failed(), "a connection held past the test's end fails the test")
	assert.False(t, databaseExists(t, inst.Pool, d.Name()), "and the database is dropped all the same")
}

func TestIntegrationDatabaseForReportsNothingOnceTheInstanceIsStopped(t *testing.T) {
	inst := pgtest.Run(t)
	test := &recorder{TB: t}
	createIn(t, inst.DatabaseFor(test))

	// A deferred Stop runs before a test's cleanups, so this is the order a
	// test that starts and stops its own server ends in.
	require.NoError(t, inst.Stop(context.Background()), "the instance stops")
	test.end()

	assert.False(t, test.Failed(), "a database that went with its server is not a failed drop: %v", test.failures)
}

func TestIntegrationDatabaseForSaysWhichPrivilegeIsMissing(t *testing.T) {
	ctx := context.Background()
	inst := pgtest.Run(t)
	_, err := inst.Pool.Exec(ctx, "CREATE ROLE reader LOGIN PASSWORD 'reader' NOCREATEDB")
	require.NoError(t, err, "a role that cannot create databases is made")
	cfg, err := pgx.ParseConfig(inst.URI())
	require.NoError(t, err, "the instance's URI parses")
	reader, err := pgtest.Attach(ctx, fmt.Sprintf("postgres://reader:reader@%s:%d/postgres?sslmode=disable", cfg.Host, cfg.Port))
	require.NoError(t, err, "the role attaches")
	t.Cleanup(func() { _ = reader.Stop(context.Background()) })
	test := &recorder{TB: t}
	returned := false

	inGoroutine(func() {
		reader.DatabaseFor(test)
		returned = true
	})
	test.end()

	require.True(t, test.Failed(), "a database the role may not create fails the test")
	assert.False(t, returned, "and ends it, so no caller is handed a database that is not there")
	assert.Contains(t, strings.Join(test.failures, "\n"), "CREATEDB", "and names the privilege the role needs")
}

func TestIntegrationDatabaseForGivesSubtestsOfALongNameTheirOwn(t *testing.T) {
	inst := pgtest.Run(t)
	long := strings.Repeat("a_long_shared_prefix_", 4)

	for _, name := range []string{long + "first", long + "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			createIn(t, inst.DatabaseFor(t))
		})
	}
}

func TestIntegrationDatabaseForReportsADropThatFails(t *testing.T) {
	ctx := context.Background()
	c, err := postgres.Start(ctx)
	require.NoError(t, err, "a server starts")
	t.Cleanup(func() { _ = c.Stop(context.Background()) })
	inst, err := pgtest.Attach(ctx, c.URI())
	require.NoError(t, err, "an instance attaches to it")
	t.Cleanup(func() { _ = inst.Stop(context.Background()) })
	test := &recorder{TB: t}
	inst.DatabaseFor(test)

	// The server goes away while the instance is still attached.
	require.NoError(t, c.Stop(ctx), "the server is removed")
	test.end()

	assert.True(t, test.Failed(), "a database that could not be dropped fails the test, so it is not left behind unnoticed")
}

func TestIntegrationDatabaseForDropsEvenAfterAnAttachedInstanceStops(t *testing.T) {
	server := pgtest.Run(t)
	inst, err := pgtest.Attach(context.Background(), server.URI())
	require.NoError(t, err, "an instance attaches to the server")
	test := &recorder{TB: t}
	d := inst.DatabaseFor(test)
	createIn(t, d)

	// A Stop deferred in the test runs before the test's cleanups.
	require.NoError(t, inst.Stop(context.Background()), "the attached instance stops")
	test.end()

	assert.False(t, test.Failed(), "the drop succeeds: %v", test.failures)
	assert.False(t, databaseExists(t, server.Pool, d.Name()), "and the database is not left on a server that outlives the instance")
}

func TestIntegrationDatabaseForAfterStopFailsTheTest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	inst, err := pgtest.Start(ctx)
	require.NoError(t, err, "a container starts")
	require.NoError(t, inst.Stop(ctx), "and stops")
	test := &recorder{TB: t}
	returned := false

	inGoroutine(func() {
		inst.DatabaseFor(test)
		returned = true
	})
	test.end()

	assert.True(t, test.Failed(), "asking a stopped instance for a database fails the test")
	assert.False(t, returned, "and ends it, so no caller is handed a database that is not there")
}

func TestIntegrationDatabaseForDropsEvenWhenTheCreateFails(t *testing.T) {
	inst := pgtest.Run(t)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	test := &recorder{TB: t, ctx: ended}

	inGoroutine(func() { inst.DatabaseFor(test) })

	require.NotEmpty(t, test.cleanups, "the drop is registered even though the create failed, so one that timed out is still dropped")
	test.end()

	assert.Len(t, test.failures, 1, "the create's own error fails the test, and dropping a database never created adds none")
}

// attach attaches to a running server and stops the instance when the test
// ends.
func attach(t testing.TB, uri string) *pgtest.Instance {
	t.Helper()
	inst, err := pgtest.Attach(context.Background(), uri)
	require.NoError(t, err, "an instance attaches to the server")
	t.Cleanup(func() { _ = inst.Stop(context.Background()) })
	return inst
}

func TestIntegrationDatabaseURIConnectsToTheTestsDatabase(t *testing.T) {
	ctx := context.Background()
	server := pgtest.Run(t)
	u, err := url.Parse(server.URI())
	require.NoError(t, err, "the instance's URI is a URL")
	query := u.Query()
	query.Set("dbname", "postgres")
	u.RawQuery = query.Encode()
	cfg, err := pgx.ParseConfig(server.URI())
	require.NoError(t, err, "the instance's URI parses")
	keywordValue := fmt.Sprintf("host=%s port=%d user=%s password='%s' dbname=postgres sslmode=disable",
		cfg.Host, cfg.Port, cfg.User, strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(cfg.Password))

	for name, inst := range map[string]*pgtest.Instance{
		"started": server,
		// pgx reads a dbname parameter in place of the path.
		"attached with a URL naming a database twice": attach(t, u.String()),
		"attached with a keyword/value string":        attach(t, keywordValue),
	} {
		t.Run(name, func(t *testing.T) {
			d := inst.DatabaseFor(t)

			conn, err := pgx.Connect(ctx, d.URI())

			require.NoError(t, err, "code that takes a connection string can connect with the URI")
			t.Cleanup(func() { _ = conn.Close(context.Background()) })
			var current string
			require.NoError(t, conn.QueryRow(ctx, "SELECT current_database()").Scan(&current), "the connection can query")
			assert.Equal(t, d.Name(), current, "and reaches the test's database, not the shared one")
		})
	}
}

func TestIntegrationURIConnectsWithoutPoolSettings(t *testing.T) {
	ctx := context.Background()
	server := pgtest.Run(t)
	// Attach with a URI that holds a pgxpool setting, as an application's
	// DATABASE_URL may. URI() must drop it, or pgx.Connect refuses the string.
	u, err := url.Parse(server.URI())
	require.NoError(t, err, "the instance's URI is a URL")
	query := u.Query()
	query.Set("pool_max_conns", "4")
	u.RawQuery = query.Encode()
	inst := attach(t, u.String())
	conn, err := pgx.Connect(ctx, inst.URI())
	require.NoError(t, err, "a client other than pgxpool connects with the URI")
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	var one int
	require.NoError(t, conn.QueryRow(ctx, "SELECT 1").Scan(&one), "the connection works")
}
