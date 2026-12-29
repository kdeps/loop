#!/bin/sh
# Test install.sh: build a release for this computer, serve it on this
# computer, install from it, and check what the script does with a damaged
# download.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
port=18300
base="http://127.0.0.1:$port"

case "$(uname -s)" in Darwin) os=darwin ;; *) os=linux ;; esac
case "$(uname -m)" in arm64 | aarch64) arch=arm64 ;; *) arch=amd64 ;; esac
asset="loop_${os}_${arch}.tar.gz"

sum() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi
}

mkdir -p "$work/stage" "$work/rel/latest/download" "$work/rel/download/v9.9.9"
(cd "$root" && go build -ldflags "-X main.version=v9.9.9" -o "$work/stage/loop" .)
tar -C "$work/stage" -czf "$work/rel/latest/download/$asset" loop
(cd "$work/rel/latest/download" && sum "$asset" >checksums.txt && cp "$asset" checksums.txt ../../download/v9.9.9/)

(cd "$work/rel" && exec python3 -m http.server "$port" --bind 127.0.0.1 >/dev/null 2>&1) &
server=$!
trap 'kill "$server" 2>/dev/null || true' EXIT
sleep 2

install() {
  HOME="$work/home" NO_PROXY=127.0.0.1 no_proxy=127.0.0.1 LOOP_NO_KDEPS=1 LOOP_DOWNLOAD_BASE="$base" \
    LOOP_BIN_DIR="$1" LOOP_VERSION="${2:-}" sh "$root/install.sh"
}

echo "--- the latest release"
install "$work/bin"
[ "$("$work/bin/loop" version)" = "loop v9.9.9" ] || { echo "FAIL: loop was not installed"; exit 1; }

echo "--- a named release, over the installed one"
install "$work/bin" 9.9.9
[ "$("$work/bin/loop" version)" = "loop v9.9.9" ] || { echo "FAIL: the update broke loop"; exit 1; }

echo "--- a release that does not exist"
if install "$work/none" v0.0.1; then echo "FAIL: a missing release must fail"; exit 1; fi

echo "--- a damaged download"
echo "0000  $asset" >"$work/rel/latest/download/checksums.txt"
if install "$work/bad"; then echo "FAIL: a wrong checksum must fail"; exit 1; fi
[ ! -e "$work/bad/loop" ] || { echo "FAIL: a damaged download was installed"; exit 1; }

echo "PASS"
