#!/bin/sh
# Installs contain into ~/.local/bin. It downloads one program, checks its
# fingerprint, and copies it. It never asks for an admin password.
set -eu

main() {
  # Set to the GitHub releases address when the project is published.
  base="${CONTAIN_URL:-}"
  dest="${CONTAIN_INSTALL_DIR:-$HOME/.local/bin}"
  [ -n "$base" ] || fail "contain has not been published yet. Build it with: go build ./cmd/contain"
  [ "$(uname -s)" = Darwin ] || fail "contain only works on macOS for now."
  case "$(uname -m)" in
    arm64) file=contain-darwin-arm64 ;;
    x86_64) file=contain-darwin-amd64 ;;
    *) fail "unsupported processor: $(uname -m)" ;;
  esac

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL "$base/$file" -o "$tmp/$file"
  curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"
  grep " $file\$" "$tmp/checksums.txt" > "$tmp/expected" || fail "no fingerprint found for $file"
  (cd "$tmp" && shasum -a 256 -c expected >/dev/null 2>&1) || fail "the download does not match its fingerprint. Nothing was installed."

  mkdir -p "$dest"
  chmod 755 "$tmp/$file"
  mv -f "$tmp/$file" "$dest/contain"
  echo "Installed $("$dest/contain" version) in $dest"
  case ":$PATH:" in
    *":$dest:"*) echo "Go to a project folder and run: contain claude" ;;
    *) echo "Add $dest to your PATH, then run: contain claude" ;;
  esac
}

fail() { echo "contain: $1" >&2; exit 1; }

# Called last, so a download cut off halfway does nothing.
main
