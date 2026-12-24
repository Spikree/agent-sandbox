#!/bin/sh
# Written by contain. macOS does not let locked programs see the process list,
# so these ask contain, which only reports processes inside this lock.
ask() { curl -sS --max-time 90 --noproxy '' -x "$CONTAIN_HELPER" "http://contain.internal/$1"; }
name=${0##*/}
case "$name" in
  open)
    for a in "$@"; do case "$a" in http://*) ask "open?url=$a"; exit ;; esac; done
    echo "open: inside contain, only http://localhost pages can be opened" >&2; exit 1 ;;
  ps)
    want=; prev=
    for a in "$@"; do case "$prev" in -p) want=$a ;; esac; prev=$a; done
    if [ -n "$want" ]; then ask ps | awk -v p=",$want," 'NR==1 || index(p, "," $1 ",") {print; if (NR>1) f=1} END {exit !f}'
    else ask ps; fi ;;
  lsof)
    port=; brief=
    for a in "$@"; do
      case "$a" in -*t*) case "$a" in --*) ;; *) brief=1 ;; esac ;; esac
      case "$a" in *:[0-9]*) port=${a##*:} ;; esac
    done
    [ -n "$port" ] || { echo "lsof: inside contain, only -i :PORT is supported" >&2; exit 1; }
    out=$(ask "port?n=$port"); [ -n "$out" ] || exit 1
    if [ -n "$brief" ]; then echo "$out"; else echo "PID"; echo "$out"; fi ;;
  pgrep | pkill | killall)
    sig=-TERM full= pat=
    for a in "$@"; do
      case "$a" in
        -f) full=1 ;; -[0-9]* | -[A-Z]*) sig=$a ;; -*f*) full=1 ;; -*) ;; *) pat=$a ;;
      esac
    done
    [ -n "$pat" ] || { echo "$name: no pattern" >&2; exit 2; }
    # Like the real ones, leave out this command and the programs that started it.
    pids=$(ask ps | PAT="$pat" FULL="$full" SELF="$$" awk 'NR>1 {
      pid[NR] = $1; up[$1] = $2; t = $0; sub(/^ *[0-9]+ +[0-9]+ +/, "", t)
      if (ENVIRON["FULL"] == "") { split(t, w, " "); t = w[1]; sub(/.*\//, "", t) }
      hit[NR] = t ~ ENVIRON["PAT"]
    } END {
      for (p = ENVIRON["SELF"]; p in up && !(p in skip); p = up[p]) skip[p] = 1
      for (i in pid) if (hit[i] && !(pid[i] in skip) && !(up[pid[i]] == ENVIRON["SELF"])) print pid[i] }')
    [ -n "$pids" ] || exit 1
    if [ "$name" = pgrep ]; then echo "$pids"; else kill "$sig" $pids; fi ;;
esac
