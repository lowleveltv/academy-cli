#!/bin/sh
# Build the academy release that install.sh downloads.
#
#   sh build-release.sh <out-dir> [version]
#
# Writes academy-<os>-<arch>.tar.gz (holding one `academy` binary) for each
# platform below, plus SHA256SUMS.txt and VERSION.txt, into <out-dir>. The
# frontend publishes them at /downloads/academy/.
#
# SHA256SUMS.txt lists each archive (what install.sh downloads and checks)
# and each binary inside, as academy-<os>-<arch> (what a running academy
# compares itself with to decide whether to update; see update.go).
#
# The version defaults to this repository's commit (12 hex digits). Go builds
# are reproducible, so with the same source and Go version every deploy
# publishes byte-identical binaries, and learners' academy only updates when
# the CLI actually changed.
#
# Every file has an extension on purpose: `serve -s` (and other single-page-app
# hosts) only check whether an extensionless path is a real file after applying
# the app fallback, so a file named SHA256SUMS would be served as index.html.
#
# No Windows build: the labs' commands run under sh, so Windows learners use
# the Linux build inside WSL.
set -eu

out=${1:?usage: build-release.sh <out-dir> [version]}
version=${2:-$(git -C "$(dirname "$0")" rev-parse --short=12 HEAD 2>/dev/null || echo dev)}

mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	echo "building academy $version for $os/$arch"
	mkdir -p "$work/$os-$arch"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$work/$os-$arch/academy" .
	# A fixed owner and mtime, so the archive is as reproducible as the binary.
	tar --owner=0 --group=0 --numeric-owner --mtime='@0' -c -C "$work/$os-$arch" academy | gzip -n > "$out/academy-$os-$arch.tar.gz"
	cp "$work/$os-$arch/academy" "$work/academy-$os-$arch"
done

cd "$out"
sha256sum academy-*.tar.gz > SHA256SUMS.txt
(cd "$work" && sha256sum academy-linux-* academy-darwin-*) >> SHA256SUMS.txt
echo "$version" > VERSION.txt
