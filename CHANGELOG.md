# Changelog

What changed in each release, for someone upgrading: what is different, and
what to do if it affects you.

## Unreleased

### dbtest supports the two Go releases the Go team supports

- **Every module's `go` line names the minimum, and no module has a
  `toolchain` line.** dbtest's modules no longer make your `go` command
  download a newer Go. Requiring dbtest, `exporter` included, raises your
  module's `go` line to that minimum at most. CI tests both supported
  releases.

### Files are copied as a stream

- **A `dockerclient.File` can take a `Reader`, so `CopyToContainer` streams a
  file's contents instead of loading them into memory.** Pass an `*os.File` or
  a `*bytes.Buffer`. Existing callers that set `Content` need no change.
- **The size comes from a non-zero `Size`, else the reader's `Len()`, else the
  rest of a regular file.** Any other reader needs `Size`.
- **A bad file is refused before anything is sent,** with an error that matches
  `ErrInvalidArgument`: `Content` and `Reader` both set, a negative `Size`, a
  `Size` with no `Reader`, or a reader whose size cannot be found.
- **A reader that yields more or fewer bytes than its size, or fails, gives a
  `*StreamError` that matches `ErrStream`,** from `CopyToContainer` in both
  clients.
- **A reader is read once, so a copy that has started cannot be retried.** A
  `Read` that blocks forever blocks the copy, because the context cannot
  interrupt it.
- **`dockerclient.StreamFiles` runs an upload from a list of files** and does
  not return until it has stopped reading every `Reader`. Both clients use it.

### pgtest.Attach gives up on a silent server

- **`pgtest.Attach` gives up on a server that does not answer after 30
  seconds,** where it used to wait 2 minutes. A `connect_timeout` in the URI,
  or `PGCONNECT_TIMEOUT`, replaces the 30 seconds, and a deadline on `ctx`
  still ends the wait sooner. If a server of yours needs longer to answer, set
  `connect_timeout`.

### pgtest.Attach's unreadable-URI error matches ErrNotConnected

- **`pgtest.Attach` with an empty URI, or one pgx cannot read, returns an
  error that matches `ErrNotConnected` as well as `ErrInvalidURI`,** as
  `mongotest.Attach` does. The message is unchanged. If you use
  `errors.Is(err, ErrNotConnected)` to mean "the server is not reachable,"
  also check `ErrInvalidURI`, which is not fixed by a retry.

### pgtest names the `PG*` variable that breaks a start

- **`pgtest.Start` and `Run` return `ErrInvalidEnvironment` when a `PG*`
  variable in the environment holds a value pgx cannot use,** such as a
  `PGSERVICE` that names no service. They used to return `ErrInvalidURI`,
  which pointed at a URI the caller never gave. The message lists the `PG*`
  variables that are set, never their values: correct or unset the one that is
  wrong. `Attach` is unchanged. If you check `errors.Is(err, ErrInvalidURI)`
  after `Start`, check `ErrInvalidEnvironment` too.

### `exporter.WriteCSV` refuses a field name that contains a comma

- **`WriteCSV` returns an error that matches `exporter.ErrCommaInFieldName`
  and `ErrExport`.** Before, a field name with a comma produced a CSV with
  the wrong columns: `"a,b"` became two columns, `a` and `b`. If you meant
  two fields, pass two elements, `"a"` and `"b"`. A field whose name
  contains a comma cannot be written as CSV, and `mongoexport` cannot name
  it either; `WriteJSON` exports it.
- **Without `Sort`, documents come in the order the server reads them, which is not specified and can change as documents are written. Call `Sort` when order matters, such as when comparing with a saved file.**

### The exporter is tested against `mongoimport` and `mongoexport`

- **Tests export a collection, load it with `mongoimport` and compare it
  with the original, and compare the exporter's output with
  `mongoexport`'s.** This adds tests only. The guide now says what CSV does
  not keep when read back with `mongoimport`.

### A `TestMain` helper that always stops the server

- **`mongotest`, `mongotestv2` and `pgtest` have `Main(m, use)` and
  `MainWithOptions(m, opts, use)`.** They start the server, pass it to `use`,
  run the tests, stop the server, and return the exit code, so
  `os.Exit(mongotest.Main(...))` cannot skip the `Stop` the way `os.Exit`
  after a deferred `Stop` does. If the server cannot start, they print the
  error and return 1. If it cannot be stopped, they print the error and the
  container's name.
