#!/usr/bin/env bash
set -euo pipefail

os=${1:?target OS required}
arch=${2:?target architecture required}
case "$os/$arch" in windows/amd64|linux/amd64|linux/arm64) ;; *) exit 2 ;; esac
mkdir -p "${3:?output directory required}"
out=$(cd "$3" && pwd)
patch_dir=$(cd "$(dirname "$0")" && pwd)
scratch=$(cd "${TMPDIR:-/tmp}" && pwd)
stage=$(mktemp -d "$scratch/syncworking-engine.XXXXXXXX")
[[ -d "$stage" && $(dirname "$stage") == "$scratch" ]]
trap 'rm -rf -- "$stage"' EXIT
version=v2.1.7
source_url=https://github.com/syncthing/syncthing/releases/download/$version/syncthing-source-$version.tar.gz
archive=${SYNCTHING_SOURCE_ARCHIVE:-$stage/source.tar.gz}
if [[ -z ${SYNCTHING_SOURCE_ARCHIVE:-} ]]; then
    curl --fail --silent --show-error --location --retry 3 "$source_url" -o "$archive"
fi
archive=$(cd "$(dirname "$archive")" && pwd)/$(basename "$archive")
printf '%s  %s\n' 5b84abd0e8b187f618fb2c38c37fa37ce0b377a275d3e0b981bad94176a24afa "$archive" | sha256sum --check --status
tar -xzf "$archive" -C "$stage"
cd "$stage/syncthing"
patch --batch --forward -p1 < "$patch_dir/syncthing-dependencies.patch"
patch --batch --forward -p1 < "$patch_dir/syncthing-watch.patch"
binary=syncthing
if [[ $os == windows ]]; then binary=syncthing.exe; fi
mkdir "$stage/bin"
CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -mod=readonly -buildvcs=false -trimpath -tags noupgrade \
    -ldflags '-s -w -X github.com/syncthing/syncthing/lib/build.Version=v2.1.7+syncworking2' -o "$stage/bin/$binary" ./cmd/syncthing
# Scan the actual target executable before adding it to a release.
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -db "${GOVULNDB:-https://vuln.go.dev}" -mode binary "$stage/bin/$binary"
cp "$stage/bin/$binary" "$out/$binary"
{
    cat LICENSE
    printf '\nSQLite driver and dependency notices\n\n'
    cat vendor/modernc.org/sqlite/LICENSE vendor/modernc.org/sqlite/LICENSE-3RD-PARTY.md
} > "$out/LICENSE.txt"
cp AUTHORS "$out/AUTHORS.txt"
cp README.md "$out/README.txt"
{
    printf 'Syncthing %s, Syncworking build 2\nUpstream source: %s\n' "$version" "$source_url"
    printf 'Toolchain: %s. CGO_ENABLED=0, tag noupgrade. Build patches:\n\n' "$(go env GOVERSION)"
    cat "$patch_dir/syncthing-dependencies.patch"
    cat "$patch_dir/syncthing-watch.patch"
} > "$out/SOURCE.txt"
