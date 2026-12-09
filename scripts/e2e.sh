#!/usr/bin/env bash
# End-to-end check of the platform, with no browser involved.
#
# It starts the whole stack in Docker, plays the part of the browser with
# openssl and curl, and checks what the platform did. Today it covers the
# upload and the encoding (block D2). Later blocks add vaulting, recovery at
# 1% errors and the clean failure at 4%.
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

step "Start the stack (postgres, objectstore, api, worker)"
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
# The answer to the upload is the one moment the status is certain to be
# "uploaded": a second later the worker may already have encoded the file.
grep -q '"status":"uploaded"' "$WORK/created.json" || fail "created with another status: $(cat "$WORK/created.json")"
echo "package $ID, created as uploaded"

step "It is listed, with its size and checksum"
curl -sS -H "$AUTH" "$API/packages" > "$WORK/list.json"
grep -q "\"id\":\"$ID\"" "$WORK/list.json" || fail "package $ID is not in the list"
curl -sS -H "$AUTH" "$API/packages/$ID" > "$WORK/one.json"
grep -q "\"sha256\":\"$SHA\"" "$WORK/one.json" || fail "the recorded sha256 differs"
grep -q "\"size_bytes\":$SIZE" "$WORK/one.json" || fail "the recorded size differs"
echo "listed, size and checksum recorded"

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
# The worker may already have taken the job, so its status is not checked here.
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'encode'")" = 1 ] \
    || fail "no encode job for the package"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action = 'package.uploaded'")" = 1 ] \
    || fail "no audit event for the upload"
echo "1 encode job, 1 audit event"

step "The worker encodes it: the package reaches awaiting_write"
STATUS_NOW=""
for _ in $(seq 1 60); do
    STATUS_NOW="$(curl -sS -H "$AUTH" "$API/packages/$ID" | sed -n 's/.*"status":"\([a-z_]*\)".*/\1/p')"
    [ "$STATUS_NOW" = awaiting_write ] && break
    [ "$STATUS_NOW" = failed ] && fail "the package failed: $(curl -sS -H "$AUTH" "$API/packages/$ID")"
    sleep 1
done
[ "$STATUS_NOW" = awaiting_write ] || fail "still $STATUS_NOW after 60 seconds"
curl -sS -H "$AUTH" "$API/packages/$ID" > "$WORK/encoded.json"
STRANDS="$(sed -n 's/.*"strand_count":\([0-9]*\).*/\1/p' "$WORK/encoded.json")"
[ -n "$STRANDS" ] && [ "$STRANDS" -gt 0 ] || fail "no strand count: $(cat "$WORK/encoded.json")"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'encode' AND status = 'done'")" = 1 ] \
    || fail "the encode job is not done"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'write' AND status = 'queued'")" = 1 ] \
    || fail "no write job is queued for the lab"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action IN ('package.encoded', 'package.awaiting_write')")" = 2 ] \
    || fail "the two status moves are not in the audit trail"
echo "awaiting_write, $STRANDS strands, write job queued for the lab"

step "The design preview shows strands of A, C, G, T"
STATUS="$(curl -sS -o "$WORK/preview.txt" -w '%{http_code}' -H "$AUTH" "$API/packages/$ID/design-preview")"
[ "$STATUS" = 200 ] || fail "the preview answered $STATUS: $(cat "$WORK/preview.txt")"
[ "$(grep -c '^>strand_[0-9]\{6\}$' "$WORK/preview.txt")" = 5 ] || fail "the preview does not have 5 strand titles"
[ "$(grep -vc '^>' "$WORK/preview.txt")" = 5 ] || fail "the preview does not have 5 lines of letters"
# Every line that is not a title must be made only of the four letters.
if grep -v '^>' "$WORK/preview.txt" | grep -qv '^[ACGT]\{1,120\}$'; then
    fail "the preview has a line that is not A, C, G, T"
fi
head -2 "$WORK/preview.txt" | cut -c1-60
echo "5 strands, letters only"

step "The stored design decodes back to the encrypted file"
curl -sS --fail --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
    -o "$WORK/design.fasta" "$S3/$S3_BUCKET/designs/$ID.fasta" || fail "the design is not in the object store"
[ "$(grep -c '^>' "$WORK/design.fasta")" = "$STRANDS" ] || fail "the design does not have $STRANDS strands"
# Decode it with the codec inside the worker image and compare checksums.
DECODED_SHA="$(docker compose exec -T worker sh -c \
    'cat > /tmp/d.fasta && codec decode /tmp/d.fasta /tmp/d.bin && sha256sum /tmp/d.bin; rm -f /tmp/d.fasta /tmp/d.bin' \
    < "$WORK/design.fasta" | cut -d' ' -f1)"
[ "$DECODED_SHA" = "$SHA" ] || fail "the design decodes to $DECODED_SHA, want $SHA"
echo "designs/$ID.fasta decodes to the uploaded bytes"

step "A wrong checksum is refused and leaves nothing behind"
WRONG="$(printf 'x' | openssl dgst -sha256 -r | cut -d' ' -f1)"
STATUS="$(curl -sS -o "$WORK/refused.json" -w '%{http_code}' -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $WRONG" \
    --data-binary "@$WORK/encrypted.bin" "$API/packages?file_name=wrong.bin.enc")"
[ "$STATUS" = 422 ] || fail "a wrong checksum answered $STATUS, want 422"
grep -q '"code":"checksum_mismatch"' "$WORK/refused.json" || fail "unexpected error: $(cat "$WORK/refused.json")"
[ "$(psql_count "SELECT count(*) FROM packages")" = 1 ] || fail "the refused upload created a package"
[ "$(psql_count "SELECT count(*) FROM jobs")" = 2 ] || fail "the refused upload created a job"
OBJECTS="$(curl -sS --fail --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
    "$S3/$S3_BUCKET?list-type=2&prefix=uploads/" | grep -o '<Key>' | wc -l | tr -d ' ')"
[ "$OBJECTS" = 1 ] || fail "$OBJECTS objects in the store, want 1"
echo "refused (422), still 1 package and 1 uploaded object"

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
