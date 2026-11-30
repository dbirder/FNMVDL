#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
fnpack=$(command -v "${FNPACK:-fnpack}")
if [[ $fnpack != /* ]]; then
    fnpack="$(pwd)/$fnpack"
fi
arch=${1:-amd64}
case "$arch" in
    amd64) platform=x86 ;;
    arm64) platform=arm ;;
    *) printf 'Usage: %s [amd64|arm64]\n' "$0" >&2; exit 2 ;;
esac

build_dir=$(mktemp -d "${TMPDIR:-/tmp}/fnmvdl-fpk.XXXXXXXX")
trap 'rm -rf -- "$build_dir"' EXIT
stage="$build_dir/fnmvdl"
mkdir -p "$stage" "$root/dist"
COPYFILE_DISABLE=1 cp -R "$root/package/." "$stage/"
mkdir -p "$stage/app/bin" "$stage/wizard"
# fnpack requires the lifecycle files even when the package needs no custom hooks.
for phase in install upgrade uninstall config; do
    for hook in init callback; do
        printf '#!/bin/sh\nexit 0\n' > "$stage/cmd/${phase}_${hook}"
    done
done
chmod +x "$stage/cmd/"*
sed "s/^platform=.*/platform=$platform/" "$root/package/manifest" > "$stage/manifest"
version=$(sed -n 's/^version=//p' "$stage/manifest")

cd "$root"
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$stage/app/bin/fnmvdl" .
bash "$root/scripts/media-tools.sh" "$arch" "$stage/app"
bash "$root/scripts/browser-runtime.sh" "$arch" "$stage/app/browser"

licenses="$stage/app/licenses"
install -m 0644 "$root/LICENSE" "$licenses/LICENSE"
install -m 0644 "$root/THIRD_PARTY_NOTICES.md" "$licenses/THIRD_PARTY_NOTICES.md"
go_root=$(go env GOROOT)
go_license="$go_root/LICENSE"
if [[ ! -r $go_license ]]; then
    go_license="$go_root/../LICENSE"
fi
install -m 0644 "$go_license" "$licenses/Go.txt"

dependencies=$(GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go list -deps \
    -f '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Dir}}{{end}}{{end}}' . | sort -u)
while IFS=$'\t' read -r module module_dir; do
    if [[ -n $module ]]; then
        install -m 0644 "$module_dir/LICENSE" "$licenses/${module//\//_}.txt"
    fi
done <<< "$dependencies"
find "$stage" -type f \( -name '.DS_Store' -o -name '._*' \) -delete

cd "$build_dir"
"$fnpack" build --nosign --directory "$stage"
artifact="$root/dist/fnmvdl-$version-$platform.fpk"
test -s fnmvdl.fpk
mv fnmvdl.fpk "$artifact"
printf '%s\n' "$artifact"
