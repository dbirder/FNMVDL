#!/usr/bin/env bash
set -euo pipefail

arch=$1
destination=$2
cache=${FNMVDL_BROWSER_CACHE:-"${TMPDIR:-/tmp}/fnmvdl-browser"}
version=158.0.8127.88

case "$arch" in
    amd64)
        platform=linux64
        checksum=63401333cc587645bfaeea7f0c90958b327d249251e23954a47f30112ca23d5b
        ;;
    arm64)
        platform=linux-arm64
        checksum=9f89b7ef6574e4bbf6ddda9f17f1fab5626e93d6f7d852653232d0d3554df975
        ;;
    *) printf 'Unsupported browser architecture: %s\n' "$arch" >&2; exit 2 ;;
esac

mkdir -p "$cache" "$destination"
archive="$cache/$platform.zip"
checksum_matches() {
    local digest
    digest=$(shasum -a 256 "$1")
    [[ ${digest%% *} == "$checksum" ]]
}

if [[ ! -f $archive ]] || ! checksum_matches "$archive"; then
    partial=$(mktemp "$cache/$platform.XXXXXXXX")
    if curl -fsSL --retry 2 --max-time 240 \
        "https://storage.googleapis.com/chrome-for-testing-public/$version/$platform/chrome-headless-shell-$platform.zip" \
        -o "$partial" && checksum_matches "$partial"; then
        mv -f "$partial" "$archive"
    else
        rm -f "$partial"
        printf 'Unable to download or verify Chrome Headless Shell %s\n' "$platform" >&2
        exit 1
    fi
fi

work=$(mktemp -d "$cache/runtime-$platform.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
unzip -q "$archive" -d "$work"
browser="$work/chrome-headless-shell-$platform"
libraries="$cache/libs-$version-$platform"
if [[ ! -f $libraries/installed-packages ]]; then
    mkdir "$work/libs"
    docker run --rm --platform "linux/$arch" \
        -v "$browser:/browser:ro" -v "$work/libs:/output" debian:bookworm-slim bash -ec '
            apt-get -qq update
            DEBIAN_FRONTEND=noninteractive apt-get install -qy --no-install-recommends \
                libasound2 libatk-bridge2.0-0 libatk1.0-0 libatspi2.0-0 libdbus-1-3 \
                libexpat1 libgbm1 libglib2.0-0 libnspr4 libnss3 libudev1 libx11-6 \
                libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3 libxkbcommon0 \
                libxrandr2 libfontconfig1 fonts-liberation >/dev/null
            ldd /browser/chrome-headless-shell > /tmp/browser-dependencies
            if grep "not found" /tmp/browser-dependencies; then exit 1; fi
            mkdir /output/fontconfig /output/fonts
            while read -r soname library; do
                case "$soname" in libc.so.6|libm.so.6|libdl.so.2|libpthread.so.0|librt.so.1|libresolv.so.2) continue ;; esac
                cp -L "$library" "/output/$soname"
            done < <(awk '\''$2 == "=>" && $3 ~ /^\// {print $1,$3}'\'' /tmp/browser-dependencies)
            for library in /usr/lib/*/libnssckbi.so /usr/lib/*/libsoftokn3.so /usr/lib/*/libfreeblpriv3.so; do
                cp -L "$library" /output/
            done
            cp -L /usr/lib/*/libfontconfig.so.1 /output/
            cp -L /usr/lib/*/libfreetype.so.6 /output/
            cp -L /usr/lib/*/libbrotlidec.so.1 /usr/lib/*/libbrotlicommon.so.1 /output/
            cp /usr/share/fonts/truetype/liberation/*.ttf /output/fonts/
            dpkg-query -W -f="\${binary:Package} \${Version}\n" > /output/installed-packages
            chown -R "$(stat -c "%u:%g" /output)" /output
        '
    mv "$work/libs" "$libraries"
fi

cp -R "$browser/." "$destination/"
cp -R "$libraries" "$destination/lib"
cat > "$destination/chrome" <<'EOF'
#!/bin/sh
set -eu
directory=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
export LD_LIBRARY_PATH="$directory/lib"
if [ ! -r /etc/fonts/fonts.conf ]; then
    export FONTCONFIG_FILE="$directory/lib/fontconfig/fonts.conf"
fi
exec "$directory/chrome-headless-shell" "$@"
EOF
cat > "$destination/lib/fontconfig/fonts.conf" <<'EOF'
<?xml version="1.0"?>
<!DOCTYPE fontconfig SYSTEM "urn:fontconfig:fonts.dtd">
<fontconfig>
  <dir prefix="relative">../fonts</dir>
  <cachedir prefix="xdg">fontconfig</cachedir>
</fontconfig>
EOF
chmod 0755 "$destination/chrome"
