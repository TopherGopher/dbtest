#!/bin/bash
# bench-footprint.sh prints, as a Markdown table, what using dockerapi or
# mobyclient adds to a program: the packages and third-party modules it
# links, and the size of its binary. Run it from the repository's root.
#
# The program for each is the same. It makes a client from the environment
# and calls every method of dockerclient.Client, so the binary holds what a
# real caller links. The calls sit behind a test of os.Args that the
# compiler cannot decide, so they are kept but never run.
set -euo pipefail

work=$(mktemp -d)
trap 'rm -rf "$work" zz_footprint_* mobyclient/zz_footprint_*' EXIT

# footprint builds the program for a client in a module and prints its row.
footprint() {
	local name=$1 module=$2 import=$3 dir
	dir="$module/zz_footprint_$name"
	mkdir "$dir"
	cat >"$dir/main.go" <<EOF
package main

import (
	"context"
	"os"

	client "$import"
	"github.com/tophergopher/dbtest/dockerclient"
)

func main() {
	c, err := client.FromEnv()
	if err != nil {
		panic(err)
	}
	var d dockerclient.Client = c
	println(d.Host())
	if len(os.Args) < 2 {
		return
	}
	ctx := context.Background()
	_ = d.ImagePull(ctx, "")
	_, _ = d.ImageInspect(ctx, "")
	_, _, _ = d.ContainerCreate(ctx, "", dockerclient.ContainerConfig{})
	_ = d.ContainerStart(ctx, "")
	_ = d.ContainerRemove(ctx, "", dockerclient.RemoveOptions{})
	_, _ = d.ContainerInspect(ctx, "")
	_ = d.ContainerLogsTo(ctx, "", nil, nil)
	_, _ = d.ContainerTop(ctx, "")
	_ = d.CopyToContainer(ctx, "", "", nil)
	_ = d.CopyArchiveToContainer(ctx, "", "", nil)
	_, _ = d.ExecCreate(ctx, "", dockerclient.ExecConfig{})
	_ = d.ExecStartTo(ctx, "", nil, nil)
	_, _ = d.ExecInspect(ctx, "")
	_, _ = d.Exec(ctx, "")
}
EOF
	local packages modules size
	packages=$(cd "$dir" && go list -deps . | wc -l)
	modules=$(cd "$dir" && go list -deps -f '{{with .Module}}{{.Path}}{{end}}' . |
		sort -u | grep -cv '^github.com/tophergopher/dbtest' || true)
	(cd "$dir" && go build -trimpath -o "$work/$name" .)
	size=$(wc -c <"$work/$name")
	rm -r "$dir"
	echo "| $name | $packages | $modules | $((size / 1024)) KiB |"
}

echo "| Client | Packages linked | Third-party modules | Binary size |"
echo "| --- | ---: | ---: | ---: |"
footprint dockerapi . github.com/tophergopher/dbtest/dockerapi
footprint mobyclient mobyclient github.com/tophergopher/dbtest/mobyclient
