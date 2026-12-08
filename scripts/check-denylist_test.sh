#!/usr/bin/env bash
# Test for scripts/check-denylist.sh. Run: bash scripts/check-denylist_test.sh
set -u
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-denylist.sh"
FAILED=0

fail() { echo "FAIL: $*"; FAILED=1; }
pass() { echo "PASS: $*"; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

mkdir "$TMP/repo" "$TMP/outside"
cd "$TMP/repo" || exit 1
git init -q .
git config user.email test@example.com
git config user.name test

# Case 1: a tracked file containing a denied term -> exit 1, output has the term.
echo "Welcome to Contoso Widgets" > bad.txt
git add bad.txt
out="$(OPSVISION_DENYLIST=contoso bash "$SCRIPT" 2>/dev/null)"
rc=$?
if [ "$rc" -eq 1 ]; then pass "match exits 1"; else fail "match: expected exit 1, got $rc"; fi
if printf '%s' "$out" | grep -qi 'contoso'; then pass "output names term"; else fail "output missing term: $out"; fi
if printf '%s' "$out" | grep -q '^bad.txt:1:'; then pass "output has file:line"; else fail "output missing file:line: $out"; fi

# Case 2: only clean files -> exit 0.
git rm -q -f --cached bad.txt
rm -f bad.txt
echo "nothing to see here" > clean.txt
git add clean.txt
OPSVISION_DENYLIST=contoso bash "$SCRIPT" >/dev/null 2>&1
rc=$?
if [ "$rc" -eq 0 ]; then pass "clean exits 0"; else fail "clean: expected exit 0, got $rc"; fi

# Case 3: no list configured -> exit 0 with warning on stderr.
err="$(env -u OPSVISION_DENYLIST bash "$SCRIPT" 2>&1 >/dev/null)"
rc=$?
if [ "$rc" -eq 0 ]; then pass "unset exits 0"; else fail "unset: expected exit 0, got $rc"; fi
if printf '%s' "$err" | grep -q 'no denylist configured'; then pass "unset warns"; else fail "unset: missing warning: $err"; fi

QUIET_MSG='check-denylist: denied terms found (details withheld; run locally)'
QUIET_LIST="$(printf 'unrelated-term\nzz-canary-term-7f3a')"
LEAK_FILE=zz-leak-file-7f3a.txt
SUMMARY="$TMP/step-summary.md"
: > "$SUMMARY"

OPSVISION_DENYLIST="$QUIET_LIST" bash "$SCRIPT" --quiet >/dev/null 2>&1
rc=$?
if [ "$rc" -eq 0 ]; then pass "quiet clean exits 0"; else fail "quiet clean: expected exit 0, got $rc"; fi

printf 'first line\nsee Zz-Canary-Term-7f3a here\n' > "$LEAK_FILE"
git add "$LEAK_FILE"

out="$(OPSVISION_DENYLIST="$QUIET_LIST" GITHUB_STEP_SUMMARY="$SUMMARY" bash "$SCRIPT" --quiet 2>&1)"
rc=$?
if [ "$rc" -eq 1 ]; then pass "quiet match exits 1"; else fail "quiet match: expected exit 1, got $rc"; fi
if [ "$out" = "$QUIET_MSG" ]; then pass "quiet output is the generic line"; else fail "quiet output is not exactly the generic line"; fi
if printf '%s' "$out" | grep -qi 'zz-canary-term-7f3a'; then fail "quiet output leaks the matched term"; else pass "quiet output withholds the matched term"; fi
if printf '%s' "$out" | grep -qi 'unrelated-term'; then fail "quiet output leaks an unmatched term"; else pass "quiet output withholds unmatched terms"; fi
if printf '%s' "$out" | grep -qF "$LEAK_FILE"; then fail "quiet output leaks the file name"; else pass "quiet output withholds the file name"; fi
if printf '%s' "$out" | grep -qF ':2:'; then fail "quiet output leaks the line number"; else pass "quiet output withholds the line number"; fi
if [ ! -s "$SUMMARY" ]; then pass "quiet leaves the step summary empty"; else fail "quiet wrote to the step summary"; fi

out="$(OPSVISION_DENYLIST="$QUIET_LIST" GITHUB_STEP_SUMMARY="$SUMMARY" bash -x "$SCRIPT" --quiet 2>&1)"
rc=$?
if [ "$rc" -eq 1 ]; then pass "quiet under xtrace exits 1"; else fail "quiet under xtrace: expected exit 1, got $rc"; fi
if printf '%s' "$out" | grep -qi -e 'zz-canary-term-7f3a' -e 'unrelated-term'; then fail "quiet under xtrace leaks a term"; else pass "quiet under xtrace withholds terms"; fi
if printf '%s' "$out" | grep -qF "$LEAK_FILE"; then fail "quiet under xtrace leaks the file name"; else pass "quiet under xtrace withholds the file name"; fi
if [ ! -s "$SUMMARY" ]; then pass "quiet under xtrace leaves the step summary empty"; else fail "quiet under xtrace wrote to the step summary"; fi

out="$(OPSVISION_DENYLIST="$QUIET_LIST" bash "$SCRIPT" . --quiet 2>&1)"
rc=$?
if [ "$rc" -eq 1 ]; then pass "quiet after a pathspec exits 1"; else fail "quiet after a pathspec: expected exit 1, got $rc"; fi
if [ "$out" = "$QUIET_MSG" ]; then pass "quiet after a pathspec prints only the generic line"; else fail "quiet after a pathspec is not exactly the generic line"; fi

mkdir sub
echo "nothing here either" > sub/clean.txt
git add sub/clean.txt
for args in "--quiet sub" "sub --quiet"; do
  # shellcheck disable=SC2086
  out="$(OPSVISION_DENYLIST="$QUIET_LIST" bash "$SCRIPT" $args 2>&1)"
  rc=$?
  if [ "$rc" -eq 0 ]; then pass "pathspec ($args) skips the leak file"; else fail "pathspec ($args): expected exit 0, got $rc"; fi
  if [ -z "$out" ]; then pass "pathspec ($args) prints nothing"; else fail "pathspec ($args) printed output"; fi
done

PERIOD_FILE=period.txt
echo "Welcome to zz-canary-term-7f3a." > "$PERIOD_FILE"
git add "$PERIOD_FILE"
out="$(OPSVISION_DENYLIST="$(printf ' \tzz-canary-term-7f3a \t')" bash "$SCRIPT" "$PERIOD_FILE" 2>/dev/null)"
rc=$?
if [ "$rc" -eq 1 ]; then pass "padded term exits 1"; else fail "padded term: expected exit 1, got $rc"; fi
if [ "$out" = "$PERIOD_FILE:1:zz-canary-term-7f3a" ]; then pass "padded term matches the bare name"; else fail "padded term: output is not the trimmed file:line:term"; fi
out="$(OPSVISION_DENYLIST="$(printf 'other-term\r\n  zz-canary-term-7f3a\t\r\nlast-term\r\n')" bash "$SCRIPT" "$PERIOD_FILE" 2>/dev/null)"
rc=$?
if [ "$rc" -eq 1 ]; then pass "CRLF list with a padded middle term exits 1"; else fail "CRLF list with a padded middle term: expected exit 1, got $rc"; fi
if [ "$out" = "$PERIOD_FILE:1:zz-canary-term-7f3a" ]; then pass "CRLF list with a padded middle term matches the bare name"; else fail "CRLF list with a padded middle term: output is not the trimmed file:line:term"; fi

printf 'other-term\r\n  zz-canary-term-7f3a\t\r\n' > .denylist
out="$(env -u OPSVISION_DENYLIST bash "$SCRIPT" "$PERIOD_FILE" 2>/dev/null)"
rc=$?
if [ "$rc" -eq 1 ]; then pass ".denylist file exits 1"; else fail ".denylist file: expected exit 1, got $rc"; fi
if [ "$out" = "$PERIOD_FILE:1:zz-canary-term-7f3a" ]; then pass ".denylist file matches the bare name"; else fail ".denylist file: output is not the trimmed file:line:term"; fi
OPSVISION_DENYLIST=definitely-absent-term bash "$SCRIPT" "$PERIOD_FILE" >/dev/null 2>&1
rc=$?
if [ "$rc" -eq 0 ]; then pass "OPSVISION_DENYLIST wins over .denylist"; else fail "OPSVISION_DENYLIST over .denylist: expected exit 0, got $rc"; fi
OPSVISION_DENYLIST=$' \t\n' bash "$SCRIPT" "$PERIOD_FILE" >/dev/null 2>&1
rc=$?
if [ "$rc" -eq 1 ]; then pass "a blank OPSVISION_DENYLIST falls back to .denylist"; else fail "blank OPSVISION_DENYLIST: expected exit 1 from .denylist, got $rc"; fi
rm -f .denylist

NO_TERMS_MSG='check-denylist: the denylist has no terms, so nothing was scanned'
out="$(OPSVISION_DENYLIST="$(printf '  \n\t\n')" bash "$SCRIPT" --quiet 2>&1)"
rc=$?
if [ "$rc" -eq 2 ]; then pass "quiet whitespace-only list exits 2"; else fail "quiet whitespace-only list: expected exit 2, got $rc"; fi
if [ "$out" = "$NO_TERMS_MSG" ]; then pass "quiet whitespace-only list says nothing was scanned"; else fail "quiet whitespace-only list: missing no-terms line: $out"; fi

GREP_FAIL_MSG='check-denylist: git grep failed, so the scan is incomplete'
NOT_REPO="$TMP/outside"
if (cd "$NOT_REPO" && GIT_CEILING_DIRECTORIES="$TMP" git rev-parse --git-dir >/dev/null 2>&1); then
  fail "outside dir is inside a git repo"
fi
for mode in default quiet; do
  flag=()
  [ "$mode" = quiet ] && flag=(--quiet)
  out="$(cd "$NOT_REPO" && GIT_CEILING_DIRECTORIES="$TMP" OPSVISION_DENYLIST="$QUIET_LIST" bash "$SCRIPT" ${flag[@]+"${flag[@]}"} 2>&1)"
  rc=$?
  if [ "$rc" -eq 2 ]; then pass "$mode outside a repo exits 2"; else fail "$mode outside a repo: expected exit 2, got $rc"; fi
  if [ "$out" = "$GREP_FAIL_MSG" ]; then pass "$mode outside a repo prints only the git grep failure"; else fail "$mode outside a repo is not exactly the git grep failure line"; fi
  if printf '%s' "$out" | grep -qi -e 'zz-canary-term-7f3a' -e 'unrelated-term'; then fail "$mode outside a repo leaks a term"; else pass "$mode outside a repo withholds terms"; fi
done

exit "$FAILED"
