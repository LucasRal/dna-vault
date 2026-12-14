#!/usr/bin/env bash
# End-to-end check of the platform, with no browser involved.
#
# It starts the whole stack in Docker, plays the part of the browser with
# openssl and curl, and checks what the platform did. Today it covers the
# upload, the encoding (block D2), the approved write to the lab's vault, the
# read-back check and the purge (block D3), and the recovery (block D4): the
# request, the lab's approved noisy read, the decode and the download at 1%
# errors, the clean failure at 4%, and a second successful recovery. The last
# steps check the portal's server side (block D5): its page and its upload
# routes. What happens in a browser (encryption, decryption, the two pages)
# is covered by the portal's unit tests and by `make e2e-ui`. The very last step waits for the failed packages'
# retention (2 minutes here) and checks that their files are then deleted.
#
# It runs as its own Compose project on its own ports, so it never touches
# the data of your development stack and can run next to it.
set -euo pipefail

cd "$(dirname "$0")/.."

export COMPOSE_PROJECT_NAME=dna-vault-e2e
export POSTGRES_USER=dnavault POSTGRES_PASSWORD=e2e-password POSTGRES_DB=dnavault
export POSTGRES_PORT=25432 S3_PORT=28333 API_PORT=28080 LAB_PORT=28090 PORTAL_PORT=23000
export S3_BUCKET=packages S3_ACCESS_KEY=e2e-key S3_SECRET_KEY=e2e-secret
export CUSTOMER_TOKEN=e2e-customer-token MAX_UPLOAD_MB=1
export LAB_TOKEN=e2e-lab-token OPERATOR_PASSWORD=e2e-operator-password LAB_POLL_INTERVAL=1s
# A write is made to last 2 seconds (the print simulation), enough to check
# that it is on without slowing the run down much.
export LAB_PRINT_DURATION=2s
# A failed package keeps its files for 24 hours by default. Two minutes here,
# so that the last step can watch them go.
export FAILED_RETENTION=2m
# Nobody signs in during this run, whatever the local .env says: Compose
# reads .env for every setting that is not exported here.
export AUTH_MODE=token

API="http://127.0.0.1:${API_PORT}"
S3="http://127.0.0.1:${S3_PORT}"
LAB="http://127.0.0.1:${LAB_PORT}"
PORTAL="http://127.0.0.1:${PORTAL_PORT}"
OPERATOR="operator:${OPERATOR_PASSWORD}"
AUTH="Authorization: Bearer ${CUSTOMER_TOKEN}"
WORK="$(mktemp -d)"

step() { printf '\n== %s\n' "$1"; }
fail() { printf 'FAILED: %s\n' "$1" >&2; exit 1; }

cleanup() {
    status=$?
    if [ "$status" -ne 0 ]; then
        printf '\n-- api logs --\n' >&2
        docker compose logs --tail 40 api >&2 || true
        printf '\n-- worker logs --\n' >&2
        docker compose logs --tail 40 worker >&2 || true
        printf '\n-- lab logs --\n' >&2
        docker compose logs --tail 40 lab >&2 || true
        printf '\n-- portal logs --\n' >&2
        docker compose logs --tail 40 portal >&2 || true
    fi
    # Remove the containers AND the volumes of this e2e project.
    docker compose down --volumes --remove-orphans >/dev/null 2>&1 || true
    rm -rf "$WORK"
    exit "$status"
}
trap cleanup EXIT

# SHA-256 of a file as 64 hex characters, the same on macOS and Linux.
sha256_of() { openssl dgst -sha256 -r "$1" | cut -d' ' -f1; }

step "Start the stack (postgres, objectstore, api, worker, lab, portal)"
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
# The lab may already have claimed it, so both statuses are fine here.
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'write' AND status IN ('queued', 'claimed')")" = 1 ] \
    || fail "no write job is waiting for the lab"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action IN ('package.encoded', 'package.awaiting_write')")" = 2 ] \
    || fail "the two status moves are not in the audit trail"
echo "awaiting_write, $STRANDS strands, a write job for the lab"

step "Recovery is refused while the package is not in the vault"
STATUS="$(curl -sS -o "$WORK/early.json" -w '%{http_code}' -X POST -H "$AUTH" "$API/packages/$ID/recovery")"
[ "$STATUS" = 409 ] || fail "recovery of an awaiting_write package answered $STATUS, want 409: $(cat "$WORK/early.json")"
grep -q '"code":"invalid_status"' "$WORK/early.json" || fail "unexpected error: $(cat "$WORK/early.json")"
[ "$(psql_count "SELECT count(*) FROM recovery_requests")" = 0 ] || fail "a refused recovery left a request row"
echo "refused (409 invalid_status)"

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

step "Rule 2: the platform has no address for the lab"
# The only thing the api and the worker are told about the lab is the token
# the api checks. Any other setting naming the lab fails the run.
for service in api worker; do
    LEAK="$(docker compose exec -T "$service" env | grep -i 'lab' | grep -v '^LAB_TOKEN=' || true)"
    [ -z "$LEAK" ] || fail "the $service container has a setting about the lab: $LEAK"
done
docker compose exec -T worker env | grep -q '^LAB_TOKEN=' && fail "the worker was given the lab token"
echo "api: LAB_TOKEN only; worker: nothing"

