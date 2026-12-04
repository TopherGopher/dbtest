---
title: Continuous integration
description: Running a dbtest suite under GitHub Actions and other hosted runners.
status: changing
tracks: ["#52", "#46"]
---

# Continuous integration

dbtest needs a Docker-compatible daemon reachable from the test process.
Most hosted Linux runners have one. This page covers the shapes that work.

## GitHub Actions

`ubuntu-latest` ships with Docker running and the current user in the
`docker` group, so the test job needs nothing special:

```yaml title=".github/workflows/go.yml"
name: Go

on:
  push:
    branches: [ main ]
  pull_request:

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod

      - name: Test
        run: go test -race -count=1 ./...

      - name: Remove stray dbtest containers
        if: always()
        run: docker ps -aq --filter label=mongotest=regression | xargs -r docker rm --force --volumes
```

### Using a service container instead

If you would rather not start containers from inside the test, run MongoDB as
a job service and use `Attach`:

```yaml
jobs:
  test:
    runs-on: ubuntu-latest
    services:
      mongo:
        image: mongo:8
        ports:
          - 27017:27017
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: go test -race -count=1 ./...
        env:
          MONGODB_URI: mongodb://localhost:27017
```

The trade-off is isolation: every test shares one server. Give each test its
own database name and drop it in cleanup, as shown in
[Starting a server](test-connection.md#a-server-you-already-run).

For PostgreSQL, run it as a service and pass its URI to `pgtest.Attach`:

```yaml
jobs:
  test:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:18
        env:
          POSTGRES_PASSWORD: postgres
        ports:
          - 5432:5432
        options: >-
          --health-cmd pg_isready
          --health-interval 2s
          --health-timeout 5s
          --health-retries 30
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: go test -race -count=1 ./...
        env:
          DATABASE_URL: postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable
```

The tests pass `os.Getenv("DATABASE_URL")` to `pgtest.Attach`, as in
[A server you already run](../reference/pgtest.md#a-server-you-already-run).
`DATABASE_URL` is a name of your choosing. Each test should take a database of its own with `DatabaseFor`, which is
dropped when the test ends. `DatabaseFor` needs a role with the `CREATEDB`
privilege and PostgreSQL 13 or later. The image's `postgres` user is a
superuser, so it has the privilege; a role you create yourself needs
`ALTER ROLE <role> CREATEDB`.

To choose a MongoDB server at run time:

```go
--8<-- "mongotest/guides_test.go:ci-helper"
```

## Other runners

=== "GitLab CI"

    Use a runner with the Docker socket mounted, or the shell executor on a
    host that runs Docker. Docker-in-Docker (`docker:dind` as a service)
    works too: dbtest dials the daemon's host. See
    [Remote and nested daemons](remote-daemons.md).

    ```yaml
    test:
      image: golang:1.27
      tags: [docker-socket]   # a runner that mounts /var/run/docker.sock
      script:
        - go test -race -count=1 ./...
    ```

=== "Self-hosted"

    Anything with a daemon the test process can reach. Set `DOCKER_HOST` if
    the socket is not at the default path, and make sure the runner user is in
    the `docker` group.

=== "macOS and Windows runners"

    GitHub's macOS runners do not ship Docker. Windows runners run Windows
    containers by default and cannot run the Linux `mongo` image. Run the
    dbtest suite on Linux and restrict other platforms to tests that use
    `Attach` against a service, or skip them.

When the tests run in a container, or the daemon is on another machine,
[Remote and nested daemons](remote-daemons.md) says how the address is
worked out.

## Tips for stable CI runs

- **Pin the image.** The default is `mongo:8.0`, which still moves between
  patch releases. Set `MONGOTEST_IMAGE` to a version, such as `8.0.4`, in the
  job's environment to pin one.
- **Choose where images come from.** Set `MONGOTEST_IMAGES` to the same image
  on several registries, comma-separated, to set the order a pull tries them,
  such as
  `ghcr.io/tophergopher/dbtest/library/mongo:8.0,docker.io/library/mongo:8.0`.
  `DBTEST_POSTGRES_IMAGES` does the same for PostgreSQL.
- **Pull the image once.** Call `mongod.PullImage` in `TestMain`, so the first
  test is not also a download; see
  [Which image](../reference/mongod.md#which-image).

- **Use `-count=1`.** Integration tests should not be served from the test
  cache.
