#!/bin/sh
# notes.sh VERSION: print CHANGELOG.md's section for VERSION (v1.2.3), and
# fail when there is none.
set -eu
v=${1#v}
notes=$(awk -v h="## [$v]" 'index($0, h) == 1 { p = 1; next } /^## \[/ { p = 0 } p' CHANGELOG.md)
[ -n "$(echo "$notes" | tr -d '[:space:]')" ] || { echo "notes.sh: CHANGELOG.md has no section for $v" >&2; exit 1; }
echo "$notes"