step "The lab took the job, and nothing is written without approval"
# job_of prints the id of the waiting job for a package, read from the
# operator page: the form's action is /jobs/<job id>/approve.
job_of() {
    # Join the page into one line, keep what follows the package id, and take
    # the first approve form after it.
    curl -sS --user "$OPERATOR" "$LAB/" | tr -d '\n' \
        | grep -o "data-package=\"$1\".*" | grep -o '/jobs/[0-9a-f-]*/approve' | head -1 | cut -d/ -f3
}
wait_for_job() {
    local job=""
    for _ in $(seq 1 30); do
        job="$(job_of "$1")"
        [ -n "$job" ] && break
        sleep 1
    done
    echo "$job"
}
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$LAB/")"
[ "$STATUS" = 401 ] || fail "the operator page answered $STATUS without a password, want 401"
JOB="$(wait_for_job "$ID")"
[ -n "$JOB" ] || fail "the write job never appeared on the operator page"
sleep 3   # several polls go by, and nobody approves
docker compose exec -T lab test ! -e "/vault/$ID.fasta" || fail "the vault holds the sequence before any approval"
grep -q '"status":"awaiting_write"' <(curl -sS -H "$AUTH" "$API/packages/$ID") || fail "the package moved without approval"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND actor = 'lab' AND action = 'write.claimed'")" = 1 ] \
    || fail "the claim is not in the audit trail"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action = 'design.fetched'")" = 0 ] \
    || fail "the lab fetched the design before any approval"
echo "job $JOB waits on the operator page; vault empty, package still awaiting_write"

step "The operator previews the design: its first strands are shown, and nothing is written"
# The preview of a write job asks the platform for the design, on the
# operator's click. It is a look, not a decision.
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" "$LAB/jobs/$JOB/preview")"
[ "$STATUS" = 405 ] || fail "a GET of the job preview answered $STATUS, want 405"
STATUS="$(curl -sS -o "$WORK/preview.html" -w '%{http_code}' --user "$OPERATOR" -X POST "$LAB/jobs/$JOB/preview")"
[ "$STATUS" = 200 ] || fail "the preview answered $STATUS, want 200: $(cat "$WORK/preview.html")"
grep -q 'not written yet' "$WORK/preview.html" || fail "the preview does not say the design is not written yet"
grep -q "<code>$(sed -n 2p "$WORK/design.fasta")</code>" "$WORK/preview.html" || fail "the preview does not show the first strand of the design"
docker compose exec -T lab test ! -e "/vault/$ID.fasta" || fail "a preview wrote to the vault"
grep -q '"status":"awaiting_write"' <(curl -sS -H "$AUTH" "$API/packages/$ID") || fail "a preview moved the package"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action = 'design.fetched'")" = 1 ] \
    || fail "the preview's fetch is not in the audit trail"
echo "previewed: the first strand matches the design; vault empty, package still awaiting_write"

step "The operator prints: the sequence lands in the vault"
PRINT_STARTED="$(date +%s)"
STATUS="$(curl -sS -o "$WORK/approve.html" -w '%{http_code}' --user "$OPERATOR" -X POST "$LAB/jobs/$JOB/approve")"
[ "$STATUS" = 303 ] || fail "approving answered $STATUS, want 303: $(cat "$WORK/approve.html")"
[ $(( $(date +%s) - PRINT_STARTED )) -ge 1 ] || fail "the print took no time: the simulation is off"
# The worker may verify within a second, so the package is written or, already,
# vaulted. What the audit trail must show either way is that it was written.
grep -Eq '"status":"(written|vaulted)"' <(curl -sS -H "$AUTH" "$API/packages/$ID") \
    || fail "the package is not written: $(curl -sS -H "$AUTH" "$API/packages/$ID")"
docker compose exec -T lab test -f "/vault/$ID.fasta" || fail "no file /vault/$ID.fasta in the lab container"
VAULT_SHA="$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)"
[ "$VAULT_SHA" = "$(sha256_of "$WORK/design.fasta")" ] || fail "the vault file differs from the design"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'write' AND status = 'done'")" = 1 ] \
    || fail "the write job is not done"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND actor = 'lab' AND action IN ('design.fetched', 'reads.received', 'package.written')")" = 4 ] \
    || fail "the two fetches (preview, print), the read-back and the write are not in the audit trail"
# The stored sequence can be looked at too, straight from the vault.
curl -sS --user "$OPERATOR" "$LAB/vault/$ID" > "$WORK/stored.html"
grep -q 'This DNA is stored in the vault' "$WORK/stored.html" && grep -q "<code>$(sed -n 2p "$WORK/design.fasta")</code>" "$WORK/stored.html" \
    || fail "the preview of the stored sequence does not show its first strand"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID' AND action = 'design.fetched'")" = 2 ] \
    || fail "the preview of a stored sequence asked the platform for the design"
# The vault is the lab's alone: no other container has it.
for service in api worker; do
    docker compose exec -T "$service" test ! -e /vault || fail "the $service container can see /vault"
done
echo "written; /vault/$ID.fasta equals the design; only the lab mounts the vault"

step "The read-back is verified: the package is vaulted and the platform is purged"
STATUS_NOW=""
for _ in $(seq 1 60); do
    STATUS_NOW="$(curl -sS -H "$AUTH" "$API/packages/$ID" | sed -n 's/.*"status":"\([a-z_]*\)".*/\1/p')"
    [ "$STATUS_NOW" = vaulted ] && break
    [ "$STATUS_NOW" = failed ] && fail "the package failed: $(curl -sS -H "$AUTH" "$API/packages/$ID")"
    sleep 1
done
[ "$STATUS_NOW" = vaulted ] || fail "still $STATUS_NOW after 60 seconds"
# Rule 3: nothing of the package is left on the platform. The whole bucket is
# listed, not one prefix: the upload, the design and the read are all gone.
bucket_objects() {
    local listing
    # A listing that fails must fail the run, not look like an empty bucket.
    listing="$(curl -sS --fail --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
        "$S3/$S3_BUCKET?list-type=2")" || fail "could not list the bucket"
    grep -q '<ListBucketResult' <<<"$listing" || fail "unexpected bucket listing: $listing"
    grep -o '<Key>[^<]*</Key>' <<<"$listing" || true
}
LEFT="$(bucket_objects)"
[ -z "$LEFT" ] || fail "the bucket is not empty after the purge: $LEFT"
[ "$(psql_count "SELECT count(*) FROM packages WHERE id = '$ID' AND upload_key IS NULL AND design_key IS NULL AND purged_at IS NOT NULL AND verified_at IS NOT NULL")" = 1 ] \
    || fail "the package row still points at a file, or has no purge date"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND reads_key IS NOT NULL")" = 0 ] \
    || fail "a job still points at the deleted read"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'verify' AND status = 'done'")" = 1 ] \
    || fail "the verify job is not done"
