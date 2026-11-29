#!/bin/bash
# copy-images.sh copies each default image of mongod and postgres to a
# registry, as an exact copy with the same digest. Each copy keeps its Docker
# Hub path, so library/mongo:8.0 becomes DESTINATION/library/mongo:8.0. The
# Copy images workflow runs it; see "Image copies" in
# docs/project/contributing.md.
#
# Usage:
#
#	.github/scripts/copy-images.sh ghcr.io/tophergopher/dbtest
#
# An image whose copy is already current is skipped. A failure with one image
# does not stop the others, but fails the run.
set -euo pipefail

# The Docker Hub path of each default image, at its default tag. It must
# match pull.CopiedImages in internal/pull/mirror.go, which a test checks.
images="
library/mongo:8.0
mongodb/mongodb-community-server:8.0-ubi9
mongodb/mongodb-atlas-local:8.0
mongodb/mongodb-enterprise-server:8.0-ubi9
library/postgres:18
"
to=${1:?"usage: copy-images.sh DESTINATION, such as ghcr.io/tophergopher/dbtest"}

fail() {
	echo "copy-images: $*" >&2
	return 1
}

# sources prints where to copy an image from, in the order to try them. The
# mirror dbtest itself pulls from comes first, because its pulls do not count
# against Docker Hub's rate limit. Docker Hub comes second, for when the
# mirror refuses. ECR Public, for example, refuses anonymous clients that pass
# its data limit. Both should serve the same digests.
sources() {
	case $1 in
	library/*) echo "public.ecr.aws/docker/$1" ;;
	*) echo "quay.io/$1" ;;
	esac
	echo "docker.io/$1"
}

# retry runs a command until it succeeds, giving up after about fifteen
# minutes. It waits a random time between attempts, so that runs sharing a
# runner's address do not retry together. Each wait is random, up to a
# limit that doubles from two seconds to two minutes, so that a registry's
# limit has time to clear.
retry() {
	local attempt ceiling=2 wait
	for attempt in $(seq 13); do
		"$@" && return 0
		[ "$attempt" -lt 13 ] || return 1
		wait=$((RANDOM % ceiling + 1))
		echo "copy-images: attempt $attempt failed; trying again in ${wait}s" >&2
		sleep "$wait"
		ceiling=$((ceiling * 2 > 120 ? 120 : ceiling * 2))
	done
}

# digest prints the digest of the manifest or index a reference names: the
# sha256 of its bytes, exactly as the registry serves them.
digest() {
	local sum
	# timeout ends an attempt that a stalled registry would hang.
	sum=$(timeout 120 docker buildx imagetools inspect --raw "$1" | sha256sum) || return 1
	echo "sha256:${sum%% *}"
}

# copy copies one image, named by its Docker Hub path, from the first source
# that lets it. It skips an image whose copy is already current.
copy() {
	local from want got
	for from in $(sources "$1"); do
		if ! want=$(retry digest "$from"); then
			echo "copy-images: cannot read $from" >&2
			continue
		fi
		got=$(digest "$to/$1" 2>/dev/null) || got=none
		if [ "$got" = "$want" ]; then
			echo "$to/$1 is current at $want"
			return 0
		fi
		# Copying by digest copies exactly what was read above, even if the
		# tag moves to a new image during the run. Given one source and no
		# other flags, imagetools create copies the index and every
		# platform's manifest byte for byte. The copy is retried too, since a
		# source can refuse partway through reading the layers.
		if retry timeout 1200 docker buildx imagetools create --tag "$to/$1" "$from@$want"; then
			check "$1" "$from" "$want"
			return
		fi
		echo "copy-images: cannot copy $from to $to/$1" >&2
	done
	fail "cannot copy $1 from any source; see the docker errors above. The next scheduled run retries, or start a run now from the Actions page"
}

# check checks that the copy of image $1, made from $2, has the digest $3.
check() {
	local got
	got=$(digest "$to/$1") || { fail "copied $2 to $to/$1, but cannot read it back to check its digest; start a run again from the Actions page"; return; }
	if [ "$got" != "$3" ]; then
		fail "$to/$1 has digest $got, but $2 has $3. Delete version $got of the package on GitHub so that nothing pulls it, then find out why the copy differs"
		return
	fi
	echo "copied $2 to $to/$1 at $3"
}

failed=0
for image in $images; do
	copy "$image" || failed=1
done
exit "$failed"
