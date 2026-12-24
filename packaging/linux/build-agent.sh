#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 3 || ! $1 =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
    echo "Usage: bash packaging/linux/build-agent.sh VERSION {amd64|arm64} OUTPUT_DIRECTORY" >&2
    exit 2
fi
version=$1
arch=$2
case "$arch" in
    amd64|arm64) ;;
    *) echo "Unsupported Linux architecture: $arch" >&2; exit 2 ;;
esac

mkdir -p "$3"
output=$(cd "$3" && pwd)
cd "$(dirname "$0")/../.."
scratch=$(cd "${TMPDIR:-/tmp}" && pwd)
staging=$(mktemp -d "$scratch/syncworking-agent.XXXXXXXX")
[[ -d "$staging" && $(dirname "$staging") == "$scratch" ]]
trap 'rm -rf -- "$staging"' EXIT
package=Syncworking-agent-$version-linux-$arch
dir=$staging/$package
bash packaging/build-syncthing.sh linux "$arch" "$dir/syncthing"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -mod=readonly -buildvcs=false -trimpath -tags headless \
    -ldflags "-s -w -X main.releaseVersion=$version" -o "$dir/syncworking-agent" .
cp packaging/linux/syncworking-agent@.service LICENSE LICENSES.md THIRD_PARTY_NOTICES.txt INSTALL.README.md internal/desktop/agent-instructions.md docs/agent-api.md docs/agent-handoffs.md \
    docs/blender-compute.example.json docs/blender-session.example.json "$dir"
cp docs/linux-agents.md "$dir/README.md"
# Specify executable modes in the archive, including when staging on NTFS.
tar_flags=(--owner=0 --group=0 --numeric-owner -C "$staging" -f "$staging/$package.tar")
tar -c "${tar_flags[@]}" --mode='u=rwX,go=rX' \
    --exclude="$package/syncworking-agent" --exclude="$package/syncthing/syncthing" "$package"
tar -r "${tar_flags[@]}" --mode=755 "$package/syncworking-agent" "$package/syncthing/syncthing"
gzip "$staging/$package.tar"
mv "$staging/$package.tar.gz" "$output/"