# In the audit trail, the check comes before the purge, and the purge before vaulted.
ORDER="$(docker compose exec -T postgres psql -U dnavault -d dnavault -tAc \
    "SELECT string_agg(action, ' ' ORDER BY id) FROM audit_events WHERE package_id = '$ID' AND action IN ('package.verified', 'package.purged', 'package.vaulted')" | tr -d '\r\n')"
[ "$ORDER" = "package.verified package.purged package.vaulted" ] || fail "audit order is: $ORDER"
# The purge relies on "delete" meaning "make sure it is gone": check how this
# object store answers for an object that never existed.
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X DELETE --aws-sigv4 "aws:amz:us-east-1:s3" \
    --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" "$S3/$S3_BUCKET/uploads/never-existed")"
[ "$STATUS" = 204 ] || [ "$STATUS" = 404 ] || fail "deleting a missing object answered $STATUS, want 204 or 404"
echo "vaulted; bucket empty; no row points at a file; audit: verified, purged, vaulted"
echo "(the object store answers $STATUS when deleting a missing object)"

step "The vault still holds the sequence, and it is the only copy"
[ "$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)" = "$(sha256_of "$WORK/design.fasta")" ] \
    || fail "the vault file is missing or changed after the purge"
echo "/vault/$ID.fasta is intact"

step "The design preview now answers 410"
STATUS="$(curl -sS -o "$WORK/gone.json" -w '%{http_code}' -H "$AUTH" "$API/packages/$ID/design-preview")"
[ "$STATUS" = 410 ] || fail "the preview answered $STATUS after vaulting, want 410: $(cat "$WORK/gone.json")"
grep -q '"code":"design_purged"' "$WORK/gone.json" || fail "unexpected error: $(cat "$WORK/gone.json")"
echo "gone (410 design_purged)"

step "A wrong checksum is refused and leaves nothing behind"
WRONG="$(printf 'x' | openssl dgst -sha256 -r | cut -d' ' -f1)"
STATUS="$(curl -sS -o "$WORK/refused.json" -w '%{http_code}' -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $WRONG" \
    --data-binary "@$WORK/encrypted.bin" "$API/packages?file_name=wrong.bin.enc")"
[ "$STATUS" = 422 ] || fail "a wrong checksum answered $STATUS, want 422"
grep -q '"code":"checksum_mismatch"' "$WORK/refused.json" || fail "unexpected error: $(cat "$WORK/refused.json")"
[ "$(psql_count "SELECT count(*) FROM packages")" = 1 ] || fail "the refused upload created a package"
[ "$(psql_count "SELECT count(*) FROM jobs")" = 3 ] || fail "the refused upload created a job"
LEFT="$(bucket_objects)"
[ -z "$LEFT" ] || fail "the refused upload left an object behind: $LEFT"
echo "refused (422), still 1 package and an empty bucket"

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

step "The customer token cannot claim lab jobs, nor the lab token list packages"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" "$API/lab/jobs/claim")"
[ "$STATUS" = 401 ] || fail "the customer token on /lab/jobs/claim answered $STATUS, want 401"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $LAB_TOKEN" "$API/packages")"
[ "$STATUS" = 401 ] || fail "the lab token on /packages answered $STATUS, want 401"
echo "both refused (401)"

step "The customer asks for the file back: recorded, and nothing is read"
STATUS="$(curl -sS -o "$WORK/recovery.json" -w '%{http_code}' -X POST -H "$AUTH" "$API/packages/$ID/recovery")"
[ "$STATUS" = 202 ] || fail "the recovery request answered $STATUS, want 202: $(cat "$WORK/recovery.json")"
grep -q '"status":"requested"' "$WORK/recovery.json" || fail "unexpected body: $(cat "$WORK/recovery.json")"
grep -q '"status":"recovery_requested"' <(curl -sS -H "$AUTH" "$API/packages/$ID") || fail "the package is not recovery_requested"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" "$API/packages/$ID/recovery")"
[ "$STATUS" = 409 ] || fail "a second request while one is open answered $STATUS, want 409"
READ_JOB="$(wait_for_job "$ID")"
[ -n "$READ_JOB" ] || fail "the read job never appeared on the operator page"
curl -sS --user "$OPERATOR" "$LAB/" | grep -q 'name="error_rate"' || fail "the operator page shows no error-rate field for the read job"
sleep 3   # several polls go by, and nobody approves
LEFT="$(bucket_objects)"
[ -z "$LEFT" ] || fail "something reached the platform before the operator approved: $LEFT"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'decode'")" = 0 ] \
    || fail "a decode job exists before any read"
VAULT_BEFORE="$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)"
echo "202; a second request is refused (409); read job $READ_JOB waits; nothing read"

step "The operator approves the read at 1%: a noisy read reaches the platform"
# The worker is paused for a moment, so that the read can be looked at before
# it is decoded and deleted.
docker compose stop worker >/dev/null 2>&1
STATUS="$(curl -sS -o "$WORK/approve-read.html" -w '%{http_code}' --user "$OPERATOR" -X POST \
    --data-urlencode 'error_rate=1' --data-urlencode 'seed=42' "$LAB/jobs/$READ_JOB/approve")"