- **"What cannot be cleaned up" now lists the exits that leave containers
  running:** `os.Exit` after a deferred `Stop`, `log.Fatal`, a panic, and
  `go test -timeout`, with the [label command](https://tophergopher.github.io/dbtest/guides/cleanup/#3-the-label)
  that removes what they leave.

### The URI of a TLS container connects on its own

- **`URI()` of a container started with `WithTLS` now ends
  `&tls=true&tlsCAFile=<path>`,** naming a file in the temporary directory
  that holds the container's certificate authority. A client given only the
  URI, such as `mongosh`, a driver in another language or `exporter.New`, now
  connects; `mongotest` and `mongotestv2` no longer set a TLS configuration
  of their own. The file is removed with the container, and a process that is
  killed leaves it behind. `TLSConfig()` still works, and code that passes it
  as well as the URI is unaffected.

### Starts and shutdown that cope with an ended context

- **`ReapRunningContainers` removes containers even if its context has ended,**
  in `mongod` and `postgres`. It takes up to 30 seconds, as `Stop` does, so a
  shutdown can pass a context that a signal has cancelled. Before, it removed
  nothing and stopped tracking the containers. A teardown that ends its
  goroutine, as `t.FailNow` in a logger does, no longer makes
  `ReapRunningContainers` hang.
- **A start whose context ends during the image pull now matches
  `ErrNotReady`,** as it does at every other step. `errors.As` still finds the
  pull's `*StartError` inside the `*NotReadyError`. A pull that fails for its
  own reason is reported as before, and so is one that exceeds its pull
  timeout.
- **A start cut short under a name set with `WithName` logs a warning** that a
  container with that name may exist, with the `docker rm -fv` command that
  removes it. dbtest still removes only a name it generated.

### `Run` says when the image is being pulled

- **With no logger set, `Run` and `RunWithOptions` write the "image is being
  pulled" message to the test's log,** in `mongod`, `postgres`, `mongotest`,
  `mongotestv2` and `pgtest`, so a first run does not look hung.
- **A failed start in `mongotest.Run`, `mongotestv2.Run` and `pgtest.Run` now
  fails the test with the message of `mongod` or `postgres`:** `mongod: cannot
  start MongoDB: ...` or `postgres: cannot start PostgreSQL: ...`. Before,
  the two MongoDB wrappers began `mongotest:` or `mongotestv2:`, and `pgtest`
  gave the bare error. A failure to connect the wrapper's own client now reads
  `mongotest: cannot connect to MongoDB: ...` (`mongotestv2:` in v2). Match
  with `errors.Is` or `errors.As`, not on a prefix. If you match on the old
  prefix, update it.

### The two Docker clients share their tar writer and exit-code wait

- **`dockerclient.WriteTar(w, files)` builds the tar archive that copies
  files into a container,** and **`dockerclient.WaitExecExit(ctx, c, execID)`
  waits for a command's exit code after its output closes.** `dockerapi`
  and `mobyclient` each had a copy; both now call these. Nothing changes for
  a caller of either client.
- **`mobyclient` no longer negotiates the API version inside `ExecCreate`.**
  This removes dead code: Docker's client always knows its version.
- **Release order:** `mobyclient` now calls `WriteTar`, `WaitExecExit` and
  `Demux`, which the last root release lacks. Release the root first, and
  raise `mobyclient`'s required root version, as the release steps in
  `docs/project/contributing.md` already do.

### Both Docker clients report failures the same way

- **A context that ends during a pull is the context's error in both clients,**
  so `errors.Is(err, context.DeadlineExceeded)` is true. `dockerapi` used to
  report a failed pull, and advise checking the image name. `dockerapi` also
  returns the context's error now when the context ends while it reads a
  JSON reply.
- **A failed `mobyclient` pull holds the daemon's message once,** in
  `PullError.Message`. Before, `Error()` printed it twice.
- **`dockerclient.Demux(r, stdout, stderr)` reads the daemon's multiplexed
  stream,** and both clients use it for `ExecStartTo` and `ContainerLogsTo`.
  A stream cut off in the middle of a frame is now an `ErrStream` that wraps
  `io.ErrUnexpectedEOF` with `mobyclient` too. Before, `mobyclient` returned
  no error and dropped the partial frame.
- **`dockerapi` reports a failed dial when starting an exec as
  `dockerclient.ErrConnectionFailed`,** whatever the cause. Before, a cause
  such as a TLS handshake against a plain HTTP port matched no sentinel.
- **`ErrStream` now reads "stream failed" and no longer says "exec",** since
  `Demux` also reads container logs. Match it with `errors.Is`, not by its
  text.
- **A daemon error frame in a stream is cut to 64 KiB** in the error message.

### `Conformance` checks a failed pull and a command's result

- **`dockerclienttest.Conformance` checks a failed pull, and the output and
  exit code of a command.** If you run it against your own implementation
  with a `dockermock.Fake` behind it, set the Fake's `PullFunc` and
  `ExecFunc` to `dockerclienttest.TestPullFunc` and
  `dockerclienttest.TestExecFunc`, as the `dockerclienttest` package doc
  shows. Without them the suite fails.

### A `dockermock.Fake` hook may call the Fake

- **`ExecFunc` and `Processes`, the hook fields a test sets on a `Fake` to
  decide what a command or a process list reports, now run without the
  Fake's lock,** so a hook can call `Containers()` or another method. Before,
  it deadlocked. `CopyArchiveToContainer` also reads the caller's archive
  without the lock now.
- **A `Fake` keeps its own copy of the config and files it is given,** and
  `Containers()` hands back copies that share nothing with it.
- **Set a `Fake`'s fields before first use.** Changing one, such as `Health`,
  while the code under test runs is a data race. The `Fake` doc now says so.

### `dockermock.Fake` answers as a daemon does in four more cases

- **`ContainerCreate` with a name already in use returns an error that
  matches `dockerclient.ErrConflict`,** and creates no container.
- **`ExecCreate`, and so `Exec`, in a container that is not running returns
  an error that matches `dockerclient.ErrConflict`.** A container the Fake
  created is not running until `ContainerStart`. If a test calls `Exec` on a
  `Fake` container it never started, call `ContainerStart` first.
- **Every method that takes a container id also takes its name.**
- **Every method that takes a context returns the context's error, and
  changes nothing, when the context is cancelled or past its deadline.**
- **`dockerclienttest.Conformance` checks all four,** so a client that
  differs from a daemon in one of them fails it.

### `mobyclient` stops waiting for a command when its context ends

- **With `mobyclient`, `Exec` and `ExecStartTo` now return the context's error
  soon after the context is cancelled or passes its deadline,** as `dockerapi`
  does. Before, they waited until the command ended. The command may keep
  running in the container.



### A container for a test in one call

- **`mongod.Run(tb)` and `postgres.Run(tb)` start a container for a test,**
  and remove it when the test ends. A failed start fails the test, and so
  does a container that cannot be removed. `RunWithOptions` is `Run`
  with the options `StartWithOptions` takes. Use them instead of `Start` plus
  `t.Cleanup`, which drops the error from `Stop`. They take a `testing.TB`,
  so a benchmark or a fuzz target can call them too.
- **`mongod` and `postgres` now import `testing`.** This adds no
  command-line flags to a program that imports them.

### `dockerclienttest` factories take `testing.TB`

- **`dockerclienttest.Factory` is now `func(tb testing.TB) dockerclient.Client`,
  and `BenchFactory` is another name for it,** so one function serves both
  `Conformance` and `Benchmarks`. A factory that takes `*testing.T` or
  `*testing.B` no longer compiles: change its parameter to `testing.TB`.

### An image named without a version runs `latest`, and `WithVersion` names a version

- **Changed in `mongod`: an image named without a version now runs its
  `latest` tag.** That is what a name with no tag means to Docker, and what it
  already means in `postgres`. Before, `WithImage("mongo")` ran `mongo:8.0`.
  A start that names no image still runs `docker.io/library/mongo:8.0`, and
  `WithImage("7.0")` still runs `mongo:7.0`. If you relied on a name meaning
  8.0, write `WithImage("mongo:8.0")` or `WithVersion("8.0")`, or leave the
  option out. If you passed a known image by itself, name its version:
  `WithMongoImage(mongod.ImageCommunity)` now runs `latest`, so write
  `WithMongoImage(mongod.ImageCommunity.WithVersion("8.0-ubi9"))`. This
  covers `MONGOTEST_IMAGE`, and entries of `MONGOTEST_IMAGES`, that name no
  version too.
- **`WithVersion(version, registries...)` in `mongod` and `postgres`** names
  a tag, such as `"7.0"` or `"pg17"`, or a digest, written `sha256:` followed
  by 64 hex digits, and optionally the registries to pull from. A registry is
  a host and an optional path, such as `ghcr.io/tophergopher/dbtest`; the
  image's Docker Hub path is added after it. With no registries, a pull asks
  the registries `WithImage` does. With some, it asks exactly those, in the
  order given, and nothing else, in every round: a round asks each registry
  once, and a pull repeats rounds until one provides the image. That is the
  option form of `MONGOTEST_IMAGES` and `DBTEST_POSTGRES_IMAGES`.
  `mongotest`, `mongotestv2` and `pgtest` get the method too, because their
  `Options` type is the same. Invalid arguments are refused before anything
  starts, with an error that matches `dockerclient.ErrInvalidArgument`. An
  empty version also matches the new `ErrEmptyVersion` of each package.
- **Changed in `postgres`: a version given before an image now applies to
  it.** `WithImage("17").WithImage("postgis/postgis")` used to run
  `postgis/postgis`, at `latest`. It now runs `postgis/postgis:17`, as
  `mongod` already did. To run `latest`, leave out the earlier version.
- **A tag given to `WithImage` carries over to a later `WithImage` that names
  none,** in `mongod` and `postgres`.
  `WithImage("postgres:17-alpine").WithImage("pgvector/pgvector")` runs
  `pgvector/pgvector:17-alpine`. To run another tag, name it in the later
  call.
- **A version written with a leading `v`, such as `"v8"` or `"v17"`, is
  refused** by `WithImage` and `ParseMongoImage` in `mongod`, and by
  `WithImage` in `postgres`. It was read as an image name, and the pull
  failed. Write it without the `v`. The same holds for the variables that
  give an image. A `mongod.MongoImage` value is not checked.
- **`ParseMongoImage("")` returns an error that names `ParseMongoImage`,**
  not `WithImage`. It still matches `mongod.ErrEmptyImage`.

### Pulls ask every registry, in a random order, until the image arrives

The same image is on Docker Hub, on a mirror (Amazon ECR Public for official
images such as `mongo` and `postgres`, quay.io for `mongodb/` images), and as
a copy on ghcr.io. A pull used to try Docker Hub first and fall back to the
others. Now it treats them as equals.

- **A pull asks each registry once, in a random order, then again in a new
  order, until one provides the image or its pull timeout ends.** Each wait
  between rounds is random, under a limit that starts at two seconds and
  doubles each round, up to two minutes. A pull stops early only when the
  Docker daemon cannot be reached or no registry has the image. A registry
  that does not have the image, or refuses it for good, such as a private
  one, is not asked again in that pull.
- **`WithPullInOrder()` asks them in a fixed order every round,** in
  `mongod` and `postgres`: the registry the image names, then Docker Hub, its
  mirror and ghcr.io. For an image named on Docker Hub, as the defaults are,
  Docker Hub is then always asked first.
- **An image named on ECR Public, quay.io or ghcr.io is pulled from every one
  of them too,** since they serve the same image. Before, it was pulled from
  the registry it names alone. An image on any other registry, such as your
  own, is still pulled from there alone, as is each entry of
  `MONGOTEST_IMAGES` or `DBTEST_POSTGRES_IMAGES`. To pull from one registry
  only, make it the only entry of that variable, or name an image on your own
  registry.
- **A rate limit's refusal is no longer remembered between pulls.** Before, a
  registry whose rate limit refused a pull was skipped for five minutes. Now
  every pull asks again.
- **Before asking any registry, a pull checks whether the daemon already has
  the image under any of its names,** so a copy an earlier run pulled under a
  mirror's name is used without pulling.
- **Each attempt goes to the logger set with `WithLogger`:** the image, the
  registry, the round, and what happened. So does the start of a pull, and a
  call that joins a pull already under way.
- **A pull that every registry keeps refusing ends at its pull timeout** as
  a timeout error, which matches both `context.DeadlineExceeded` and the
  refusals, such as `dockerclient.ErrRateLimited`.
- **`mongod.DefaultPullTimeout` and `postgres.DefaultPullTimeout` are now
  nine minutes, down from ten,** so that a pull that keeps failing returns
  its error before `go test`'s default `-timeout` of ten minutes ends the
  test binary. To wait longer, pass a longer `WithPullTimeout` or set
  `DBTEST_PULL_TIMEOUT`, and pass a `-timeout` above it, such as
  `go test -timeout 30m ./...`.

### The pull timeout can come from the environment

- **`DBTEST_PULL_TIMEOUT` sets the pull timeout for `mongod` and `postgres`,**
  as a Go duration such as `25m`, so CI can allow longer without changing
  code. `WithPullTimeout` overrides it. A value that is not a positive
  duration is refused before anything starts, with an error that matches
  `dockerclient.ErrInvalidArgument`.

### The pull order can come from the environment

- **`MONGOTEST_IMAGES` and `DBTEST_POSTGRES_IMAGES` name the same image on
  several registries,** comma-separated, in the order a pull tries them every
  round, such as
  `ghcr.io/tophergopher/dbtest/library/mongo:8.0,docker.io/library/mongo:8.0`.
  Nothing else is tried, not even a mirror or a copy on ghcr.io, and a
  missing image at one entry moves on to the next. They are read only when no
  option names an image; for mongod, that includes a version. Setting one
  alongside `MONGOTEST_IMAGE` or `DBTEST_POSTGRES_IMAGE` is refused with an
  error that matches `dockerclient.ErrInvalidArgument`.

### Every image this project uses has a copy on ghcr.io

- **ghcr.io holds a copy of every image the packages pull by default or this
  project's tests use,** such as `mongo:4.4`, `mongo:7.0` and
  `postgres:17`. Each copy keeps its Docker Hub path and digest:
  `library/mongo:8.0` becomes
  `ghcr.io/tophergopher/dbtest/library/mongo:8.0`. A pull asks ghcr.io only
  for those images. `Image()` returns the ghcr.io name when ghcr.io provided
  the image. When a moving tag such as `mongo:8.0` gets a new build, its copy
  can lag Docker Hub by half a day or more, since the copy job runs twice a
  day.

## v0.4.0

### PostgreSQL containers

Nothing changes for code that starts only MongoDB, except the two Docker
error messages at the end of this section.

- **`github.com/tophergopher/dbtest/pgtest` gives a test a PostgreSQL
  server and two clients, already connected:** `pgtest.Run(t)` returns an
  instance whose `DB` is a `*sql.DB` through pgx's driver and whose `Pool`
  is pgx's own pool. The two share one pool of connections. `Start`, `Attach` and
  `DatabaseFor` work as in `mongotest`. `DatabaseFor` creates a database
  for each test and drops it at the end. It is its own module, so only its
  callers download pgx (`github.com/jackc/pgx/v5`, v5.13.0 or later). Its
  version always matches the other dbtest modules'.
- **A pgtest `Database` has a `URI()`** for code that takes a connection
  string, such as a migration tool. It returns the instance's connection
  string changed to name the test's database, in the form the instance
  was given: a URL or a keyword/value string. It holds the password if that
  string does, so keep it out of logs.
- **A connection still in use when a pgtest test ends fails the test,**
  with an error that matches `pgtest.ErrConnectionsHeld`. `Stop` returns
  the same error rather than wait for the connection, and removes the
  container all the same.
- **`github.com/tophergopher/dbtest/postgres` starts PostgreSQL** and
  returns its connection string: `postgres.Start(ctx)`, then
  `sql.Open("pgx", c.URI())` or `pgxpool.New(ctx, c.URI())`. It runs
  `docker.io/library/postgres:18`. The container carries the label
  `mongotest=regression`, like every dbtest container. The package is in
  the root module, so your module gains no dependency.
- **The process-wide controls cover both databases.**
  `mongod.ReapRunningContainers` also removes PostgreSQL containers,
  `mongod.DisableSignalHandler` also covers them, and
  `mongod.SetMaxConcurrentStarts` counts them toward the same limit. The
  functions of the same names in `postgres` do the same.
- **Two Docker errors give better advice.** A pull that finds no such image
  or tag says to check the image's name and tags. A create whose container
  name is taken says to remove the old container with `docker rm -f`.

### Tests on driver v2 get a package of their own

Nothing changes for code on driver v1.

- **`github.com/tophergopher/dbtest/mongotestv2` gives a test a connected
  client of MongoDB's Go driver v2** (`go.mongodb.org/mongo-driver/v2`, at
  v2.10.0 or later). It has the same API as `mongotest`. It is its own
  module, so a caller on driver v2 builds no part of driver v1. Its version
  always matches the other dbtest modules'.
