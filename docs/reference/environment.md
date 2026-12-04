---
title: Environment variables
description: Every environment variable dbtest and its Docker clients read.
status: current
---

# Environment variables

The `mongod` and `postgres` packages read the variables below. The Docker
clients read the same ones the `docker` CLI does, so they find the same
daemon; on Windows, see [Installation](../getting-started/installation.md).

## Read by the Docker clients

| Variable | Read by | Effect |
| --- | --- | --- |
| `DOCKER_HOST` | `dockerapi`, `mobyclient` | Daemon address: `unix:///path`, `tcp://host:port`, `npipe://` (`mobyclient` only). Overrides every other discovery step. |
| `DOCKER_CONTEXT` | `dockerapi`, `mobyclient` | The Docker context to use when `DOCKER_HOST` is unset. |
| `DOCKER_CONFIG` | `dockerapi`, `mobyclient` | Directory holding `config.json` and `contexts/`. Defaults to `~/.docker`. The `currentContext` key in `config.json` is honoured. |

However the context is chosen, if it has TLS files, its daemon is reached
over TLS with them, as with the `docker` CLI, and `DOCKER_TLS_VERIFY` and
`DOCKER_CERT_PATH` are ignored. A context has TLS files when it was made
with, for example, `docker context create --docker "host=…,ca=…,cert=…,key=…"`.
The daemon's certificate is always verified, even when the context was
made with `skip-tls-verify=true`. A context made that way, with a `tcp://`
address and no TLS files, is refused rather than sent plain HTTP, unless
`DOCKER_TLS_VERIFY` is set. A client given an address with
`WithHost` uses no context.

| Variable | Read by | Effect |
| --- | --- | --- |
| `DOCKER_TLS_VERIFY` | `dockerapi`, `mobyclient` | When set, reach a `tcp://` daemon over TLS and verify its certificate. The certificates come from `DOCKER_CERT_PATH`, or from the Docker config directory (`DOCKER_CONFIG`, default `~/.docker`) when it is unset. Ignored when the docker context in use has TLS files. |
| `DOCKER_CERT_PATH` | `dockerapi`, `mobyclient` | Directory with `ca.pem`, and `cert.pem` and `key.pem` if the daemon wants a client certificate. It has no effect without `DOCKER_TLS_VERIFY`. Ignored when the docker context in use has TLS files. |
| `DOCKER_API_VERSION` | `dockerapi`, `mobyclient` | Pin the API version. Without it, both negotiate with the daemon. |
| `XDG_RUNTIME_DIR` | `dockerapi`, `mobyclient` | Where rootless Docker and Podman put their sockets. `/run/user/$UID` is used when unset. |
| `TEMP`, `LOCALAPPDATA` | `dockerapi` on Windows | Where `podman machine` puts its socket on Windows: `TEMP`, or `LOCALAPPDATA\Temp`. Only `dockerapi` reads them, since `mobyclient` opens the named pipe. |

## Read by `mongod`

An option beats the variable, and the variable beats the default. See
[The mongod package](../reference/mongod.md#options). `mongotest.Run` and
`Start` read them too, because they start through `mongod`.

| Variable | Sets | Default |
| --- | --- | --- |
| `MONGOTEST_IMAGE` | The image: a version, a repository, or a full reference such as `localhost:5000/team/mongo:8` | `docker.io/library/mongo:8.0` |
| `MONGOTEST_IMAGES` | Where to pull the image from: the same image under several names, comma-separated, tried in that order every round. Nothing else is tried, not even a mirror or a copy on ghcr.io. Read only when no option names an image or a version; refused alongside `MONGOTEST_IMAGE`. | unset |
| `MONGOTEST_START_TIMEOUT` | The start timeout, as a Go duration | `60s` |
| `DBTEST_PULL_TIMEOUT` | The pull timeout, as a Go duration; shared with `postgres`. A longer one needs a `go test -timeout` above it. | `9m` |
| `DBTEST_HOST_IP` | The address containers are reachable at, when the detection is wrong | see [Remote and nested daemons](../guides/remote-daemons.md) |

## Read by `postgres`

An option beats the variable, and the variable beats the default. See
[The postgres package](../reference/postgres.md#options).

| Variable | Sets | Default |
| --- | --- | --- |
| `DBTEST_POSTGRES_IMAGE` | The image: a version, or a reference used as written, such as `postgres:17-alpine`. Read only when no option names an image. | `docker.io/library/postgres:18` |
| `DBTEST_POSTGRES_IMAGES` | Where to pull the image from: the same image under several names, comma-separated, tried in that order every round. Nothing else is tried, not even a mirror or a copy on ghcr.io. Read only when no option names an image; refused alongside `DBTEST_POSTGRES_IMAGE`. | unset |
| `DBTEST_POSTGRES_START_TIMEOUT` | The start timeout, as a Go duration | `60s` |
| `DBTEST_PULL_TIMEOUT` | The pull timeout, as a Go duration; shared with `mongod`. A longer one needs a `go test -timeout` above it. | `9m` |
| `DBTEST_HOST_IP` | The address the tests reach containers at, for a remote or nested daemon; shared with `mongod` | see [Remote and nested daemons](../guides/remote-daemons.md) |

## Not read

dbtest does not read `MONGO_URI`, `MONGODB_URI` or similar. To point tests at another server, pass its URI to `mongotest.Attach(ctx, uri)`.
Nor does it read `PGHOST`, `PGPASSWORD` and the like. Your driver may, but
the URI from `postgres` names every part, so pgx and lib/pq cannot let them
change where it connects.
