#!/usr/bin/env bash
set -euo pipefail

arch=$1
destination=$2
cache=${FNMVDL_MEDIA_CACHE:-"${TMPDIR:-/tmp}/fnmvdl-media"}
ytdlp_release=2026.11.23
ffmpeg_release=autobuild-2026-11-28-13-45

case "$arch" in
    amd64)
        ytdlp_asset=yt-dlp_linux
        ytdlp_sha=249ddb058234276bc449b9cd9492aad9f133bda5923c61a9e39983ae114ef17d
        ffmpeg_build=ffmpeg-n9.1-6-gb2efecda3d-linux64-lgpl-9.1
        ffmpeg_sha=7f91679d65b5443cf9f2944bebb19a2a386aee8244ee9f5a72d13c8e74508e80
        ;;
    arm64)
        ytdlp_asset=yt-dlp_linux_aarch64
        ytdlp_sha=fb847a2e4a9ddc8cf5fcfb4bb7f42ba8969ecf72068def0278074f9d300bd13c
        ffmpeg_build=ffmpeg-n9.1-6-gb2efecda3d-linuxarm64-lgpl-9.1
        ffmpeg_sha=8e9d939a9519e451495f83197a1c65ac7c374299fbe99849fb6a3bd8f27d9a55
        ;;
    *) printf 'Unsupported media tool architecture: %s\n' "$arch" >&2; exit 2 ;;
esac

mkdir -p "$cache" "$destination/bin" "$destination/licenses"

matches_checksum() {
    local actual
    actual=$(shasum -a 256 "$2")
    [[ $1 == "${actual%% *}" ]]
}

fetch() {
    local url=$1 expected=$2 target="$cache/$3" partial
    if [[ -f $target ]] && matches_checksum "$expected" "$target"; then
        return
    fi
    partial=$(mktemp "$target.XXXXXXXX")
    if curl -fsSL --retry 2 --max-time 180 "$url" -o "$partial" && matches_checksum "$expected" "$partial"; then
        mv -f "$partial" "$target"
    else
        rm -f "$partial"
        printf 'Unable to download or verify %s\n' "$url" >&2
        return 1
    fi
}

ytdlp_repository=https://github.com/yt-dlp/yt-dlp
ffmpeg_repository=https://github.com/BtbN/FFmpeg-Builds
fetch "$ytdlp_repository/releases/download/$ytdlp_release/$ytdlp_asset" "$ytdlp_sha" "$ytdlp_asset"
fetch "$ffmpeg_repository/releases/download/$ffmpeg_release/$ffmpeg_build.tar.xz" "$ffmpeg_sha" "$ffmpeg_build.tar.xz"

install -m 0755 "$cache/$ytdlp_asset" "$destination/bin/yt-dlp"
tar -xOf "$cache/$ffmpeg_build.tar.xz" "$ffmpeg_build/bin/ffmpeg" > "$destination/bin/ffmpeg"
chmod 0755 "$destination/bin/ffmpeg"
tar -xOf "$cache/$ffmpeg_build.tar.xz" "$ffmpeg_build/LICENSE.txt" > "$destination/licenses/FFmpeg.txt"
cat > "$destination/licenses/SOURCES.txt" <<EOF
yt-dlp $ytdlp_release, standalone Linux build (GPLv3+)
$ytdlp_repository/releases/tag/$ytdlp_release
$ytdlp_repository/blob/$ytdlp_release/THIRD_PARTY_LICENSES.txt

FFmpeg $ffmpeg_build
$ffmpeg_repository/releases/tag/$ffmpeg_release
https://github.com/FFmpeg/FFmpeg/tree/b2efecda3d
EOF