- **Import `bson` from driver v2 too.** A v1 `bson` value passed to a v2
  client compiles, but is stored as the wrong type or refused.

### The exporter moves to `github.com/tophergopher/dbtest/exporter`

The exporter works with either driver, but its old path, under `mongotest`,
suggested it needed driver v1. Its API is unchanged.

- **Import `github.com/tophergopher/dbtest/exporter`** in place of
  `github.com/tophergopher/dbtest/mongotest/exporter`, then run
  `go mod tidy`.
- **The old path is deprecated, and v0.4.0 is its last version.** Later
  fixes go to the new path only. It forwards to the new package, so
  existing code keeps building. Its `ErrExport` is the new package's, so
  `errors.Is` matches either. `go get` warns that it is deprecated.

### Data can be kept between runs

Nothing changes unless you use the new option, or read the replica set
member's address from the server.

- **`WithNamedVolume(name)` keeps mongod's data in a Docker volume** that a
  later start with the same name finds again. `Container.Volume()` returns
  the name. Nothing in dbtest removes the volume; remove it with
  `docker volume rm <name>`. `Stop` shuts mongod down cleanly first, so the
  volume keeps the last writes.
- **A start with a volume can fail in new ways,** each before the caller's
  first command:
  - `ErrEmptyVolumeName`, or `ErrInvalidArgument` for a name that is not a
    volume name, such as a host directory.
  - `ErrVolumeNeedsCredentials` where the start would generate a password,
    which the volume could not keep. Pass `WithAuth` or `WithoutAuth`.
  - `ErrVolumeCredentialsChanged` when the volume holds credentials other
    than the ones given.
  - `ErrUnsupportedForImage` for Atlas Local.
