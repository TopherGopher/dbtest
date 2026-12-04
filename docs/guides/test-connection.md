---
title: Starting a server
description: Run, Start and Attach, and what an instance gives you.
status: current
---

# Starting a server

`Run`, `Start` and `Attach` each return an `*Instance`. It holds a client of
the official Go driver, already connected, and the container, if one was
started.

## In a test

```go
func TestOrders(t *testing.T) {
	--8<-- "mongotest/guides_test.go:run"
}
```

Any failure fails the test, including an unreachable Docker daemon; the test
is never skipped.

`RunWithOptions` takes [options](../reference/mongod.md#options). Start from
`DefaultOptions()` and chain the settings you need:

```go title="Illustration, not compiled"
inst := mongotest.RunWithOptions(t, mongotest.DefaultOptions().WithReplicaSet("rs0"))
```

## Outside a test

`Start` and `StartWithOptions` start and connect in the same way without a
test. You call `Stop` when you are done. In `TestMain`, `Main` starts one
server that can serve every test in the package, and stops it after the last:

```go
--8<-- "mongotest/internal/sharedserver/sharedserver_test.go:test-main"
```

Use `Main` rather than `Start` with a deferred `Stop`: `os.Exit` would skip the
`Stop`. Pass `Main`'s result to `os.Exit`, since without it a failed start
exits 0. Its function stores the instance, and runs once, before any test.
`MainWithOptions` takes options.
[A container per package](parallel-tests.md#a-container-per-package) says
more, and shows the tests that go with it.

## A server you already run

`Attach(ctx, uri)` connects to a server that is already running, such as a CI
service container, and starts nothing. Its instance has no container, and
`Stop` only disconnects.

```go
--8<-- "mongotest/example_test.go:attach"
```

!!! warning "Shared server, shared data"
    A server that tests share is not emptied between them. Give each test its
    own database with `DatabaseFor`, which drops it when the test ends:

    ```go
    func TestOrders(t *testing.T) {
    	--8<-- "mongotest/internal/sharedserver/sharedserver_test.go:database-for"
    }
    ```

## What an instance gives you

| Field or method | Use |
| --- | --- |
| The embedded `*mongo.Client` | Every driver method: `inst.Database("app")`, `inst.StartSession()`, … |
| `inst.Container` | The [`*mongod.Container`](../reference/mongod.md#the-container), for scripts and commands. It is nil for an instance from `Attach`. |
| `inst.DatabaseFor(t)` | A new database that only this test uses, dropped when the test ends. Use it when tests share a server. |
| `inst.URI()` | The connection string. It includes any password, so keep it out of logs. |
| `inst.Stop(ctx)` | Disconnects, then removes the container. Safe to call more than once, even after a failed `Stop`. |

`inst.Disconnect`, inherited from the client, closes the connection but leaves
the container running. Call `Stop` to remove it.

## Passing the server to code under test

Most application code takes a URI, a `*mongo.Client` or a `*mongo.Database`.

=== "URI"

    ```go title="Illustration, not compiled"
    repo, err := NewRepository(inst.URI())
    ```

    With `WithTLS`, the URI names a file with the container's certificate
    authority in `tlsCAFile`, so it connects on its own; see
    [TLS](../reference/mongod.md#tls) for where the file is.
    Code that builds its own client must disconnect it before the container
    is removed; see [Order of cleanup](#order-of-cleanup).

=== "*mongo.Client"

    ```go title="Illustration, not compiled"
    repo := NewRepository(inst.Client)
    ```

    The instance owns the client; do not call `Disconnect` on it yourself.

=== "*mongo.Database"

    ```go title="Illustration, not compiled"
    svc := NewService(inst.Database("app"))
    ```

## Order of cleanup

`t.Cleanup` functions run last-registered first. `Run` registers the
container's removal as it starts. Cleanups registered after `Run` run before
the removal, so a client the test creates is disconnected while the
container still exists:

```go
func TestOwnClient(t *testing.T) {
	--8<-- "mongotest/guides_test.go:own-client"
}
```

## Errors

A failed start returns no instance, and leaves no container behind. Check the
error with `errors.Is` against these values:

| Error | Meaning |
| --- | --- |
| `mongotest.ErrNotConnected` | The client could not connect to the server. |
| `dockerclient.ErrConnectionFailed` (`github.com/tophergopher/dbtest/dockerclient`) | No Docker daemon answered. See [Installation](../getting-started/installation.md#check-the-daemon). |
| `mongod.ErrNotReady`, `mongod.ErrContainerExited`, … | The container did not become a usable `mongod`; see the [mongod reference](../reference/mongod.md). |
