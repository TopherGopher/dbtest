#!/bin/bash
# bench.sh runs one set of benchmarks in the checkout in the current
# directory, which must be the repository's root. It writes go test's raw
# output, which benchstat reads, to OUT. The benchmarks workflow runs it; run
# it by hand the same way.
#
#	.github/scripts/bench.sh clients OUT [root|mobyclient]
#	    The Docker clients, against an in-process fake Docker daemon, so no
#	    Docker is needed. Writes OUT/root.txt and OUT/mobyclient.txt, or only
#	    the file of the module named.
#	.github/scripts/bench.sh start OUT
#	    mongod.Start against the Docker daemon. Writes OUT/start.txt.
set -euo pipefail

if [ $# -lt 2 ] || [ $# -gt 3 ] || { [ $# -eq 3 ] && [ "$1" != clients ]; }; then
	echo "usage: bench.sh clients OUT [root|mobyclient], or bench.sh start OUT" >&2
	exit 2
fi
out=$2 module=${3:-all}
mkdir -p "$out"

# -p=1 runs one package at a time, so packages do not slow each other down.
# Six runs of each benchmark give benchstat enough samples to tell a change
# from noise. A shorter benchtime than the default second keeps the client
# run to minutes, and changes allocation counts, which the workflow fails on,
# very little.
clients=(-p=1 -run='^$' -bench=. -benchmem -benchtime=200ms -count=6 -timeout=60m)
# One start per sample, since each takes seconds.
start=(-run='^$' -bench=BenchmarkStart -benchtime=1x -count=6 -timeout=60m)

case $1 in
clients)
	case $module in
	all | root | mobyclient) ;;
	*)
		echo "bench.sh: no module named $module; use root or mobyclient" >&2
		exit 2
		;;
	esac
	if [ "$module" != mobyclient ]; then
		go test "${clients[@]}" ./dockerapi/... ./dockermock/... ./dockerclient/... | tee "$out/root.txt"
	fi
	# mobyclient is its own module, so it is run from its own directory.
	if [ "$module" != root ]; then
		(cd mobyclient && go test "${clients[@]}" ./...) | tee "$out/mobyclient.txt"
	fi
	;;
start)
	go test "${start[@]}" ./mongod | tee "$out/start.txt"
	;;
*)
	echo "bench.sh: no benchmarks named $1; use clients or start" >&2
	exit 2
	;;
esac