[ "$STATUS" = 303 ] || fail "approving the read answered $STATUS, want 303: $(cat "$WORK/approve-read.html")"
LEFT="$(bucket_objects)"
[ "$LEFT" = "<Key>reads/$READ_JOB.fasta</Key>" ] || fail "the bucket should hold exactly the read, it holds: $LEFT"
curl -sS --fail --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
    -o "$WORK/read.fasta" "$S3/$S3_BUCKET/reads/$READ_JOB.fasta" || fail "could not download the read"
# Same shape as the sequence, titles untouched, and about 1% of the letters wrong.
[ "$(wc -c < "$WORK/read.fasta" | tr -d ' ')" = "$(wc -c < "$WORK/design.fasta" | tr -d ' ')" ] || fail "the read and the sequence differ in size"
cmp -s <(grep '^>' "$WORK/read.fasta") <(grep '^>' "$WORK/design.fasta") || fail "strand titles were damaged"
LETTERS="$(grep -v '^>' "$WORK/design.fasta" | tr -d '\n' | wc -c | tr -d ' ')"
# cmp -l prints one line per differing byte. It exits 1 when the files differ,
# which is what we expect here, so that exit code is not a failure.
WRONG="$({ cmp -l "$WORK/design.fasta" "$WORK/read.fasta" || true; } | wc -l | tr -d ' ')"
awk -v w="$WRONG" -v l="$LETTERS" 'BEGIN { s = w / l; exit !(s > 0.005 && s < 0.015) }' \
    || fail "$WRONG of $LETTERS letters differ: not about 1%"
echo "reads/$READ_JOB.fasta stored: $WRONG of $LETTERS letters differ"

step "The vault file is untouched, and the read can be reproduced from its seed"
[ "$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)" = "$VAULT_BEFORE" ] \
    || fail "the vault file changed during the read"
[ "$(docker compose exec -T lab stat -c '%a' "/vault/$ID.fasta" | tr -d '[:space:]')" = 400 ] || fail "the vault file is not read-only"
AGAIN="$(docker compose exec -T lab sh -c \
    "codec corrupt /vault/$ID.fasta /tmp/again.fasta --rate 0.01 --seed 42 && sha256sum /tmp/again.fasta; rm -f /tmp/again.fasta" | cut -d' ' -f1)"
[ "$AGAIN" = "$(sha256_of "$WORK/read.fasta")" ] || fail "the same rate and seed did not give the same read"
echo "vault file unchanged and read-only; rate 0.01 with seed 42 gives the same read again"

step "The request carries the rate and seed, and a decode job is queued"
curl -sS -H "$AUTH" "$API/packages/$ID" > "$WORK/reading.json"
grep -q '"status":"recovery_requested"' "$WORK/reading.json" || fail "the package left recovery_requested: $(cat "$WORK/reading.json")"
grep -q '"error_rate":0.01' "$WORK/reading.json" || fail "the request does not show the error rate: $(cat "$WORK/reading.json")"
grep -q '"read_seed":42' "$WORK/reading.json" || fail "the request does not show the seed: $(cat "$WORK/reading.json")"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'read' AND status = 'done'")" = 1 ] \
    || fail "the read job is not done"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID' AND kind = 'decode' AND status = 'queued' AND reads_key = 'reads/$READ_JOB.fasta'")" = 1 ] \
    || fail "no decode job is queued for the read"
ORDER="$(docker compose exec -T postgres psql -U dnavault -d dnavault -tAc \
    "SELECT string_agg(action, ' ' ORDER BY id) FROM audit_events WHERE package_id = '$ID' AND action IN ('recovery.requested', 'read.claimed', 'reads.received', 'recovery.read') AND id > (SELECT max(id) FROM audit_events WHERE action = 'package.vaulted')" | tr -d '\r\n')"
[ "$ORDER" = "recovery.requested read.claimed reads.received recovery.read" ] || fail "audit order is: $ORDER"
echo "error_rate 0.01, seed 42; decode job queued; audit: requested, claimed, received, read"

# The id, status, failure reason and report of the package's newest request.
recovery_field() {
    docker compose exec -T postgres psql -U dnavault -d dnavault -tAc \
        "SELECT $1 FROM recovery_requests WHERE package_id = '$ID' ORDER BY created_at DESC LIMIT 1" | tr -d '\r\n'
}
# wait_for_recovery waits until the newest request is over, and prints how.
wait_for_recovery() {
    local state=""
    for _ in $(seq 1 60); do
        state="$(recovery_field status)"
        [ "$state" != requested ] && break
        sleep 1
    done
    echo "$state"
}
package_status() {
    curl -sS -H "$AUTH" "$API/packages/$ID" | sed -n 's/.*"status":"\([a-z_]*\)","failure_reason.*/\1/p'
}
# download fetches the restored file into $1 and its headers into $2, and
# prints the HTTP status.
download() {
    curl -sS -o "$1" -D "$2" -w '%{http_code}' -H "$AUTH" "$API/packages/$ID/download"
}

step "The worker decodes the read: the package is restored"
docker compose start worker >/dev/null 2>&1
[ "$(wait_for_recovery)" = restored ] || fail "the recovery at 1% ended as: $(recovery_field status) $(recovery_field failure_reason)"
[ "$(package_status)" = restored ] || fail "the package is $(package_status), want restored"
RECOVERY="$(recovery_field id)"
REPORT="$(recovery_field report)"
[ "$(recovery_field "report->>'failed_blocks'")" = 0 ] || fail "the report shows failed blocks: $REPORT"
[ "$(recovery_field "report->>'corrected_bytes'")" -gt 1000 ] || fail "the report shows too few corrections for a 1% read: $REPORT"
grep -q '"corrected_bytes":' <(curl -sS -H "$AUTH" "$API/packages/$ID") || fail "the API does not show the report"
# The read is deleted; the only object is the restored file.
LEFT="$(bucket_objects)"
[ "$LEFT" = "<Key>restored/$RECOVERY.bin</Key>" ] || fail "the bucket should hold exactly the restored file, it holds: $LEFT"
echo "restored; report $REPORT; the read is deleted"