- **The member of a replica set from `WithReplicaSet` is now
  `localhost:27017`** instead of the container's hostname, so a new container
  on a kept volume becomes primary again. Connections are not affected,
  because the URI carries `directConnection=true`. If your code reads the
  member's address from `hello` or `rs.conf()`, it now sees
  `localhost:27017`.
- **`dockerclient.HostConfig` has a `Volumes` field** of `VolumeMount`
  values, which mount named volumes. `Validate` refuses a name that is not a
  volume name, such as a host directory, with `ErrInvalidArgument`.
- **`ContainerExitedError` has an `Advice` field,** which names what to try,
  such as giving parallel tests their own volume names.

### Starting Atlas Local waits for its final mongod

Nothing needs to change in your code.

- **`mongod.Start` no longer returns while the temporary mongod of Atlas
  Local (`mongodb/mongodb-atlas-local`) is still answering.** The image's
  health check can pass for a moment before that mongod stops. A connection
  your test opened at that moment was dropped soon after, with an error that
  did not point to the start.
- **Starting Atlas Local takes a few seconds longer.** Once its health check
  passes, the start waits a few seconds and asks mongod again on the same
  connection. Only images that declare a health check wait; the official
  `mongo` image and MongoDB's community and enterprise images declare none.

### Invalid-argument errors capitalise their advice

