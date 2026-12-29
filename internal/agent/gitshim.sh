#!/bin/sh
# Written by contain. The project's .git/config is locked, so this points git at
# a private copy of it. contain checks the copy and carries safe changes over.
# Nothing depends on this script being used: without it, git simply cannot
# change its settings.
for real in /opt/homebrew/bin/git /usr/local/bin/git /usr/bin/git; do [ -x "$real" ] && break; done
W=$CONTAIN_WORK
G=$HOME/.contain-git/.git

# contain.log cannot be read here, so "git add ." would fail on it.
if [ -n "$W" ] && [ -d "$W/.git/info" ] && ! grep -qx /contain.log "$W/.git/info/exclude" 2>/dev/null; then
  printf '\n# written by contain\n/contain.log\n' 2>/dev/null >> "$W/.git/info/exclude"
fi

[ -n "$W" ] && [ -n "$CONTAIN_GIT" ] && [ -z "$GIT_DIR" ] && [ -f "$G/config" ] || exec "$real" "$@"

# Find the command and the folder it applies to.
dir=$PWD want= cmd= new_in=.
for a in "$@"; do
  case "$want" in
    C) dir=$(cd "$dir" 2>/dev/null && cd "$a" 2>/dev/null && pwd -P); want=; continue ;;
    skip) want=; continue ;;
  esac
  if [ -n "$cmd" ]; then # git init [options] [folder]
    case "$a" in
      -b | --initial-branch | --template | --separate-git-dir | --object-format | --ref-format) want=skip ;;
      -*) ;;
      *) new_in=$a ;;
    esac
    continue
  fi
  case "$a" in
    -C) want=C ;;
    -c | --namespace | --exec-path | --config-env) want=skip ;;
    --git-dir* | --work-tree* | --bare) exec "$real" "$@" ;;
    -*) ;;
    *) cmd=$a; [ "$cmd" = init ] || break ;;
  esac
done

links() {
  mkdir -p "$W/.git/objects" "$W/.git/refs" "$W/.git/logs" "$W/.git/info"
  for n in objects refs logs info hooks packed-refs shallow modules worktrees lfs rr-cache; do
    [ -L "$G/$n" ] || ln -s "$W/.git/$n" "$G/$n"
  done
}

case "$cmd" in
  clone | fsck | gc | pack-refs | prune | refs | repack) exec "$real" "$@" ;; # never change settings
  init)
    [ "$(cd "$dir" 2>/dev/null && cd "$new_in" 2>/dev/null && pwd -P)" = "$W" ] || exec "$real" "$@" # may not exist yet
    if [ ! -e "$W/.git/HEAD" ]; then
      N=$HOME/.contain-git/new; rm -rf "$N"; mkdir -p "$N"
      (cd "$HOME" && GIT_DIR=$N/.git "$real" init -q "--initial-branch=$("$real" config --get init.defaultBranch || echo main)") || exit
      rm -rf "$W/.git/objects" "$W/.git/refs" 2>/dev/null
      mv "$N/.git/objects" "$N/.git/refs" "$W/.git/" && mv "$N/.git/config" "$G/config" && links && mv "$N/.git/HEAD" "$W/.git/HEAD" || exit
      new=1
    fi
    links
    branch=; prev=
    for a in "$@"; do
      case "$prev" in -b | --initial-branch) branch=$a ;; esac
      case "$a" in --initial-branch=*) branch=${a#*=} ;; esac
      prev=$a
    done
    [ -n "$new" ] && [ -n "$branch" ] && printf 'ref: refs/heads/%s\n' "$branch" > "$W/.git/HEAD"
    echo "Initialized Git repository in $W/.git/"
    exit 0 ;;
esac

found=$(cd "$dir" 2>/dev/null && "$real" rev-parse --absolute-git-dir 2>/dev/null)
if [ "$found" = "$W/.git" ]; then
  links
  export GIT_DIR="$W/.git" GIT_COMMON_DIR="$G" GIT_WORK_TREE="$W"
fi
exec "$real" "$@"
