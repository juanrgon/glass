#!/bin/sh
# Regenerates the files that are built from the Glass compiler's own
# source:
#
#   compiler/rt_files.glass  the Go runtime, from internal/compile/rt
#   cmd/glass/main.go        the compiler compiled to Go, so that
#                            "go install" works without Glass
#
# Run it from the top of the repository after changing compiler/*.glass or
# internal/compile/rt. It rebuilds until the compiler reproduces itself.
set -eu

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

go build -o "$tmp/glass" ./cmd/glass
"$tmp/glass" run compiler/genrt.glass

round=1
while :; do
	rm -rf "$tmp/out"
	"$tmp/glass" build -go "$tmp/out" -o "$tmp/next" compiler/glass.glass
	{
		echo "// This file is the Glass compiler in compiler/ compiled to Go. To change"
		echo "// it, edit compiler/*.glass and run scripts/seed.sh."
		echo
		sed 's#"glassprog/rt"#"github.com/juanrgon/glass/internal/compile/rt"#' "$tmp/out/main.go"
	} | gofmt >"$tmp/main.go"
	if cmp -s "$tmp/main.go" cmd/glass/main.go; then
		exit 0
	fi
	if [ "$round" -ge 3 ]; then
		echo "seed.sh: the compiler does not reproduce itself after $round rounds" >&2
		exit 1
	fi
	cp "$tmp/main.go" cmd/glass/main.go
	go build -o "$tmp/glass" ./cmd/glass
	round=$((round + 1))
done
