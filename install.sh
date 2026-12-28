#!/bin/bash
# Installs seiri into ~/.local/bin. No sudo.
set -euo pipefail
cd "$(dirname "$0")"
case "$(uname -s)" in Darwin) o=darwin;; Linux) o=linux;; *) echo "seiri runs on macOS and Linux."; exit 1;; esac
case "$(uname -m)" in arm64|aarch64) a=arm64;; x86_64) a=amd64;; *) echo "Unknown processor."; exit 1;; esac
to="$HOME/.local/bin"
mkdir -p "$to"
install -m 755 "bin/seiri-$o-$a" "$to/seiri"
xattr -d com.apple.quarantine "$to/seiri" 2>/dev/null || true
if [ -f "$to/tidy" ] && "$to/tidy" version 2>/dev/null | grep -q '^0\.[123]\.0$'; then rm "$to/tidy"; echo "Removed the old tidy."; fi
echo "Installed $("$to/seiri" version) in $to"
case ":$PATH:" in
  *":$to:"*) echo "Run: seiri demo";;
  *) echo "Add it to your PATH, then open a new terminal:"
     echo "  echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.${SHELL##*/}rc"
     echo "Or run it now: $to/seiri demo";;
esac