- **The sentence that says what to do in a `dockerclient.InvalidArgumentError`
  now starts with a capital letter,** as it already did in every other
  error. For example, `… the image is required. set Image …` is now
  `… the image is required. Set Image …`.
- If you compare an error's message text, use `errors.Is` or the error's
  fields, such as `InvalidArgumentError.Fix`, instead.

### Starts beyond a limit wait their turn

- **At most 8 containers per CPU now start at once in a process, and further
  starts wait their turn.** This covers `mongod.Start` and `mongotest.Run`.
  Before, a suite that started dozens of containers at once got
  `ErrNotReady` from most of them.
- A start counts against the limit until it returns, so the limit caps how
  many containers are starting, not how many are running.
- The wait counts against the context you pass to the start, not against
  the start timeout (`WithStartTimeout`). A context with a short deadline can
  now end while the start waits; give it a later deadline. `mongotest.Run`
  passes the test's context, which has no deadline, so only `go test
  -timeout` bounds its wait.
- `mongod.SetMaxConcurrentStarts(n)` sets the limit to n starts in total,
  not per CPU, and returns the previous limit.
- When a start runs out of time, its error says how many containers were
  starting at once. When the limit was reached, it advises lowering the
  limit instead of suggesting the address may be wrong.

### Tests in a container reach mongod on their own network

- **When your tests run in a container on the Docker daemon dbtest uses,
  `mongod.Start` now puts mongod on the test container's network and
  publishes no port.** `Container.Host()` is mongod's address on that
  network, and `Container.Port()` is 27017. Before, the port was published
  on every interface of the Docker host and reached through the default
  gateway. Other containers on that network can connect, so mongod still
  gets a generated password, which `URI()` includes.
- If you set `WithHostIP`, `DBTEST_HOST_IP`, `WithPort` or `WithTLS`, mongod
  is published on a host port as before. `WithPort` is also the way to get
  a port you can reach from outside the container, for example from a
  laptop running a devcontainer.
- If containers on your network cannot reach each other (`icc=false`), the
  start times out with `ErrNotReady`. Its error names the address to set
  instead, such as `172.17.0.1`: set `WithHostIP("172.17.0.1")` or
  `DBTEST_HOST_IP=172.17.0.1`.
- A `dockermock.Mock` passed with `WithDocker` now gets one more
  `ContainerInspect` call before the create, for the test's own container,
  when the tests run in a container. If it fails, the start publishes a port
  as before. A mock that answers inspect calls in order must allow for it,
  or set one of the options above.
- `dockerclient.HostConfig` gains `NetworkMode`, and
  `dockerclient.NetworkSettings` gains `Networks`. `dockerapi`, `mobyclient`
  and the `dockermock` fake set them. If you implement `dockerclient.Client`
  yourself, send `NetworkMode` on create and report `Networks` on inspect:
  the conformance suite in `dockerclient/dockerclienttest` now checks both.
  Against a real daemon, create a network named
  `dockerclienttest.TestNetwork` first.

### Tests that share a server each get a database of their own

Only code that names a database after `t.Name()` needs to change.

- **`Instance.DatabaseFor(t)` is new.** It returns a new database that only
  that test uses, and drops it when the test ends. The name is built from the
  test's name, with anything but letters, digits, `-` and `_` replaced, cut to
  fit the server's limit. It ends in a random part, so no two tests share one.
- **If you name a database after `t.Name()`, as the guides used to show, call
  `DatabaseFor` instead.** The server refuses such a name if the test's name
  holds a dot, a `$` or a double quote, or is longer than 63 bytes.
- **The guides now show one server for a whole package,** started in
  `TestMain`: see
  [A container per package](https://tophergopher.github.io/dbtest/guides/parallel-tests/#a-container-per-package).

### A pull tries a mirror when Docker Hub stays down

Nothing needs to change in your code or settings.

- **A pull now tries the image's mirror when Docker Hub is still down after
  about a minute of retries.** Before, only Docker Hub's rate limit sent it
  there. The mirrors have not changed: Amazon ECR Public for a Docker official
  image, and `quay.io/mongodb` for an image under `mongodb/`.
- **A pull that ECR Public refuses with "Data limit exceeded" now matches
  `dockerclient.ErrRateLimited`,** like other registries' rate limits.
- **A registry is skipped for five minutes only after its rate limit refuses
  a pull.** Before, a mirror that failed for any reason was skipped for five
  minutes, so a mirror that was briefly down could not be used again.

### A daemon that cannot be reached or trusted is a connection failure through either client

- **Through `mobyclient`, a refused or timed-out connection, a socket with no
  daemon behind it, or a socket you do not have permission to use now
  matches `dockerclient.ErrConnectionFailed`,** as it already did through
  `dockerapi`. Before, it matched `ErrDaemonResponse`. A socket you do not
  have permission to use also matches `fs.ErrPermission`, and its message
  gives the same fix as `dockerapi`'s.
- **A daemon certificate the client does not trust now matches
  `ErrConnectionFailed` through either client.** Examples are a certificate
  not signed by the CA in `DOCKER_CERT_PATH`, or one that names another
  host. Before, it matched `ErrDaemonResponse`. The message says what to
  check, and `errors.As` still finds the `x509` error.

If you check for `ErrDaemonResponse` to catch these, check for
`ErrConnectionFailed` instead.

### A docker context's TLS files are used

- **When the daemon is found through a docker context that has TLS files,
  either client now reaches it over TLS with them,** as the `docker` CLI
  does. A context has TLS files when it was made with, for example,
  `docker context create remote --docker "host=tcp://build-host:2376,ca=ca.pem,cert=cert.pem,key=key.pem"`.
  You no longer need `DOCKER_TLS_VERIFY` and `DOCKER_CERT_PATH` for it, and
  they are ignored when the context has TLS files.
- **The daemon's certificate is always verified, even when the context was
  made with `skip-tls-verify=true`,** which the `docker` CLI honours.
  Skipping it would let anyone on the network pose as the daemon. A context
  made with `skip-tls-verify=true`, a `tcp://` address and no TLS files is
  refused with `ErrInvalidArgument` before anything is sent, rather than
  sent plain HTTP, unless `DOCKER_TLS_VERIFY` turns TLS on.
