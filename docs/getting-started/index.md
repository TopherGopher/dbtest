---
title: Getting started
description: What dbtest is, what it needs from your machine, and where to go first.
status: current
---

# Getting started

dbtest gives a Go test its own MongoDB or PostgreSQL server. It starts the
official `mongo` or `postgres` image in a container, connects a client to
it, and removes the container when the test ends.

<div class="grid cards" markdown>

-   :material-download:{ .lg .middle } **Installation**

    ---

    Add the module, confirm a daemon is reachable, and run the first test.

    [:octicons-arrow-right-24: Install](installation.md)

-   :material-rocket-launch:{ .lg .middle } **Quickstart**

    ---

    A complete test file that starts a server, writes a document and reads it
    back, with every line explained.

    [:octicons-arrow-right-24: Quickstart](quickstart.md)

-   :material-cog-outline:{ .lg .middle } **How it works**

    ---

    What happens between `mongotest.Run(t)` and the first query, and why
    each step is there.

    [:octicons-arrow-right-24: How it works](how-it-works.md)

-   :material-book-open-page-variant:{ .lg .middle } **Guides**

    ---

    Usage patterns: parallel tests, replica sets, running scripts, exporting
    fixtures, cleanup and CI.

    [:octicons-arrow-right-24: Browse the guides](../guides/index.md)

</div>

## What you need

| Requirement | Why |
| --- | --- |
| **Go 1.26 or newer** | The core modules say `go 1.26.0`, so adding one raises your module's `go` line to `1.26.0` at most. The `exporter` module, which writes a collection out as JSON or CSV, and its older path `mongotest/exporter`, need a newer release, set by the mongo-tools module they require: see the `go` line in their `go.mod`. |
| **A Docker-compatible daemon** | Docker Engine, Docker Desktop or Podman. You do not need the `docker` CLI; dbtest talks to the daemon's API. |
| **Network access on the first run** | The `mongo` or `postgres` image is pulled once and cached by the daemon. A pull asks Docker Hub, a mirror (Amazon ECR Public, or quay.io for MongoDB's own images) and, for a default image, a copy on ghcr.io, each once in a random order, and repeats until one provides the image; `WithPullInOrder` fixes the order. Later runs need no network. |
| **MongoDB's Go driver: v1.17.10 or later, or v2.10.0 or later** | Your test uses the driver's own client. `mongotest` gives a v1 client, and `mongotestv2` a v2 client. |

Without a daemon, `mongotest.Run` fails the test; it never skips it.

!!! tip "Already running a server?"
    `mongotest.Attach(ctx, uri)` connects to a server you already run, such
    as a CI service container, and starts nothing. An attached instance has
    no container, so `Container.RunScript` and `Container.Exec` do not work
    on it. Use `Run`, or `Start` to share one container across a package's
    tests. See
    [Starting a server](../guides/test-connection.md#a-server-you-already-run).
