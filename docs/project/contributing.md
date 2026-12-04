---
title: Contributing
description: How to build and test dbtest, and what a change has to meet.
---

# Contributing

Issues and pull requests are welcome at
[github.com/TopherGopher/dbtest](https://github.com/TopherGopher/dbtest).
This page says how to build and test, and what a change has to meet.

## Build and test

The repository has seven modules: the root, `mongotest`, `mongotestv2`,
`exporter`, `mobyclient`, `pgtest`, and `mongotest/exporter`, the
exporter's old path, which is kept for v0.4.0 only.

```sh
git clone https://github.com/TopherGopher/dbtest
cd dbtest

gofmt -l .                              # must print nothing
go vet ./...
go test -race ./...                     # root module

# Each of these is a separate module, which the root's ./... does not reach.
(cd mongotest && go vet ./... && go test -race ./...)
(cd mongotestv2 && go vet ./... && go test -race ./...)
(cd exporter && go vet ./... && go test -race ./...)
(cd mongotest/exporter && go vet ./... && go test -race ./...)
(cd mobyclient && go vet ./... && go test -race ./...)
(cd pgtest && go vet ./... && go test -race ./...)
```

Integration tests need a Docker daemon, and pull the images they use. Without
a daemon they fail rather than skip.

CI also checks every module for known vulnerabilities in the code it calls,
with `govulncheck`, which `.github/tools/go.mod` pins. Run it from the
repository root, in each module:

```sh
for dir in . mongotest mongotestv2 exporter mongotest/exporter mobyclient pgtest; do
  echo "== $dir"
  (cd .github/tools && go tool govulncheck -C "$PWD/../../$dir" ./...)
done
```

A new advisory can fail the job on code that has not changed. In the job's
log, each module's section starts with `== <module>`, and a module that calls
a vulnerable function ends with `govulncheck` exiting with status 3 and
naming the advisory. Update the dependency or the Go release it names. If the
advisory has no fixed version yet, open an issue that names it, and leave the
job failing until a fixed version exists and a pull request adopts it.
`govulncheck` cannot ignore a single finding.

### Benchmarks and fuzzing

The Docker client benchmarks run against an in-process fake Docker daemon,
so no Docker is needed. `BenchmarkStart` in `mongod` starts real
containers, so it needs a Docker daemon and takes minutes:

```sh
go test ./dockerapi/... ./dockermock/... ./dockerclient/... -run='^$' -bench=. -benchmem
go test ./mongod/ -run='^$' -bench=BenchmarkStart -benchtime=1x
go test ./dockerclient/ -run='^$' -fuzz=FuzzCheckID -fuzztime=30s
(cd pgtest && go test -run='^$' -fuzz=FuzzDatabaseName -fuzztime=30s)
```

To run the benchmarks as CI does, and compare two runs, use the script and
the pinned `benchstat`. `clients` writes `root.txt` and `mobyclient.txt`, and
`start` writes `start.txt`; compare the file you need. `clients` takes a third
argument, `root` or `mobyclient`, to run one module and write its file only.
`benchstat` runs from `.github/tools`, so give it absolute paths, such as
those `mktemp -d` makes:

```sh
before=$(mktemp -d) after=$(mktemp -d)
.github/scripts/bench.sh clients "$before"   # or start, for BenchmarkStart
# change the code, then
.github/scripts/bench.sh clients "$after"
(cd .github/tools && go tool benchstat "$before/root.txt" "$after/root.txt")
```

## Known traps

- **A local `go.work` hides version problems.** A workspace resolves the
  dependencies of all seven modules together. The root is then tested against
  newer versions than its users get. CI tests each module from its own
  `go.mod`, so it can fail where your run passed. `.gitignore` keeps a
  `go.work` out of commits. If `go work sync` has rewritten the modules'
  `go.mod` and `go.sum` files, restore them all with
  `git checkout -- go.mod go.sum '*/go.mod' '*/go.sum'`.
- **Every `go.mod` says the latest patch of the older supported Go release
  (1.26), and none has a `toolchain` line.** When Go releases a new patch of that
  release, raise the `go` line by hand in every `go.mod`; Dependabot does not.
  When Go releases 1.28, the `go` lines move to the latest 1.27 patch and the
  test matrix in `.github/workflows/go.yml` to `1.27.x` and `1.28.x`. CI fails
  when two `go` lines differ or a `go.mod` has a `toolchain` line. Run
  commands with `GOTOOLCHAIN=go1.26.11`, for example, to use exactly that
  release.
- **A module's tests see your uncommitted root changes; its users do not.**
  Each module other than the root has a `replace` pointing at the repository
  root, so it builds against the root's working tree. Its users get only the
  root version its `go.mod` requires, so a change that spans the root and a
  module reaches them only once both are released. The release steps below release
  them together. Go ignores `replace` in a module that is a dependency, so the line does
  no harm in a release. The exporter's old path has a second `replace`,
  pointing at `exporter`.
- **`mongotest` and `mongotestv2` keep copies of the same files:**
  `mongotest.go`, `database.go`, `errors.go` and their tests. A change to one
  belongs in the other, in the same pull request. Each copied file that is
  not a test says in its header where its two copies differ, and
  `diff mongotest/mongotest.go mongotestv2/mongotest.go` shows it. CI does
  not compare the copies. It checks only that `mongotestv2`, tests included,
  builds no part of driver v1.

## Releasing

Each module is released by its own tag, all with the same version: the root
as `vX.Y.Z`, and the others with their directory as a prefix, such as
`mongotest/vX.Y.Z`. A release is one pull request and one GitHub release.

Choose a version above the highest `vX.Y.Z` tag. That includes the old tags,
up to v0.2.9, from when the module was `github.com/tophergopher/mongotest`.
`go get ...@latest` picks the highest version, so a lower one would never
reach users. A pushed tag cannot be taken back, because the Go module proxy keeps
what it has fetched.

1. In a pull request, point the other five modules at the new version, and
   rename the CHANGELOG's "Unreleased" heading to the version:

    ```sh
    for m in mongotest mongotestv2 exporter mobyclient pgtest; do
      (cd "$m" && go mod edit -require=github.com/tophergopher/dbtest@vX.Y.Z)
    done
    ```

    The `replace` lines keep this building before `vX.Y.Z` is tagged.
    Never tag a module on its own. `pgtest` uses the `postgres` package,
    which no root version up to v0.3.0 has, so a `pgtest` tag must require
    the root version released with it.

2. Check that the Go workflow (`.github/workflows/go.yml`) passed on that
   pull request's merge commit: run
   `.github/scripts/check-go-workflow.sh "$(git rev-parse <commit>)"`, or look
   at the commit's checks on GitHub. The release workflow cannot undo the root
   tag, so this check must come first.

3. Publish a full GitHub release, not a pre-release, with a new tag `vX.Y.Z`
   on that merge commit. The release creates the root module's tag, and
   publishing it starts the Release workflow
   (`.github/workflows/release.yml`).

   The workflow checks that the commit is on `main`, that its Go workflow
   (`go.yml`) passed, that `vX.Y.Z` is the highest version tag, that all five
   modules require it, and, while `mongotest/exporter` exists, that it
   requires `exporter` at the same version. It then tags the modules other
   than the root on the same commit, pushes the tags together, and asks the Go
   module proxy for every module's version. It does nothing for a
   pre-release.

Publish the release as soon as a new module reaches `main`. Until it is
tagged, `go get` gives its users a pseudo-version of `main`, which requires
the last root release and may not build against it. Today that holds for
`pgtest`, `mongotestv2`, `exporter` and `mongotest/exporter`. `pgtest`
cannot build against v0.3.0, which has no `postgres` package, and
`mongotest/exporter` requires an `exporter` v0.4.0 that does not exist yet.

If the run fails, its log says which step failed and what to do:

- **A check failed:** nothing was pushed, but the root tag is public and
  cannot be reused. Follow the log's advice, which is usually to release the
  next patch version.
- **The push failed:** re-run the job from the Actions page.
- **Only the proxy step failed:** the tags are pushed. Ask the proxy again,
  for example with
  `curl https://proxy.golang.org/github.com/tophergopher/dbtest/mongotest/@v/vX.Y.Z.info`.

If the workflow cannot run, for a release whose commit predates it or with
Actions unavailable, tag the merge commit by hand instead. If a GitHub
release already created `vX.Y.Z`, leave it out of the loop and the push.
First check and tag:

```sh
c=SHA-of-the-merge-commit
git fetch origin
git merge-base --is-ancestor "$c" origin/main && echo "on main"
git grep -l "tophergopher/dbtest vX.Y.Z" "$c" -- '*/go.mod'  # the five modules
git grep -l "tophergopher/dbtest/exporter vX.Y.Z" "$c" -- '*/go.mod'  # mongotest/exporter
for t in vX.Y.Z mongotest/vX.Y.Z mongotestv2/vX.Y.Z exporter/vX.Y.Z mongotest/exporter/vX.Y.Z mobyclient/vX.Y.Z pgtest/vX.Y.Z; do
  git tag -a "$t" -m "$t" "$c"
done
git tag --points-at "$c"  # exactly the seven tags
```

Push only if the output shows that the commit is on `main`, that all five
modules require `vX.Y.Z`, that `mongotest/exporter` requires `exporter`
`vX.Y.Z`, and that all seven tags name the commit:

```sh
git push --atomic origin vX.Y.Z mongotest/vX.Y.Z mongotestv2/vX.Y.Z exporter/vX.Y.Z mongotest/exporter/vX.Y.Z mobyclient/vX.Y.Z pgtest/vX.Y.Z
```

`--atomic` pushes all seven or none.

## Image copies

The Copy images workflow (`.github/workflows/copy-images.yml`) copies every
image `mongod` and `postgres` pull by default, and every image this
repository's tests pull, to this repository's packages on ghcr.io. A pull asks
ghcr.io alongside Docker Hub and its mirror. The workflow runs one job per
image, listed in its matrix, which must match `pull.CopiedImages` in
`internal/pull/mirror.go`; a test checks that. Each copy keeps its Docker
Hub path: `mongo:8.0`, whose full path is `library/mongo:8.0`, becomes
`ghcr.io/tophergopher/dbtest/library/mongo:8.0`. Each copy has the same
digest as its source. The workflow runs twice a day, and whenever a push to
`main` changes the workflow or the script. It can also be started by hand
from the Actions page.

- **After a run creates a new package,** make it public. GitHub may create
  packages as private, and a private package cannot be pulled without
  logging in. On the repository's page, open the package under Packages,
  then "Package settings", and change its visibility to public. Under
  "Manage Actions access" on the same page, check that only this repository
  has Write.
- **When a default image changes, or a test needs a new image,** add it to
  the workflow's matrix and to `pull.CopiedImages`. Make the new package
  public after the next run.
- **When the versions in the `mongod-versions` matrix of `go.yml` change,**
  update the Copy images matrix in `.github/workflows/copy-images.yml` and
  `pull.CopiedImages` to match.
- **If a job fails,** its log says why its image was not copied. The other
  jobs still copy theirs. Each image is copied from its mirror,
  ECR Public or quay.io. If the mirror still cannot be read or copied from
  after about fifteen minutes of retries, the image is copied from Docker Hub
  instead. If Docker Hub also fails, the next run tries again. If a copy's
  digest differs from its source's, the log names the package version to
  delete.

## The standard

A change is reviewed against
[`AGENTS.md`](https://github.com/TopherGopher/dbtest/blob/main/AGENTS.md)
at the repository root. In short:

- Every pull request starts from an issue that says what the problem is and
  what done looks like.
- A call with no options does the right thing without the caller reading
  the docs, and the simplest code that works wins.
- The test is written first. It asserts on behaviour and typed errors, never
  on message wording.
- Comments and docs are brief: plain words, whole sentences, no history and
  no measurements.
- Someone with no context reads the change before it merges.

## Documentation

The site you are reading lives in `docs/` and is rebuilt on every push to
`main`. A change that adds or alters behaviour should update the guide that
describes it in the same pull request. [Writing a new page](../reference/writing-docs.md)
has the conventions and the local preview command.

## Pull requests

- One concern per pull request. A refactor and a behaviour change are two
  pull requests.
- The description says what changed and why, and names the issue it closes.
- A change a user would notice adds a line to `CHANGELOG.md`, under
  "Unreleased".
- CI must be green: `gofmt`, `go vet`, the tests of all seven modules, and
  the documentation build.