- **`dockerclient.ResolveDaemon` is new, and `ResolveHost` is deprecated.**
  `ResolveDaemon` returns the daemon's address and the docker context's TLS
  directory together, from the same configuration. When the directory is
  empty, take TLS settings from `DOCKER_TLS_VERIFY` and `DOCKER_CERT_PATH`.
  If you implement `dockerclient.Client` yourself, call it in place of
  `ResolveHost` so that your client uses the context's TLS files too.

If you set `DOCKER_CERT_PATH` to files other than the context's, the
context's files are now used: fix the context, or set `DOCKER_HOST` so that
no context is used. If your context relies on `skip-tls-verify`, the
client now fails, with `ErrConnectionFailed` or, when the context has no TLS
files, `ErrInvalidArgument`: add the daemon's CA to the context as `ca=`.

### Errors say more precisely what went wrong with the daemon

- **Plain HTTP sent to a daemon that accepts only TLS now matches
  `ErrConnectionFailed` through either client,** and the message says how
  to turn TLS on. This happens with, for example, `DOCKER_HOST=tcp://host:2376`
  and no `DOCKER_TLS_VERIFY`. Before, it matched no sentinel, or
  `ErrDaemonResponse` when the port answered with TLS rather than HTTP, and
  the message suggested a malformed request or an API version mismatch.
- **TLS sent to a daemon that speaks plain HTTP now matches
  `ErrConnectionFailed` through either client,** and the message says how
  to turn TLS off or use the daemon's TLS port. Before, it matched
  `ErrDaemonResponse` or no sentinel.
- **A connection that breaks partway through a request, with a broken pipe
  or a reset, now matches `ErrDaemonResponse`, not `ErrConnectionFailed`.**
  Something answered, so the message no longer says to start the daemon. It
  says to check that the daemon is still running and retry.
- **A 403 from a proxy in front of the daemon, such as
  `tecnativa/docker-socket-proxy`, sets the new `StatusError.FromProxy`
  field.** The message names the refused request and the proxy settings
  that allow it, instead of quoting the proxy's HTML page and suggesting
  `docker login`. It still matches `ErrUnauthorized`. A refusal with an
  HTML page, an empty body or JSON counts; one in plain text cannot be told
  from the daemon's own message, so it does not.

If you branch on `ErrConnectionFailed` to tell the user to start Docker, a
connection broken partway through a request now arrives as
`ErrDaemonResponse` instead.

## v0.3.0

### The modules are renamed to `github.com/tophergopher/dbtest`

The name now fits the other databases that are planned. Everything in v0.3.0
is new since v0.2.9. Change your imports, then run `go mod tidy` to drop the
old module:

| Before | After |
| --- | --- |
| `github.com/tophergopher/mongotest` | `github.com/tophergopher/dbtest/mongotest` |
| `github.com/tophergopher/mongotest/mongod` | `github.com/tophergopher/dbtest/mongod` |
| `github.com/tophergopher/mongotest/dockerclient`, `/dockerapi`, `/dockermock` | `github.com/tophergopher/dbtest/dockerclient`, `/dockerapi`, `/dockermock` |
| `github.com/tophergopher/mongotest/mobyclient` | `github.com/tophergopher/dbtest/mobyclient` |
| `github.com/tophergopher/mongotest/exporter` | `github.com/tophergopher/dbtest/mongotest/exporter` |

- **The `mongotest` package keeps its name,** and its API is as the entries
  below describe. It is now a module of its own, so the root module no longer
  requires MongoDB's Go driver. Code that uses only `mongod` or the Docker
  clients needs `github.com/tophergopher/dbtest`.
- **`MONGOTEST_HOST_IP` is now `DBTEST_HOST_IP`,** and `mongod.EnvHostIP`
  holds the new name. It is the only variable renamed, because it is the only
  one that is not specific to MongoDB. The old name is no longer read, so a CI
  setting that uses it is ignored without an error. Rename it.
- **Unchanged:** `MONGOTEST_IMAGE`, `MONGOTEST_START_TIMEOUT`, the
  `mongotest=regression` label, the `mongotest-` container name prefix and the
  default username `mongotest`.
- `dockerapi`'s default user agent is now `dbtest-dockerapi/1`, and the
  reaper's messages begin with `dbtest:`.
- The old path, `github.com/tophergopher/mongotest`, gets no releases after
  v0.2.9.

### A program that handles SIGINT and SIGTERM itself can turn off the `mongod` package's signal handler

- **`mongod.DisableSignalHandler()`** turns off the `mongod` package's
  signal handler. That handler removes the containers on SIGINT or SIGTERM
  and then ends the process with the same signal, so a program's own
  shutdown never runs. After calling `DisableSignalHandler`, call
  `mongod.ReapRunningContainers` from your own shutdown, or containers are
  left running. Nothing changes if you do not call it.

### mobyclient finds the daemon as the docker CLI does

- **`mobyclient.New()` and `FromEnv()` now find the daemon as the docker CLI
  does,** unless you pass `WithHost` or `WithMobyClient`: `DOCKER_HOST`, then
  the docker context, then the first Docker or Podman socket that answers. `dockerapi` finds the same daemon. Before, `FromEnv`
  took the address from `DOCKER_HOST` alone, and `New()` ignored the
  environment and used the platform default.
