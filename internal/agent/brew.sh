#!/bin/sh
# Written by contain. Homebrew is outside the lock, so installing goes through
# contain, if the user's settings allow it. Everything else runs normally.
for real in /opt/homebrew/bin/brew /usr/local/bin/brew; do [ -x "$real" ] && break; done
[ "$1" = install ] || exec "$real" "$@"
shift
q=
for a in "$@"; do
  case "$a" in
    --formula | --formulae | -q | --quiet) ;;
    -*) echo "brew: inside contain, \"brew install\" does not take $a. Ask the user to run it." >&2; exit 1 ;;
    *[!a-zA-Z0-9@+._-]*) echo "brew: inside contain, only plain package names can be installed. Ask the user to run it." >&2; exit 1 ;;
    *) q="$q&f=$(printf %s "$a" | sed 's/+/%2B/g')" ;;
  esac
done
[ -n "$q" ] || { echo "brew: no package named" >&2; exit 1; }
curl -sSN --noproxy '' -x "$CONTAIN_HELPER" "http://contain.internal/brew?$q" |
  awk 'BEGIN {c = 1} /^contain-exit [0-9]+$/ {c = $2; next} {print; fflush()} END {exit c}'
