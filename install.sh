#!/bin/bash
# Installs seiri into ~/.local/bin. No sudo.
#   curl -fsSL https://raw.githubusercontent.com/real-kijmoshi/seiri/main/install.sh | bash
set -euo pipefail

tmp=""
main() {
  local o a to dir url want got
  case "$(uname -s)" in Darwin) o=darwin;; Linux) o=linux;; *) echo "seiri runs on macOS and Linux."; exit 1;; esac
  case "$(uname -m)" in arm64|aarch64) a=arm64;; x86_64) a=amd64;; *) echo "Unknown processor."; exit 1;; esac
  to="$HOME/.local/bin"
  mkdir -p "$to"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT

  # Only a downloaded folder has binaries next to this script. Piped from curl there is no script file.
  dir=/nowhere
  case "$0" in */install.sh|install.sh) dir="$(dirname "$0")";; esac
  if [ -f "$dir/bin/seiri-$o-$a" ]; then
    cp "$dir/bin/seiri-$o-$a" "$tmp/seiri"
  else
    url="https://github.com/real-kijmoshi/seiri/releases/latest/download"
    curl -fsSL "$url/seiri-$o-$a" -o "$tmp/seiri"
    curl -fsSL "$url/SHA256SUMS" -o "$tmp/sums"
    want="$(awk -v f="seiri-$o-$a" '$2 == f {print $1}' "$tmp/sums")"
    if command -v sha256sum >/dev/null; then got="$(sha256sum "$tmp/seiri")"; else got="$(shasum -a 256 "$tmp/seiri")"; fi
    [ -n "$want" ] && [ "$want" = "${got%% *}" ] || { echo "The download is damaged. Nothing was installed."; exit 1; }
  fi
  install -m 755 "$tmp/seiri" "$to/seiri"
  xattr -d com.apple.quarantine "$to/seiri" 2>/dev/null || true
  if [ -f "$to/tidy" ] && "$to/tidy" version 2>/dev/null | grep -q '^0\.[123]\.0$'; then rm "$to/tidy"; echo "Removed the old tidy."; fi

  echo "Installed seiri $("$to/seiri" version) in $to"
  case ":$PATH:" in
    *":$to:"*) echo "Run: seiri demo";;
    *) echo "Add it to your PATH, then open a new terminal:"
       echo "  echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.${SHELL##*/}rc"
       echo "Or run it now: $to/seiri demo";;
  esac
}
main "$@"