- **`New()` now reads `DOCKER_API_VERSION` and, for a `tcp://` daemon,
  `DOCKER_TLS_VERIFY` and `DOCKER_CERT_PATH`,** whether the address is passed
  with `WithHost` or found. When `DOCKER_TLS_VERIFY` is set and
  `DOCKER_CERT_PATH` is not, the certificates come from the Docker config
  directory, as with the docker CLI.
- **`DOCKER_CERT_PATH` without `DOCKER_TLS_VERIFY` no longer turns on TLS,**
  as with `dockerapi` and the docker CLI. Before, `FromEnv` used TLS without
  checking the server's certificate. Set `DOCKER_TLS_VERIFY=1` to use TLS.
- **`New()` can now fail where it did not:** a broken `config.json`, a
  `DOCKER_CONTEXT` that does not exist, or a bad `DOCKER_API_VERSION` or
  `DOCKER_CERT_PATH`. Each error matches `dockerclient.ErrInvalidArgument`,
  and its `Argument` names the setting to fix.
- **If `New()` now reaches a different daemon,** pass `WithHost` with the
  address you want. To use the moby client's own discovery, build it with
  `client.New(client.FromEnv)` and pass it to `WithMobyClient`.
- **On Windows the two clients reach different endpoints.**
  `mobyclient` opens Docker's named pipe. `dockerapi`, which cannot, tries
  Docker Desktop's TCP endpoint and then a podman machine socket.
- **New: `dockerclient.ResolveHost`** returns the daemon address both clients
  start from, and **`dockerclient.ConfigDir`** the Docker config directory,
  for anyone writing a client of their own.

### `mongod.Start` no longer reads mongod's flags from the container's process list

- **A mongod whose flags are set in a configuration file now starts.**
  `Start` used to read mongod's command line, and refused a mongod whose
  `--auth` it could not see.
- **A container created with credentials is now checked by sending mongod a
  command that needs them, without giving them.** A mongod that answers may
  be the image's set-up mongod, so `Start` keeps waiting. If it still answers
  when the start timeout ends, `Start` removes the container and returns an
  error matching both `ErrAuthNotEnforced` and `ErrNotReady`. Before, it
  returned `ErrAuthNotEnforced` at once.
  `AuthNotEnforcedError`'s message has changed; match the error with
  `errors.Is`, not its text.
- **A start can now end in `ErrNotReady` because mongod never said whether it
  enforces the credentials,** such as a mongod shutting down for the whole
  start timeout.
- **`ErrLoopbackOnly` is deprecated.** Nothing returns it. A mongod that
  listens only on the container's loopback now ends in `ErrNotReady`, with
  nothing answering at the address. It will be removed in the next release
  that breaks compatibility.
- **A daemon or socket proxy that refuses to list a container's processes**
  no longer stops a start.

### dbtest needs Go 1.26 or newer

- **Every module declares `go 1.26`,** the oldest release the Go team still
  supports; v0.2.9 declared `go 1.18`. Requiring dbtest, even only for
  tests, raises your module's `go` line to no more than that.

### A rate-limited pull comes from a mirror

- **When Docker Hub's rate limit refuses a pull,** a Docker official image
  such as `mongo` is pulled from Amazon ECR Public instead. An image under
  `mongodb/` is pulled from `quay.io/mongodb`. Nothing has to be set.
- **Before, such a pull failed** with `dockerclient.ErrRateLimited`. Now it
  fails only when the mirror fails too. That error carries both failures,
  and still matches `dockerclient.ErrRateLimited`.
- **The container runs the image under the mirror's name,** which
  `Container.Image` returns. A test that compares `Container.Image` with the
  name it asked for may now see the mirror's name. `Container.MongoImage`
  still returns the image asked for.

### `mongod.UnresolvedHostError`'s message no longer begins with `mongod:`

- The type, `ErrUnresolvedHost` and `EnvHostIP` are unchanged. Code that
  matched the message text should use `errors.Is(err, mongod.ErrUnresolvedHost)`.

### Start errors no longer begin with `mongod:`

- **`StartError`, `NotReadyError`, `UnpublishedPortError` and
  `AuthNotEnforcedError`** no longer begin with `mongod:`. `NotReadyError` says "the caller's context" rather
  than "the context passed to Start". `ErrNotReady`'s own text is now "the
  container did not become ready in time". Errors about options still begin
  with `mongod:`.
- The types, their fields, the `Op` constants and the sentinels are
  unchanged, so `errors.Is` and `errors.As` match as before; match with
  them, not the text. `%T` prints the types as `*container.StartError`,
  `*container.NotReadyError` and `*container.UnpublishedPortError`.
- **A start that ends with mongod still not enforcing its credentials** no
  longer advises a longer start timeout; the error says what to do instead.

### `mongod.ContainerExitedError`'s message no longer begins with `mongod:`

- It now begins with `container <name>`, and `ErrContainerExited`'s text
  says "before the server in it was ready" rather than "before mongod was
  ready". The type, its fields and `ErrContainerExited` itself are
  unchanged, so `errors.Is` and `errors.As` match as before. Code that
  matched the message text should use `errors.Is(err, mongod.ErrContainerExited)`.
- `%T` prints the error's type as `*container.ExitedError`.
- When the container's output is empty, the message used to suggest a flag
  or replica set name that mongod rejects. Now it says whether the container
  wrote nothing or its log could not be read, and why.

### The `mongotest` package is rebuilt on the new `mongod` package

- **New entry points.** `mongotest.Run(t)` starts a container, connects a
  client of the official MongoDB Go driver (v1, at v1.17.10 or later), and
  removes the container when the test ends. `RunWithOptions` takes options.
  `Start` and `StartWithOptions` work outside a test. `Attach` connects to a
  server you already run. Each returns an `*Instance`, which embeds
  `*mongo.Client`.
