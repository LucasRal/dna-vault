#!/usr/bin/env bash
# Gets this machine ready for the demo, from nothing (make demo).
#
#   1. removes this project's containers and volumes, so every demo starts
#      from an empty platform and an empty vault;
#   2. builds the images and starts the stack;
#   3. waits until every service is healthy;
#   4. writes two files to store: /tmp/demo-10k.bin and /tmp/demo-100k.bin;
#   5. prints where to click, and the operator's login.
#
# "This project" is the Compose project of this folder. Other projects'
# containers and volumes on this machine are not touched.
set -euo pipefail
cd "$(dirname "$0")/.."

step() { printf '\n== %s\n' "$1"; }

PROJECT="$(docker compose config --format json | python3 -c 'import json,sys; print(json.load(sys.stdin)["name"])')"

step "Remove the containers and volumes of the project \"$PROJECT\" (and of no other)"
# --volumes: the database, the object store and the vault are emptied.
docker compose down --volumes --remove-orphans

step "Check that the ports are free"
# The published ports, read from the Compose file as Compose resolves it
# (so .env and the environment are taken into account).
BUSY=0
while read -r service port variable; do
    if nc -z 127.0.0.1 "$port" >/dev/null 2>&1; then
        echo "Port $port ($service) is used by another program. Choose another one: $variable=<port> make demo"
        BUSY=1
    fi
done < <(docker compose config --format json | python3 -c '
import json, sys
names = {"postgres": "POSTGRES_PORT", "objectstore": "S3_PORT", "api": "API_PORT", "lab": "LAB_PORT", "portal": "PORTAL_PORT"}
for name, service in json.load(sys.stdin)["services"].items():
    for port in service.get("ports", []):
        print(name, port["published"], names.get(name, "the port"))
')
[ "$BUSY" = 0 ] || { echo "Nothing was started."; exit 1; }
echo "all free"

step "Build and start, and wait until every service is healthy"
docker compose up --detach --build --wait

step "Write the two demo files"
# Random bytes: they stand for any file. 100 kB is the one for the recovery
# part of the demo: it makes 524 blocks, enough for a 4% read to fail for
# certain (docs/specs/codec-threshold.md).
head -c 10000 /dev/urandom > /tmp/demo-10k.bin
head -c 100000 /dev/urandom > /tmp/demo-100k.bin
ls -l /tmp/demo-10k.bin /tmp/demo-100k.bin | awk '{print $NF ": " $5 " bytes"}'

# Where each service really listens, asked from Docker, not guessed.
address() { docker compose port "$1" "$2" | sed 's/^0\.0\.0\.0/127.0.0.1/'; }
value() { docker compose exec -T "$1" printenv "$2"; }
S3="http://$(address objectstore 8333)"

cat <<READY

The demo is ready.

  Portal (the customer)        http://$(address portal 3000)
  Operator page (the lab)      http://$(address lab 8090)
      user: operator   password: $(value lab OPERATOR_PASSWORD)
  Object store (the platform)  $S3

  Files to store               /tmp/demo-10k.bin   /tmp/demo-100k.bin

To show what the platform holds (nothing, once a package is vaulted):
  curl -s --aws-sigv4 "aws:amz:us-east-1:s3" --user "$(value api S3_ACCESS_KEY):$(value api S3_SECRET_KEY)" \\
    "$S3/$(value api S3_BUCKET)?list-type=2" | grep -o '<Key>[^<]*</Key>' || echo "(the bucket is empty)"

The steps of the demo are in README.md. Stop with: docker compose down
READY
