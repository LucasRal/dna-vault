#!/usr/bin/env bash
# Tests scripts/name-check.sh in a throwaway git repository (run by make test).
# The words used here are made up for the test and mean nothing.
set -euo pipefail

CHECK="$(cd "$(dirname "$0")" && pwd)/name-check.sh"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
failures=0

expect() { # expect <description> <condition...>
    local what="$1"; shift
    if "$@"; then echo "ok    $what"; else echo "FAIL  $what"; failures=$((failures + 1)); fi
}
contains() { grep -q -- "$1" "$OUT"; }
lacks() { ! grep -q -i -- "$1" "$OUT"; }

# A repository with: a clean file; a file with a word in another letter case
# on line 3; and a word that was committed once and removed since.
REPO="$WORK/repo"
mkdir -p "$REPO/docs" && cd "$REPO"
git init -q . && git config user.name test && git config user.email test@example.invalid
printf 'nothing to see\n' > clean.txt
printf 'one\ntwo\nmade by ZORBLAX labs\nfour\n' > docs/page.md
printf 'first line\nwritten for quuxicorp\n' > old.txt
git add . && git commit -q -m "first"
printf 'first line\nwritten for nobody\n' > old.txt
git add . && git commit -q -m "remove a name"
OLD="$(git rev-parse --short HEAD~1)"

WORDS="$WORK/words"
OUT="$WORK/out"
run() { # run <words...>: writes the list, runs the check, keeps output and status
    printf '%s\n' "$@" > "$WORDS"
    STATUS=0
    NAME_CHECK_WORDS="$WORDS" NAME_CHECK_IMAGES=none "$CHECK" > "$OUT" 2>&1 || STATUS=$?
}

run "zorblax"
expect "a word in a tracked file fails the check" [ "$STATUS" = 1 ]
expect "the hit is reported as file:line" contains "docs/page.md:3"
expect "the case of the letters does not matter" contains "docs/page.md:3"
expect "the word itself is not printed" lacks "zorblax"
expect "the hit names the word by its line in the list" contains "word 1"

run "unused-word" "quuxicorp"
expect "a word only in the history fails the check" [ "$STATUS" = 1 ]
expect "the hit names the commit and the file" contains "history: commit $OLD old.txt:2"
expect "no hit is reported for the current files" lacks "^file: "
expect "the history word is not printed either" lacks "quuxicorp"
expect "it is word 2 of the list" contains "word 2"

run "word-that-is-nowhere" "" "   "
expect "a clean repository passes, blank lines ignored" [ "$STATUS" = 0 ]

git commit -q --allow-empty -m "thanks to Zorblax for the idea"
run "zorblax"
expect "a word in a commit message is found" contains "history: commit $(git rev-parse --short HEAD) message"

STATUS=0
NAME_CHECK_WORDS="$WORK/missing" NAME_CHECK_IMAGES=none "$CHECK" > "$OUT" 2>&1 || STATUS=$?
expect "without a word list the check does nothing and passes" [ "$STATUS" = 0 ]

# The filesystem scan, on a tar archive (what `docker export` produces).
mkdir -p "$WORK/fs/app" && printf 'a\nb\nhello Zorblax\n' > "$WORK/fs/app/notes.txt" && printf 'fine\n' > "$WORK/fs/app/ok.txt"
tar -cf "$WORK/image.tar" -C "$WORK/fs" .
printf 'zorblax\n' > "$WORDS"
git reset -q --hard HEAD~1
STATUS=0
NAME_CHECK_WORDS="$WORDS" NAME_CHECK_IMAGES=none NAME_CHECK_TAR="$WORK/image.tar" "$CHECK" > "$OUT" 2>&1 || STATUS=$?
expect "a word in an image's filesystem is reported as file:line" contains "image test-archive: app/notes.txt:3"

[ "$failures" = 0 ] || { echo "name-check-test: $failures failed"; exit 1; }
echo "name-check-test: all passed"
