#!/usr/bin/env bash
# Name guard: fail if any tracked file contains a denied term.
#
# Usage: scripts/check-denylist.sh [--quiet] [path...]
#
# --quiet (in any position) stops at the first match and prints only a generic
# failure, for logs others can read (CI). In quiet mode an empty term list
# exits 2 instead of passing. Pathspecs are passed to git grep unchecked, and
# unknown flags are treated as pathspecs.
#
# Terms are newline-separated and come from $OPSVISION_DENYLIST (e.g. a CI
# secret) or, if that is unset/empty, the untracked file .denylist in the
# current directory. Leading and trailing blanks are trimmed from each term.
# Matching is case-insensitive and fixed-string, over
# tracked files only (git grep). Binary files are skipped.
#
# Prints file:line:term for each match and exits 1 if any are found.
# Exits 0 (with a warning on stderr) if no list is configured. Exits 2 when
# the scan could not run: git grep failed, or quiet mode had no terms.
set -u

quiet=0
paths=()
for arg in "$@"; do
  if [ "$arg" = "--quiet" ]; then
    quiet=1
    set +x
  else
    paths+=("$arg")
  fi
done

terms=""
if [ -n "${OPSVISION_DENYLIST:-}" ]; then
  terms="$OPSVISION_DENYLIST"
elif [ -f .denylist ]; then
  terms="$(cat .denylist)"
fi

# Drop CR characters, trim blanks around each term, and drop blank lines (an
# empty pattern would match everything).
terms="$(printf '%s\n' "$terms" | tr -d '\r' | sed -e 's/^[[:blank:]]*//' -e 's/[[:blank:]]*$//' -e '/^[[:space:]]*$/d')"

if [ -z "$terms" ] && [ "$quiet" -eq 1 ]; then
  echo "check-denylist: the denylist has no terms, so nothing was scanned" >&2
  exit 2
fi

if [ -z "$terms" ]; then
  echo "check-denylist: no denylist configured (set OPSVISION_DENYLIST or create .denylist); skipping" >&2
  exit 0
fi

found=0
while IFS= read -r term; do
  [ -z "$term" ] && continue
  # -I skips binary files.
  matches="$(git grep -n -i -F -I -e "$term" -- ${paths[@]+"${paths[@]}"} 2>/dev/null)"
  rc=$?
  if [ "$rc" -gt 1 ]; then
    echo "check-denylist: git grep failed, so the scan is incomplete" >&2
    exit 2
  fi
  if [ -n "$matches" ]; then
    found=1
    [ "$quiet" -eq 1 ] && break
    # Report file:line:term without echoing the surrounding content.
    printf '%s\n' "$matches" | awk -F: -v t="$term" '{ print $1 ":" $2 ":" t }'
  fi
done <<EOF
$terms
EOF

if [ "$found" -ne 0 ]; then
  if [ "$quiet" -eq 1 ]; then
    echo "check-denylist: denied terms found (details withheld; run locally)" >&2
  else
    echo "check-denylist: denied terms found in tracked files" >&2
  fi
  exit 1
fi
exit 0