step "The download gives back the exact bytes, then the platform holds nothing"
STATUS="$(download "$WORK/restored.bin" "$WORK/restored.headers")"
[ "$STATUS" = 200 ] || fail "the download answered $STATUS: $(cat "$WORK/restored.bin")"
cmp -s "$WORK/restored.bin" "$WORK/encrypted.bin" || fail "the downloaded bytes differ from the upload"
grep -qi "^x-content-sha256: $SHA" "$WORK/restored.headers" || fail "wrong or missing X-Content-SHA256: $(cat "$WORK/restored.headers")"
# The browser's last step: decrypt with the key that never left this folder.
openssl enc -d -aes-256-ctr -pbkdf2 -pass "file:$WORK/key.bin" -in "$WORK/restored.bin" -out "$WORK/recovered-plain.bin"
cmp -s "$WORK/recovered-plain.bin" "$WORK/plain.bin" || fail "the decrypted file differs from the original"
LEFT="$(bucket_objects)"
[ -z "$LEFT" ] || fail "the bucket is not empty after the download: $LEFT"
[ "$(package_status)" = vaulted ] || fail "the package is $(package_status) after the download, want vaulted"
[ "$(recovery_field "status || ' ' || (downloaded_at IS NOT NULL) || ' ' || (result_key IS NULL)")" = "restored true true" ] \
    || fail "the request does not show the download"
STATUS="$(download "$WORK/twice.bin" "$WORK/twice.headers")"
[ "$STATUS" = 409 ] || fail "a second download answered $STATUS, want 409"
echo "$SIZE bytes, identical to the upload; decrypts to the original; bucket empty; a second download is refused"

step "A read at 4% with seed 42 fails cleanly: nothing is delivered"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" "$API/packages/$ID/recovery")"
[ "$STATUS" = 202 ] || fail "the second recovery request answered $STATUS, want 202"
READ_JOB2="$(wait_for_job "$ID")"
[ -n "$READ_JOB2" ] || fail "the second read job never appeared on the operator page"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" -X POST \
    --data-urlencode 'error_rate=4' --data-urlencode 'seed=42' "$LAB/jobs/$READ_JOB2/approve")"
[ "$STATUS" = 303 ] || fail "approving the read at 4% answered $STATUS, want 303"
[ "$(wait_for_recovery)" = failed ] || fail "the recovery at 4% ended as: $(recovery_field status)"
REASON="$(recovery_field failure_reason)"
grep -q 'blocks could not be repaired' <<<"$REASON" || fail "unexpected failure reason: $REASON"
[ "$(recovery_field "report->>'failed_blocks'")" -gt 0 ] || fail "the report of a failed decode shows no failed block"
[ "$(recovery_field "(result_key IS NULL) || ' ' || error_rate || ' ' || read_seed")" = "true 0.04 42" ] \
    || fail "the failed request has a file, or lost its rate and seed"
# A failed recovery does not fail the package: the DNA is still in the vault.
[ "$(package_status)" = vaulted ] || fail "the package is $(package_status) after a failed recovery, want vaulted"
STATUS="$(download "$WORK/nothing.bin" "$WORK/nothing.headers")"
[ "$STATUS" = 409 ] || fail "a download after a failed recovery answered $STATUS, want 409"
grep -q '"code":"invalid_status"' "$WORK/nothing.bin" || fail "unexpected body: $(cat "$WORK/nothing.bin")"
LEFT="$(bucket_objects)"
[ -z "$LEFT" ] || fail "the bucket is not empty after a failed recovery: $LEFT"
[ "$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)" = "$VAULT_BEFORE" ] \
    || fail "the vault file changed"
echo "failed: $REASON"
echo "report $(recovery_field report); no download (409); bucket empty; package back to vaulted"

step "The same package is recovered again at 1%"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "$AUTH" "$API/packages/$ID/recovery")"
[ "$STATUS" = 202 ] || fail "the third recovery request answered $STATUS, want 202"
READ_JOB3="$(wait_for_job "$ID")"
[ -n "$READ_JOB3" ] || fail "the third read job never appeared on the operator page"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" -X POST \
    --data-urlencode 'error_rate=1' --data-urlencode 'seed=7' "$LAB/jobs/$READ_JOB3/approve")"
[ "$STATUS" = 303 ] || fail "approving the third read answered $STATUS, want 303"
[ "$(wait_for_recovery)" = restored ] || fail "the third recovery ended as: $(recovery_field status) $(recovery_field failure_reason)"
STATUS="$(download "$WORK/again.bin" "$WORK/again.headers")"
[ "$STATUS" = 200 ] || fail "the download answered $STATUS"
cmp -s "$WORK/again.bin" "$WORK/encrypted.bin" || fail "the bytes of the second recovery differ from the upload"
LEFT="$(bucket_objects)"
[ -z "$LEFT" ] || fail "the bucket is not empty after the download: $LEFT"
[ "$(package_status)" = vaulted ] || fail "the package is $(package_status), want vaulted"
OUTCOMES="$(docker compose exec -T postgres psql -U dnavault -d dnavault -tAc \
    "SELECT string_agg(status, ' ' ORDER BY created_at) FROM recovery_requests WHERE package_id = '$ID'" | tr -d '\r\n')"
[ "$OUTCOMES" = "restored failed restored" ] || fail "the three requests ended as: $OUTCOMES"
ORDER="$(docker compose exec -T postgres psql -U dnavault -d dnavault -tAc \
    "SELECT string_agg(action, ' ' ORDER BY id) FROM audit_events WHERE package_id = '$ID' AND action IN ('recovery.restored', 'recovery.downloaded', 'recovery.failed', 'recovery.expired')" | tr -d '\r\n')"