- **The exported names from v0.2.9 are removed.** They existed for
  easymongo, a MongoDB library whose tests used them, which dbtest no longer
  supports. v0.2.9's `TestConnection` embedded an easymongo connection;
  `Instance` embeds the driver's client, so `conn.D("db").C("coll")` becomes
  `inst.Database("db").Collection("coll")`, `conn.MongoDriverClient()` becomes
  `inst.Client` and `conn.MongoURI()` becomes `inst.URI()`. Every other
  removed name, and what replaces it, where `inst` is the `*Instance`:

  | Removed | Use instead |
  | --- | --- |
  | `TestConnection` | `Instance` |
  | `NewTestConnection(true)`, `EasyMongoWithContainer` | `Run(t)` in a test, or `Start(ctx)` |
  | `NewTestConnection(false)` | `Attach(ctx, "mongodb://127.0.0.1:27017")`, the server it always connected to |
  | `NewReplicaSetContainer(name)` | `StartWithOptions(ctx, DefaultOptions().WithReplicaSet(name))` |
  | `MongoClientWithContainer(f)`, which called `f` with a client | `Run(t).Client` |
  | `KillMongoContainer()` | `inst.Stop(ctx)` |
  | `MongoContainerID()` | `inst.Container.ID()`; `Container` is nil for an instance from `Attach` |
  | `RunMongoScriptOnContainer(js)` | `inst.Container.RunScript(ctx, js)`; when the script fails, its output is in the `*mongod.ScriptError` |
  | `ExecCommandInMongoContainer(cmd)` | `inst.Container.Exec(ctx, cmd...)`; check `ExitCode`, because a non-zero exit is no longer an error |
  | `GetAvailablePort()` | Nothing: Docker chooses the port |
  | `ReapRunningContainers()` | `mongod.ReapRunningContainers(ctx)`, which now returns an error |
  | `GenerateCARoot()` | `DefaultOptions().WithTLS()`, which makes the certificates |
  | `ErrFailedToConnectToDockerDaemon` | `dockerclient.ErrConnectionFailed` |
  | `ErrMongoContainerAlreadyRunning` | `dockerclient.ErrConflict` |
  | `ErrNoAvailablePorts` | Nothing: only `GetAvailablePort` returned it |

- **`DatabaseExporter` is removed.** It moves to its own module,
  `github.com/tophergopher/dbtest/mongotest/exporter`, which writes to any
  `io.Writer`; its [guide](https://tophergopher.github.io/dbtest/guides/exporting-data/#moving-from-databaseexporter)
  has a table for migrating. `ErrNotImplemented`, `MongoTestError` and `NewMongoTestError` go with
  it.
- **The default image is `mongo:8.0`,** not `mongo:latest`. Set
  `MONGOTEST_IMAGE` or `WithImage` to run another.
- **Replica sets and scripts use `mongosh`,** so they work on every current
  image. Before, they needed the legacy `mongo` shell, which images from
  MongoDB 6.0 do not have.
- **A replica set takes the name you give it.** Before, only `"cf"` worked.
- **Scripts return standard output, trimmed.** Before, they returned standard
  output and standard error together.
- **The `mongotest` package writes nothing to standard output or standard error.**
  It used to log each start through logrus.
- **Errors.** A failed connection matches the new `ErrNotConnected`. A start
  that cannot reach Docker matches `dockerclient.ErrConnectionFailed`, and one
  whose container name is taken matches `dockerclient.ErrConflict`. Check for
  them with `errors.Is` on the error a start returns.
- **A failed start returns no instance and leaves no container.** A cleanup
  call on the error path is no longer needed, but does no harm.
- **The `mongotest` module needs only the driver, testify and the root
  module.** logrus, easymongo and mongo-tools are no longer dependencies.

### Changed

- **Ctrl-C now ends the process.** On SIGINT or SIGTERM dbtest removes the
  containers it started and then lets the signal end the process, as it would
  have without dbtest. Before, the containers were removed but the test
  binary kept running. Nothing to change, unless a program of yours handles
  these signals itself; it can call `mongod.DisableSignalHandler`.
- **The signal handler is installed when the first container is created, not
  when the package is imported.** A program that imports dbtest and starts
  no container keeps its own handling of Ctrl-C. Only SIGINT and SIGTERM are
  handled.
- **`Stop` returns nil for a container that is already gone.** v0.2.9's
  `KillMongoContainer` returned the daemon's "not found" error. If you read
  that error to learn whether a container still existed, ask the daemon
  instead; stopping a container twice is safe.
- **Daemon errors keep the whole message.** When a container fails to start
  because its port or its name is already in use, the error now says so.
  Before, that part was cut off.

### Added

- **Package `mongod`** starts a MongoDB container and gives you its
  connection string, with no MongoDB driver imported: `mongod.Start(ctx)`,
  then `c.URI()`.
- `mongod.DefaultOptions()` chooses the image, a replica set, credentials and
  more; the package documentation lists them.
- `mongod.PullImage` fetches the image before the tests need it, and does
  nothing if the daemon already has it.
- When `Start` and `PullImage` calls in one process need the same missing
  image, they share one pull. A pull that fails because a registry is
  briefly down is tried again for up to about a minute.
- `dockerclient.ErrRateLimited` matches a pull that a registry refused
  because of its rate limit, from `dockerapi` or `mobyclient`.
- `mobyclient` reports a daemon's 429, 500 and 503 as a `StatusError` with
  that code, as `dockerapi` does, so they no longer match
  `ErrDaemonResponse`. Match `ErrRateLimited`, or read `StatusError.StatusCode`.
- `Options.WithPullTimeout` bounds a pull of a missing image, ten minutes by
  default, separately from the wait for mongod.
- When a container exits before mongod is ready, the error now ends with the
  last of what mongod wrote, which usually says why.
  `ContainerExitedError.Output` holds the same text.
- If Ctrl-C stops a test run and a container cannot be removed, the logger
  given to `mongod.WithLogger` for that container now gets an Error record
  naming it. The report on stderr is unchanged.
