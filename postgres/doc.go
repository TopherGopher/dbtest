// Package postgres starts and stops PostgreSQL containers for tests.
//
//	c := postgres.Run(t)
//	db, err := sql.Open("pgx", c.URI()) // import _ "github.com/jackc/pgx/v5/stdlib"
//
// That runs docker.io/library/postgres:18, the official image, waits up to a
// minute until the server answers a login with anything but "starting up",
// and removes the container when the test ends. If PostgreSQL does not
// start, [Run] fails the test. Each start gets a fresh, empty database, with
// a superuser "postgres" whose password is generated for it. The package
// imports no driver: hand [Container.URI] to whichever one you use. For a pgx
// pool and a *sql.DB already connected, use
// github.com/tophergopher/dbtest/pgtest instead.
//
// Outside a test, call [Start] rather than Run, and stop the container
// yourself:
//
//	c, err := postgres.Start(ctx)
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
//	base := postgres.DefaultOptions().WithImage("17")
//	c, err := postgres.StartWithOptions(ctx, base.WithLabel("team", "orders"))
//
// These settings can also come from the environment, so CI can configure a
// whole suite. An option overrides the variable:
//
//	DBTEST_POSTGRES_IMAGE           the image, in any shape WithImage accepts
//	DBTEST_POSTGRES_IMAGES          the image on several registries, comma-separated,
//	                                in the order to pull from them
//	DBTEST_POSTGRES_START_TIMEOUT   how long to wait for the server, such as "90s"
//	DBTEST_PULL_TIMEOUT             how long a pull may take, such as "25m"
//	DBTEST_HOST_IP                  the address the tests reach containers at
//
// A start pulls an image the daemon does not have. When Docker Hub cannot
// serve an official image, because of its rate limit or an outage, the pull
// tries the mirror on Amazon ECR Public. For the default image it then tries
// a copy on ghcr.io. To keep pulls off ghcr.io, pin the image by digest or
// name an image on your own registry. Call [PullImage] in TestMain, so the
// download happens before any test starts.
//
// # Cleaning up
//
// Stop removes the container and its data. A container that is never
// stopped is still removed if the process gets SIGINT or SIGTERM.
// [ReapRunningContainers] removes every container dbtest started in this
// process, MongoDB's included: call it after m.Run in TestMain. SIGKILL
// cannot be handled, so its containers are left running. Every container
// dbtest starts carries the label mongotest=regression, so one command
// finds them all:
//
//	docker rm -fv $(docker ps -aq --filter label=mongotest=regression)
//
// # What is not here
//
// The package has no Exec or RunScript: run SQL through your driver. To look
// inside a container while a test is paused, run
// docker exec -it <name> psql -U postgres.
package postgres