[ "$ORDER" = "recovery.restored recovery.downloaded recovery.failed recovery.restored recovery.downloaded" ] || fail "audit order is: $ORDER"
echo "identical to the upload again; three requests: $OUTCOMES"

step "A second package is rejected by the operator: it fails, nothing is written"
head -c 2000 /dev/urandom > "$WORK/second.bin"
curl -sS -o "$WORK/second.json" -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $(sha256_of "$WORK/second.bin")" \
    --data-binary "@$WORK/second.bin" "$API/packages?file_name=second.bin.enc"
ID2="$(sed -n 's/.*"id":"\([0-9a-f-]*\)".*/\1/p' "$WORK/second.json")"
[ -n "$ID2" ] || fail "no package id in: $(cat "$WORK/second.json")"
JOB2="$(wait_for_job "$ID2")"
[ -n "$JOB2" ] || fail "the second write job never appeared on the operator page"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" -X POST "$LAB/jobs/$JOB2/reject")"
[ "$STATUS" = 400 ] || fail "rejecting without a reason answered $STATUS, want 400"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" -X POST \
    --data-urlencode 'reason=Not this one: the order was cancelled.' "$LAB/jobs/$JOB2/reject")"
[ "$STATUS" = 303 ] || fail "rejecting answered $STATUS, want 303"
curl -sS -H "$AUTH" "$API/packages/$ID2" > "$WORK/rejected.json"
grep -q '"status":"failed"' "$WORK/rejected.json" || fail "the rejected package is not failed: $(cat "$WORK/rejected.json")"
grep -q 'Not this one: the order was cancelled.' "$WORK/rejected.json" || fail "the operator's reason is not on the package"
docker compose exec -T lab test ! -e "/vault/$ID2.fasta" || fail "a rejected package is in the vault"
[ "$(docker compose exec -T lab sh -c 'ls /vault/*.fasta | wc -l' | tr -d '[:space:]')" = 1 ] || fail "the vault does not hold exactly 1 sequence"
echo "failed with the operator's reason; the vault still holds 1 sequence"

step "A sequence that does not match the file is caught: failed, its files kept for now"
# A third package. Before the operator approves, its design is swapped in the
# object store for a perfectly valid design of DIFFERENT bytes. The lab writes
# what it is given; the read-back then decodes cleanly, to the wrong file.
# Only the comparison with the checksum recorded at upload can catch that.
head -c 2000 /dev/urandom > "$WORK/third.bin"
curl -sS -o "$WORK/third.json" -X POST \
    -H "$AUTH" -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $(sha256_of "$WORK/third.bin")" \
    --data-binary "@$WORK/third.bin" "$API/packages?file_name=third.bin.enc"
ID3="$(sed -n 's/.*"id":"\([0-9a-f-]*\)".*/\1/p' "$WORK/third.json")"
[ -n "$ID3" ] || fail "no package id in: $(cat "$WORK/third.json")"
JOB3="$(wait_for_job "$ID3")"
[ -n "$JOB3" ] || fail "the third write job never appeared on the operator page"
docker compose exec -T worker sh -c \
    'head -c 2000 /dev/urandom > /tmp/o.bin && codec encode /tmp/o.bin /tmp/o.fasta && cat /tmp/o.fasta; rm -f /tmp/o.bin /tmp/o.fasta' \
    > "$WORK/other.fasta"
grep -q '^>strand_000001$' "$WORK/other.fasta" || fail "could not build the other design"
curl -sS --fail -o /dev/null -X PUT --aws-sigv4 "aws:amz:us-east-1:s3" --user "$S3_ACCESS_KEY:$S3_SECRET_KEY" \
    --data-binary "@$WORK/other.fasta" "$S3/$S3_BUCKET/designs/$ID3.fasta" || fail "could not swap the design"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" -X POST "$LAB/jobs/$JOB3/approve")"
[ "$STATUS" = 303 ] || fail "approving the third job answered $STATUS, want 303"
STATUS_NOW=""
for _ in $(seq 1 60); do
    STATUS_NOW="$(curl -sS -H "$AUTH" "$API/packages/$ID3" | sed -n 's/.*"status":"\([a-z_]*\)".*/\1/p')"
    [ "$STATUS_NOW" = failed ] && break
    [ "$STATUS_NOW" = vaulted ] && fail "a package whose sequence does not match its file was vaulted"
    sleep 1
done
[ "$STATUS_NOW" = failed ] || fail "still $STATUS_NOW after 60 seconds"
grep -q 'does not match the file' <(curl -sS -H "$AUTH" "$API/packages/$ID3") || fail "unexpected failure reason: $(curl -sS -H "$AUTH" "$API/packages/$ID3")"
FAILED_AT="$(date +%s)"
# Nothing is deleted yet: the upload, the design and the read are still there,
# for whoever looks into the failure. The last step sees them go.
LEFT="$(bucket_objects)"
for key in "uploads/$ID3" "designs/$ID3.fasta" "reads/$JOB3.fasta"; do
    grep -q "<Key>$key</Key>" <<<"$LEFT" || fail "$key was deleted although the check failed"
done
[ "$(psql_count "SELECT count(*) FROM packages WHERE id = '$ID3' AND upload_key IS NOT NULL AND design_key IS NOT NULL AND purged_at IS NULL AND verified_at IS NULL")" = 1 ] \
    || fail "the failed package lost a pointer or was marked verified or purged"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id = '$ID3' AND action IN ('package.verified', 'package.purged', 'package.vaulted')")" = 0 ] \
    || fail "the audit trail says the failed package was verified or purged"
echo "failed: the read-back decodes, but not to the uploaded file; all 3 objects kept for now"

