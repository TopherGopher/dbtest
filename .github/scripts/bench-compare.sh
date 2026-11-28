#!/bin/bash
# bench-compare.sh compares one unit, such as allocs/op, between two files of
# raw go test -bench output. It prints each benchmark that is worse in HEAD
# than in BASE, and exits 1 if it printed any. It exits 2 if it could not
# compare, so a caller can tell a broken comparison from a worse benchmark.
#
#	.github/scripts/bench-compare.sh allocs/op 0 0 base.txt head.txt
#	.github/scripts/bench-compare.sh sec/op 25 0.6 base.txt head.txt
#
# A benchmark is worse when HEAD is higher than BASE by more than PERCENT
# percent and by more than MIN, given in the unit (seconds for sec/op).
#
# For time, the medians are compared, because one run can be slow or fast
# for reasons outside the code. For any other unit, HEAD's lowest value is
# compared with BASE's highest, because a few counts vary by one or two
# between runs of unchanged code.
#
# A benchmark in only one of the files is not compared. The output is rows of
# a Markdown table: benchmark, BASE's value, HEAD's value.
set -euo pipefail

if [ $# -ne 5 ]; then
	echo "usage: bench-compare.sh UNIT PERCENT MIN BASE HEAD" >&2
	exit 2
fi
for f in "$4" "$5"; do
	if [ ! -r "$f" ]; then
		echo "bench-compare.sh: cannot read $f" >&2
		exit 2
	fi
done

# go test reports time in ns/op, which benchstat calls sec/op.
unit=$1 min=$3
if [ "$unit" = sec/op ]; then
	unit=ns/op
	min=$(awk -v s="$min" 'BEGIN { print s * 1e9 }')
fi

awk -v unit="$unit" -v percent="$2" -v min="$min" '
	{ file = FILENAME == ARGV[1] ? 1 : 2 }
	$1 == "pkg:" { pkg = $2; next }
	# A result line is the name, the iteration count, then value and unit
	# pairs. The same name can appear in two packages, so the package is
	# part of the key.
	$1 ~ /^Benchmark/ && NF >= 4 {
		for (i = 3; i < NF; i += 2) {
			if ($(i + 1) != unit) continue
			key = pkg " " $1
			if (file == 2 && !((2, key) in count)) order[++keys] = key
			n = ++count[file, key]
			value[file, key, n] = $i + 0
		}
	}
	# sorted copies the runs of one benchmark in one file into v, smallest
	# first, and returns how many there are.
	function sorted(f, k, v,    n, i, j, t) {
		n = count[f, k]
		for (i = 1; i <= n; i++) v[i] = value[f, k, i]
		for (i = 2; i <= n; i++)
			for (j = i; j > 1 && v[j - 1] > v[j]; j--) { t = v[j]; v[j] = v[j - 1]; v[j - 1] = t }
		return n
	}
	function median(v, n) { return n % 2 ? v[(n + 1) / 2] : (v[n / 2] + v[n / 2 + 1]) / 2 }
	END {
		for (i = 1; i <= keys; i++) {
			key = order[i]
			if (!((1, key) in count)) continue
			nb = sorted(1, key, b); nh = sorted(2, key, h)
			if (unit == "ns/op") { base = median(b, nb); head = median(h, nh) }
			else { base = b[nb]; head = h[1] }
			if (head > base * (1 + percent / 100) && head - base > min) {
				printf "| %s | %.0f | %.0f |\n", key, base, head
				failed = 1
			}
			delete b; delete h
		}
		exit failed
	}
' "$4" "$5"
