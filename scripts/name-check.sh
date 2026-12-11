#!/usr/bin/env bash
# Looks for words that must not appear anywhere in this project (rule 6).
#
# The words are in .forbidden-words: one per line, any letter case. That file
# is yours and is ignored by git. This script is the only thing that reads
# it, and it never prints a word: a hit names the word by its line number in
# the list ("word 3"), so this output can be logged or pasted safely.
#
# Three places are searched:
#   1. the tracked files, as they are now;
#   2. the git history of every branch (`git log -p --all`): what was once
#      committed is still in the repository, even if a later commit removed
#      it, and it leaves with every clone;
#   3. the filesystems of the images built from this project: what the
#      build put in them, including the dependencies.
#
# Each hit is printed as file:line. Exit status 1 if there is any hit.
# `make lint` runs this when .forbidden-words exists.
#
# Settings (mostly for the test, scripts/name-check-test.sh):
#   NAME_CHECK_WORDS   the word list (default: .forbidden-words)
#   NAME_CHECK_IMAGES  image names separated by spaces, or "none"
#                      (default: the images Compose builds for this project)
#   NAME_CHECK_TAR     also scan this tar archive of a filesystem
set -euo pipefail

WORDS="${NAME_CHECK_WORDS:-.forbidden-words}"
if [ ! -f "$WORDS" ]; then
    echo "name-check: no $WORDS file, nothing to check"
    exit 0
fi
# An absolute path: the search itself runs from the repository's top folder.
WORDS="$(cd "$(dirname "$WORDS")" && pwd)/$(basename "$WORDS")"
cd "$(git rev-parse --show-toplevel)"

IMAGES="${NAME_CHECK_IMAGES-}"
if [ -z "$IMAGES" ]; then
    # The services that have a `build:` in the Compose file. Compose names
    # their images <project>-<service>.
    IMAGES="$(docker compose config --images 2>/dev/null | grep -v '[/:]' | sort -u | tr '\n' ' ' || true)"
fi
[ "$IMAGES" = none ] && IMAGES=""

NAME_CHECK_WORDS="$WORDS" NAME_CHECK_IMAGES="$IMAGES" exec python3 - <<'PY'
import os, subprocess, sys, tarfile

# The words, as lower-case bytes. Searching bytes works for any file, text
# or not, and never fails on an odd encoding.
words = []
with open(os.environ["NAME_CHECK_WORDS"], "rb") as f:
    for number, line in enumerate(f, start=1):
        word = line.strip().lower()
        if word:
            words.append((number, word))
if not words:
    print("name-check: the word list is empty, nothing to check")
    sys.exit(0)

hits = 0

def report(where, number):
    global hits
    hits += 1
    print(f"{where}  (word {number})")

def search(data, label):
    """Reports every line of `data` that holds a word, as label:line."""
    lowered = data.lower()
    for number, word in words:
        if word not in lowered:
            continue
        lines = set()
        at = lowered.find(word)
        while at != -1:
            lines.add(lowered.count(b"\n", 0, at) + 1)
            at = lowered.find(word, at + 1)
        for line in sorted(lines):
            report(f"{label}:{line}", number)

# 1. Tracked files, as they are in the working tree.
tracked = subprocess.run(["git", "ls-files", "-z"], capture_output=True, check=True).stdout.split(b"\0")
for raw in filter(None, tracked):
    path = raw.decode("utf-8", "surrogateescape")
    for number, word in words:
        if word in raw.lower():
            report(f"file: {path} (in its name)", number)
    if os.path.isfile(path) and not os.path.islink(path):
        with open(path, "rb") as f:
            search(f.read(), f"file: {path}")

# 2. The history of every branch. The patch output is read as a stream:
#    which commit, which file, and for each added or removed line, its
#    number in the new (+) or the old (-) version of the file.
log = subprocess.Popen(
    ["git", "log", "-p", "--all", "--no-color", "--no-ext-diff", "--no-textconv", "--format=commit %h%n%B%x00"],
    stdout=subprocess.PIPE,
)
commit, path, in_message, old_line, new_line = "", "", False, 0, 0
seen = set()

def history(where, text):
    lowered = text.lower()
    for number, word in words:
        if word in lowered and (where, number) not in seen:
            seen.add((where, number))
            report(where, number)

for raw in log.stdout:
    line = raw.rstrip(b"\n")
    if line.startswith(b"commit ") and not in_message and len(line.split()) == 2:
        commit, in_message, path = line.split()[1].decode(), True, ""
    elif in_message:
        if line.startswith(b"\0") or line.endswith(b"\0"):
            in_message = False
        history(f"history: commit {commit} message", line)
    elif line.startswith(b"+++ "):
        if line != b"+++ /dev/null":
            path = line[6:].decode("utf-8", "surrogateescape")
        history(f"history: commit {commit} {path} (in its name)", line[4:])
    elif line.startswith(b"--- "):
        if line != b"--- /dev/null":
            path = line[6:].decode("utf-8", "surrogateescape")
    elif line.startswith(b"@@ "):
        # @@ -old,count +new,count @@
        parts = line.split()
        old_line = abs(int(parts[1].split(b",")[0]))
        new_line = int(parts[2].split(b",")[0])
    elif line.startswith(b"+"):
        history(f"history: commit {commit} {path}:{new_line}", line[1:])
        new_line += 1
    elif line.startswith(b"-"):
        history(f"history: commit {commit} {path}:{old_line} (removed line)", line[1:])
        old_line += 1
    elif line.startswith(b" "):
        old_line += 1
        new_line += 1
log.wait()

# 3. The filesystem of each image. `docker export` writes the files of a
#    container as one tar archive; it is read as it arrives, file by file,
#    without unpacking anything to disk.
def scan_archive(stream, label):
    with tarfile.open(fileobj=stream, mode="r|") as archive:
        for member in archive:
            name = member.name.lstrip("./")
            for number, word in words:
                if word in name.lower().encode():
                    report(f"{label}: {name} (in its name)", number)
            if member.isfile():
                search(archive.extractfile(member).read(), f"{label}: {name}")

extra = os.environ.get("NAME_CHECK_TAR")
if extra:
    with open(extra, "rb") as f:
        scan_archive(f, "image test-archive")

scanned, skipped = [], []
for image in os.environ.get("NAME_CHECK_IMAGES", "").split():
    # A container is created from the image but never started: it only
    # gives `docker export` something to read.
    created = subprocess.run(["docker", "create", image], capture_output=True, text=True)
    if created.returncode != 0:
        skipped.append(image)
        continue
    container = created.stdout.strip()
    try:
        export = subprocess.Popen(["docker", "export", container], stdout=subprocess.PIPE)
        scan_archive(export.stdout, f"image {image}")
        export.wait()
        scanned.append(image)
    finally:
        subprocess.run(["docker", "rm", "-f", container], capture_output=True)

where = f"tracked files, history, {len(scanned)} image(s)"
if skipped:
    # Said out loud: a skipped image is a place that was NOT searched.
    print(f"name-check: NOT searched, because not built here: {' '.join(skipped)} (run `docker compose build`)", file=sys.stderr)
if hits:
    print(f"name-check: {hits} hit(s) for {len(words)} word(s) in {where}", file=sys.stderr)
    sys.exit(1)
print(f"name-check: clean ({len(words)} word(s); {where})")
PY