step "The lab is asked to discard that sequence: nothing is deleted without approval, then only that file"
# The platform cannot delete in the lab (rule 2). It queued a discard job in
# the transaction that failed the package; the lab pulled it like any other.
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID3' AND kind = 'discard'")" = 1 ] \
    || fail "the failed verification did not queue exactly 1 discard job"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id = '$ID2' AND kind = 'discard'")" = 0 ] \
    || fail "a discard was queued for a package that never reached the vault"
DISCARD="$(wait_for_job "$ID3")"
[ -n "$DISCARD" ] || fail "the discard job never appeared on the operator page"
[ "$DISCARD" != "$JOB3" ] || fail "the operator page still shows the write job"
curl -sS --user "$OPERATOR" "$LAB/" > "$WORK/operator.html"
grep -q 'Delete this DNA from the vault' "$WORK/operator.html" || fail "the operator page does not say this job deletes"
grep -q 'does not match the file' "$WORK/operator.html" || fail "the operator page does not show why"
sleep 3   # several polls go by, and nobody approves
docker compose exec -T lab test -f "/vault/$ID3.fasta" || fail "the sequence was deleted before any approval"
VAULTED_SHA="$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' --user "$OPERATOR" -X POST "$LAB/jobs/$DISCARD/approve")"
[ "$STATUS" = 303 ] || fail "approving the discard answered $STATUS, want 303"
docker compose exec -T lab test ! -e "/vault/$ID3.fasta" || fail "/vault/$ID3.fasta is still there after the discard"
# The vaulted package's sequence is the only copy of that file anywhere.
docker compose exec -T lab test -f "/vault/$ID.fasta" || fail "the vaulted package's sequence was deleted"
[ "$(docker compose exec -T lab sha256sum "/vault/$ID.fasta" | cut -d' ' -f1)" = "$VAULTED_SHA" ] \
    || fail "the vaulted package's sequence changed"
[ "$(docker compose exec -T lab sh -c 'ls /vault/*.fasta | wc -l' | tr -d '[:space:]')" = 1 ] || fail "the vault does not hold exactly 1 sequence"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE id = '$DISCARD' AND kind = 'discard' AND status = 'done'")" = 1 ] \
    || fail "the discard job is not done"
[ "$(psql_count "SELECT string_agg(action, '>' ORDER BY id) FROM audit_events WHERE package_id = '$ID3' AND action IN ('discard.requested', 'discard.claimed', 'package.discarded')")" = "discard.requested>discard.claimed>package.discarded" ] \
    || fail "the discard is not in the audit trail, in order"
grep -q '"status":"failed"' <(curl -sS -H "$AUTH" "$API/packages/$ID3") || fail "the package is no longer failed after the discard"
grep -q '"status":"vaulted"' <(curl -sS -H "$AUTH" "$API/packages/$ID") || fail "the first package is no longer vaulted"
echo "discarded after approval: /vault/$ID3.fasta is gone; the vaulted sequence is untouched"

step "The portal serves its page, and its upload route adds the token by itself"
STATUS="$(curl -sS -o "$WORK/page.html" -w '%{http_code}' "$PORTAL/")"
[ "$STATUS" = 200 ] || fail "the portal page answered $STATUS"
grep -q 'Store a file as DNA' "$WORK/page.html" || fail "the portal page does not show the upload screen"
# What a browser would send: encrypted bytes, their checksum, an id of its
# own choosing, and NO token.
head -c 3000 /dev/urandom > "$WORK/fourth.bin"
ID4="$(uuidgen | tr 'A-F' 'a-f')"
STATUS="$(curl -sS -o "$WORK/fourth.json" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $(sha256_of "$WORK/fourth.bin")" \
    --data-binary "@$WORK/fourth.bin" "$PORTAL/api/packages?file_name=fourth.bin.enc&id=$ID4")"
[ "$STATUS" = 201 ] || fail "the upload through the portal answered $STATUS: $(cat "$WORK/fourth.json")"
grep -q "\"id\":\"$ID4\"" "$WORK/fourth.json" || fail "the package does not carry the id chosen by the browser: $(cat "$WORK/fourth.json")"
grep -q "\"sha256\":\"$(sha256_of "$WORK/fourth.bin")\"" <(curl -sS -H "$AUTH" "$API/packages/$ID4") \
    || fail "the platform does not hold the package uploaded through the portal"
# The same id again is refused, and the first upload is left alone.
STATUS="$(curl -sS -o "$WORK/again.json" -w '%{http_code}' -X POST \
    -H "X-Content-SHA256: $(sha256_of "$WORK/fourth.bin")" \
    --data-binary "@$WORK/fourth.bin" "$PORTAL/api/packages?file_name=fourth.bin.enc&id=$ID4")"
[ "$STATUS" = 409 ] || fail "a second upload with the same id answered $STATUS, want 409"
grep -q '"code":"id_taken"' "$WORK/again.json" || fail "unexpected error: $(cat "$WORK/again.json")"
echo "page 200; upload through the portal 201 with id $ID4; the same id again 409"

step "The portal's routes show the package and its audit trail, with no token from the browser"
grep -q "\"id\":\"$ID4\"" <(curl -sS "$PORTAL/api/packages") || fail "the list through the portal does not show the package"
grep -q '"status":"' <(curl -sS "$PORTAL/api/packages/$ID4") || fail "the package through the portal has no status"
curl -sS "$PORTAL/api/packages/$ID4/events" > "$WORK/events.json"
grep -q '"action":"package.uploaded"' "$WORK/events.json" || fail "the audit trail does not start with the upload: $(cat "$WORK/events.json")"
grep -q '"events":\[\]' <(curl -sS -H "$AUTH" "$API/packages/$ID4/events") && fail "the API returned no events for the package"
# An id that is not a UUID is refused by the portal itself.
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/api/packages/not-an-id/events")"
[ "$STATUS" = 400 ] || fail "a bad id through the portal answered $STATUS, want 400"
# A package that is not restored has nothing to download.
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/api/packages/$ID4/download")"
[ "$STATUS" = 409 ] || fail "downloading a package that is not restored answered $STATUS, want 409"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/packages/$ID4")"
[ "$STATUS" = 200 ] || fail "the package's page answered $STATUS"
echo "list, package, events and page answer; a bad id 400; no download for a package that is not restored"

