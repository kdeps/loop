#!/bin/sh
# Install loop on Linux or macOS. It needs no Go and no root.
#
#   curl -LsSf https://raw.githubusercontent.com/kdeps/loop/main/install.sh | sh
#
# Variables:
#   LOOP_VERSION    the release to install, such as v0.1.0 (default: the latest)
#   LOOP_BIN_DIR    the folder to install into (default: ~/.local/bin)
#   LOOP_NO_KDEPS   set to 1 to leave kdeps alone. loop needs kdeps to run, so
#                   without this the script installs kdeps when it is missing

set -eu

main() {
  version=${LOOP_VERSION:-}
  bin_dir=${LOOP_BIN_DIR:-$HOME/.local/bin}
  # For the tests of this script: another place that serves the release files.
  base=${LOOP_DOWNLOAD_BASE:-https://github.com/kdeps/loop/releases}

  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "This script installs loop on Linux and macOS. On Windows, use install.ps1." ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "There is no loop for $(uname -m)." ;;
  esac

  if command -v curl >/dev/null 2>&1; then
    fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }
  elif command -v wget >/dev/null 2>&1; then
    fetch() { wget -q -O "$2" "$1"; }
  else
    fail "Install curl or wget first."
  fi

  if [ -n "$version" ]; then
    case "$version" in v*) ;; *) version="v$version" ;; esac
    from="$base/download/$version"
  else
    from="$base/latest/download"
  fi

  asset="loop_${os}_${arch}.tar.gz"
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT

  echo "Downloading loop for $os $arch..."
  fetch "$from/$asset" "$work/$asset" || fail "Could not download $from/$asset"
  fetch "$from/checksums.txt" "$work/checksums.txt" || fail "Could not download the checksums of the release."

  want=$(awk -v name="$asset" '$2 == name || $2 == "*" name { print $1 }' "$work/checksums.txt")
  [ -n "$want" ] || fail "The checksums of the release do not name $asset."
  if command -v sha256sum >/dev/null 2>&1; then
    got=$(sha256sum "$work/$asset" | awk '{ print $1 }')
  elif command -v shasum >/dev/null 2>&1; then
    got=$(shasum -a 256 "$work/$asset" | awk '{ print $1 }')
  else
    fail "Install sha256sum or shasum first: the script checks the download with it."
  fi
  [ "$got" = "$want" ] || fail "The download is damaged: its checksum is wrong. Run the script again."

  tar -xzf "$work/$asset" -C "$work" loop
  mkdir -p "$bin_dir"
  # Write beside the old program and rename, so that a running loop goes on.
  cp "$work/loop" "$bin_dir/.loop.new"
  chmod 755 "$bin_dir/.loop.new"
  mv -f "$bin_dir/.loop.new" "$bin_dir/loop"
  echo "Installed $("$bin_dir/loop" version) in $bin_dir"

  case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *)
      echo
      echo "$bin_dir is not in your PATH. Add this line to the file of your shell (~/.bashrc, ~/.zshrc):"
      echo "  export PATH=\"$bin_dir:\$PATH\""
      ;;
  esac

  if command -v kdeps >/dev/null 2>&1 || [ -x "$bin_dir/kdeps" ]; then
    :
  elif [ "${LOOP_NO_KDEPS:-}" = "1" ]; then
    echo
    echo "loop runs its agent with kdeps, which is not installed. Install it with:"
    echo "  curl -LsSf https://raw.githubusercontent.com/kdeps/kdeps/main/install.sh | sh"
  else
    echo
    echo "loop runs its agent with kdeps. Installing kdeps..."
    fetch https://raw.githubusercontent.com/kdeps/kdeps/main/install.sh "$work/kdeps-install.sh" ||
      fail "Could not download the installer of kdeps. Install kdeps yourself: https://github.com/kdeps/kdeps"
    sh "$work/kdeps-install.sh" -b "$bin_dir"
  fi

  echo
  echo "Start it in a project folder:  loop"
  echo "Check the setup:               loop doctor"
}

fail() {
  echo "install.sh: $1" >&2
  exit 1
}

# The whole script is read before it runs, so a download that stops in the
# middle runs nothing.
main "$@"
