#!/usr/bin/env bash
# End-to-end check of the platform, with no browser involved.
#
# It starts the whole stack in Docker, plays the part of the browser with
# openssl and curl, and checks what the platform did. Today it covers the
# upload (block D2). Later blocks add vaulting, recovery at 1% errors and the
# clean failure at 4%.
#
# It runs as its own Compose project on its own ports, so it never touches
# the data of your development stack and can run next to it.
set -euo pipefail

cd "$(dirname "$0")/.."

export COMPOSE_PROJECT_NAME=dna-vault-e2e
export POSTGRES_USER=dnavault POSTGRES_PASSWORD=e2e-password POSTGRES_DB=dnavault
export POSTGRES_PORT=25432 S3_PORT=28333 API_PORT=28080
export S3_BUCKET=packages S3_ACCESS_KEY=e2e-key S3_SECRET_KEY=e2e-secret
export CUSTOMER_TOKEN=e2e-customer-token MAX_UPLOAD_MB=1

API="http://127.0.0.1:${API_PORT}"
S3="http://127.0.0.1:${S3_PORT}"
AUTH="Authorization: Bearer ${CUSTOMER_TOKEN}"
WORK="$(mktemp -d)"

step() { printf '\n== %s\n' "$1"; }
fail() { printf 'FAILED: %s\n' "$1" >&2; exit 1; }

cleanup() {
    status=$?
    if [ "$status" -ne 0 ]; then
        printf '\n-- api logs --\n' >&2
        docker compose logs --tail 40 api >&2 || true
    fi
    # Remove the containers AND the volumes of this e2e project.
    docker compose down --volumes --remove-orphans >/dev/null 2>&1 || true
    rm -rf "$WORK"
    exit "$status"
}
trap cleanup EXIT

# SHA-256 of a file as 64 hex characters, the same on macOS and Linux.
sha256_of() { openssl dgst -sha256 -r "$1" | cut -d' ' -f1; }

step "Start the stack (postgres, objectstore, api)"
docker compose down --volumes --remove-orphans >/dev/null 2>&1 || true
docker compose up --build --detach --wait

step "Encrypt a test file (openssl stands in for the browser)"
head -c 100000 /dev/urandom > "$WORK/plain.bin"
head -c 32 /dev/urandom > "$WORK/key.bin"   # the key never leaves this folder
openssl enc -aes-256-ctr -pbkdf2 -pass "file:$WORK/key.bin" \
    -in "$WORK/plain.bin" -out "$WORK/encrypted.bin"
SHA="$(sha256_of "$WORK/encrypted.bin")"
SIZE="$(wc -c < "$WORK/encrypted.bin" | tr -d ' ')"
echo "encrypted file: $SIZE bytes, sha256 $SHA"

step "Upload it"
STATUS="$(curl -sS -o "$WORK/created.json" -w '%{http_code}' -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $SHA" \
    --data-binary "@$WORK/encrypted.bin" "$API/packages?file_name=e2e-test.bin.enc")"
[ "$STATUS" = 201 ] || fail "upload answered $STATUS: $(cat "$WORK/created.json")"
ID="$(sed -n 's/.*"id":"\([0-9a-f-]*\)".*/\1/p' "$WORK/created.json")"
[ -n "$ID" ] || fail "no package id in: $(cat "$WORK/created.json")"
echo "package $ID"

step "It is listed as uploaded"
curl -sS -H "$AUTH" "$API/packages" > "$WORK/list.json"
grep -q "\"id\":\"$ID\"" "$WORK/list.json" || fail "package $ID is not in the list"
curl -sS -H "$AUTH" "$API/packages/$ID" > "$WORK/one.json"
grep -q '"status":"uploaded"' "$WORK/one.json" || fail "status is not uploaded: $(cat "$WORK/one.json")"
grep -q "\"sha256\":\"$SHA\"" "$WORK/one.json" || fail "the recorded sha256 differs"
grep -q "\"size_bytes\":$SIZE" "$WORK/one.json" || fail "the recorded size differs"
echo "status uploaded, size and checksum recorded"

step "The object exists in the object store, byte for byte"
# curl signs the request the way an S3 client does.
curl -sS --fail --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
    -o "$WORK/stored.bin" "$S3/$S3_BUCKET/uploads/$ID" || fail "the object uploads/$ID is not in the store"
[ "$(sha256_of "$WORK/stored.bin")" = "$SHA" ] || fail "the stored object differs from the upload"
echo "uploads/$ID matches"

step "The object store refuses unsigned requests"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$S3/$S3_BUCKET/uploads/$ID")"
[ "$STATUS" = 403 ] || fail "an unsigned read answered $STATUS, want 403"
echo "unsigned read refused (403)"

step "An encode job and an audit event were recorded"
psql_count() {
    docker compose exec -T postgres psql -U dnavault -d dnavault -tAc "$1" | tr -d '[:space:]'
}
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'encode' AND status = 'queued'")" = 1 ] \
    || fail "no queued encode job for the package"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action = 'package.uploaded'")" = 1 ] \
    || fail "no audit event for the upload"
echo "1 queued encode job, 1 audit event"

step "A wrong checksum is refused and leaves nothing behind"
WRONG="$(printf 'x' | openssl dgst -sha256 -r | cut -d' ' -f1)"
STATUS="$(curl -sS -o "$WORK/refused.json" -w '%{http_code}' -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $WRONG" \
    --data-binary "@$WORK/encrypted.bin" "$API/packages?file_name=wrong.bin.enc")"
[ "$STATUS" = 422 ] || fail "a wrong checksum answered $STATUS, want 422"
grep -q '"code":"checksum_mismatch"' "$WORK/refused.json" || fail "unexpected error: $(cat "$WORK/refused.json")"
[ "$(psql_count "SELECT count(*) FROM packages")" = 1 ] || fail "the refused upload created a package"
OBJECTS="$(curl -sS --fail --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
    "$S3/$S3_BUCKET?list-type=2&prefix=uploads/" | grep -o '<Key>' | wc -l | tr -d ' ')"
[ "$OBJECTS" = 1 ] || fail "$OBJECTS objects in the store, want 1"
echo "refused (422), still 1 package and 1 object"

step "A file over the limit is refused"
head -c 1100000 /dev/urandom > "$WORK/big.bin"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $(sha256_of "$WORK/big.bin")" \
    --data-binary "@$WORK/big.bin" "$API/packages?file_name=big.bin.enc")"
[ "$STATUS" = 413 ] || fail "an oversize upload answered $STATUS, want 413"
echo "refused (413)"

step "A request without a token is refused"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$API/packages")"
[ "$STATUS" = 401 ] || fail "no token answered $STATUS, want 401"
echo "refused (401)"

printf '\ne2e passed\n'