step "Nobody signs in by default: the sign-in routes do not exist (AUTH_MODE=token)"
# The pages open with no session, the header is told "token mode", and the
# routes of the sign-in answer 404. Checked on the built image, because a
# route's answer can be frozen when the image is built.
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/")"
[ "$STATUS" = 200 ] || fail "the home page answered $STATUS without a session, want 200"
[ "$(curl -sS "$PORTAL/auth/me")" = '{"mode":"token"}' ] || fail "/auth/me does not say token mode: $(curl -sS "$PORTAL/auth/me")"
for route in login register callback debug; do
    STATUS="$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/auth/$route")"
    [ "$STATUS" = 404 ] || fail "/auth/$route answered $STATUS in token mode, want 404"
done
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$PORTAL/auth/logout")"
[ "$STATUS" = 404 ] || fail "POST /auth/logout answered $STATUS in token mode, want 404"
# The welcome page (sign in / create account) has no reason to exist: it goes home.
WHERE="$(curl -sS -o /dev/null -w '%{http_code} %{redirect_url}' "$PORTAL/welcome")"
[ "$WHERE" = "303 $PORTAL/" ] || fail "/welcome answered '$WHERE' in token mode, want a 303 to the home page"
echo "pages open without a session; /auth/me says token; login, register, callback, debug and logout answer 404; /welcome goes home"

step "The customer token is nowhere in what the portal sends to browsers"
# Every file the portal can serve to a browser: the page and its scripts.
FOUND="$(docker compose exec -T portal sh -c "grep -rl -- '$CUSTOMER_TOKEN' /app/.next /app/server.js | wc -l" | tr -d '[:space:]')"
[ "$FOUND" = 0 ] || fail "the customer token appears in $FOUND file(s) of the portal's build"
! grep -q -- "$CUSTOMER_TOKEN" "$WORK/page.html" "$WORK/fourth.json" || fail "the customer token was sent to the browser"
# And a forged token from the browser is not what reaches the platform.
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H 'Authorization: Bearer wrong-token' \
    -H "X-Content-SHA256: $(sha256_of "$WORK/fourth.bin")" \
    --data-binary "@$WORK/fourth.bin" "$PORTAL/api/packages?file_name=fifth.bin.enc")"
[ "$STATUS" = 201 ] || fail "an upload with a forged Authorization header answered $STATUS, want 201 (the header is ignored)"
echo "not in the page, not in its scripts, not in the answers; a forged header is ignored"

step "After the retention, the failed packages' files are deleted"
# FAILED_RETENTION is 2 minutes here. The worker's sweep then deletes what a
# failed package left on the platform, whatever made it fail: the rejected
# package (upload, design) and the mismatched one (upload, design, read).
LEFT="$(bucket_objects)"
for _ in $(seq 1 180); do
    grep -q -e "$ID2" -e "$ID3" -e "reads/$JOB3.fasta" <<<"$LEFT" || break
    # Deleted early would be a bug too: nothing may go before the 2 minutes.
    [ $(( $(date +%s) - FAILED_AT )) -ge 115 ] || grep -q "<Key>uploads/$ID3</Key>" <<<"$LEFT" \
        || fail "the failed package's upload was deleted before the retention was over"
    sleep 1
    LEFT="$(bucket_objects)"
done
! grep -q -e "$ID2" -e "$ID3" -e "reads/$JOB3.fasta" <<<"$LEFT" \
    || fail "files of a failed package are still there $(( $(date +%s) - FAILED_AT )) seconds after it failed: $LEFT"
WAITED=$(( $(date +%s) - FAILED_AT ))
# The record follows the deletes by a moment: give it a few seconds.
for _ in $(seq 1 10); do
    [ "$(psql_count "SELECT count(*) FROM packages WHERE id IN ('$ID2', '$ID3') AND purged_at IS NOT NULL")" = 2 ] && break
    sleep 1
done
[ "$(psql_count "SELECT count(*) FROM packages WHERE id IN ('$ID2', '$ID3') AND status = 'failed' AND failure_reason IS NOT NULL AND upload_key IS NULL AND design_key IS NULL AND purged_at IS NOT NULL")" = 2 ] \
    || fail "the two failed packages are not both recorded as purged, still failed, with their reason"
[ "$(psql_count "SELECT count(*) FROM jobs WHERE package_id IN ('$ID2', '$ID3') AND reads_key IS NOT NULL")" = 0 ] \
    || fail "a job still points at a deleted read"
[ "$(psql_count "SELECT count(*) FROM audit_events WHERE package_id IN ('$ID2', '$ID3') AND actor = 'worker' AND action = 'package.purged' AND detail->>'reason' = 'failed'")" = 2 ] \
    || fail "there is not exactly one package.purged audit event for each failed package"
STATUS="$(curl -sS -o /dev/null -w '%{http_code}' -H "$AUTH" "$API/packages/$ID3/design-preview")"
[ "$STATUS" = 410 ] || fail "the preview of a cleaned-up package answered $STATUS, want 410"
# Only failed packages are touched: the one uploaded through the portal a
# moment ago still has its file.
grep -q "<Key>uploads/$ID4</Key>" <<<"$LEFT" || fail "a package that did not fail lost its upload"
echo "both failed packages cleaned up ${WAITED}s after the mismatch; still failed, with their reasons; other packages untouched"

printf '\ne2e passed\n'
