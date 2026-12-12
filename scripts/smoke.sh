#!/usr/bin/env bash
# A smoke test of a deployed stack, run from your own machine.
#
#   PORTAL_PASSWORD=... scripts/smoke.sh https://vault.example.org
#
# It looks at the server the way the internet does:
#   1. the portal answers over HTTPS, and http:// is redirected to it;
#   2. the portal asks for its password;
#   3. a file uploaded through the portal is encoded: the package reaches
#      awaiting_write (so the portal, the api, the database, the object
#      store and the worker all work, and work together);
#   4. the api, the database, the object store, and the portal's and the
#      lab's own ports are NOT reachable from outside.
#
# The file it uploads is random bytes: it stands for an encrypted file. The
# package it creates stays, waiting for the operator; reject it on the
# operator page.
#
# Settings:
#   PORTAL_USER, PORTAL_PASSWORD  the portal's door (user defaults to "demo")
#   OPERATOR_URL                  optional; also checks the operator page
#   SMOKE_PORTS                   ports that must be closed
#                                 (default: 8080 5432 8333 3000 8090 2019)
#   SMOKE_INSECURE=1              accept a certificate that is not publicly
#                                 trusted (a local rehearsal only)
set -euo pipefail

URL="${1:-}"
if [ -z "$URL" ] || [ "$#" -ne 1 ]; then
    echo "usage: scripts/smoke.sh <portal-url>   (for example https://vault.example.org)" >&2
    exit 2
fi
URL="${URL%/}"
case "$URL" in
    https://*) ;;
    *) echo "The URL must start with https:// (got: $URL)" >&2; exit 2 ;;
esac

# https://name:port/path -> name, and the port if there is one.
AUTHORITY="${URL#https://}"; AUTHORITY="${AUTHORITY%%/*}"
HOST="${AUTHORITY%%:*}"
PORTAL_USER="${PORTAL_USER:-demo}"
PORTS="${SMOKE_PORTS:-8080 5432 8333 3000 8090 2019}"
CURL=(curl -sS --connect-timeout 10 --max-time 60)
[ "${SMOKE_INSECURE:-0}" = 1 ] && CURL+=(-k)
AUTH=()
[ -n "${PORTAL_PASSWORD:-}" ] && AUTH=(--user "$PORTAL_USER:$PORTAL_PASSWORD")

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

step() { printf '\n== %s\n' "$1"; }
fail() { printf 'FAILED: %s\n' "$1" >&2; exit 1; }

step "The portal answers over HTTPS, with a certificate this machine trusts"
STATUS="$("${CURL[@]}" -o /dev/null -w '%{http_code}' "$URL/" 2>"$WORK/err")" \
    || fail "no HTTPS answer from $URL: $(cat "$WORK/err")"
echo "answered $STATUS"

step "The portal asks for its password"
[ "$STATUS" = 401 ] || fail "the portal answered $STATUS without a password, want 401: it is open to anyone"
[ "${#AUTH[@]}" -gt 0 ] || fail "set PORTAL_PASSWORD to go further (it is in the server's .env)"
STATUS="$("${CURL[@]}" "${AUTH[@]}" -o "$WORK/page.html" -w '%{http_code}' "$URL/")"
[ "$STATUS" = 200 ] || fail "the portal answered $STATUS with the password, want 200"
grep -q 'Store a file as DNA' "$WORK/page.html" || fail "the page is not the portal's upload page"
echo "401 without, 200 with; the upload page is served"

# Only when the site is on the standard port: http:// lives on port 80.
if [ "$AUTHORITY" = "$HOST" ]; then
    step "http:// is redirected to https://"
    TARGET="$("${CURL[@]}" -o /dev/null -w '%{http_code} %{redirect_url}' "http://$HOST/")" || fail "port 80 does not answer"
    case "$TARGET" in
        30[18]\ https://*) echo "$TARGET" ;;
        *) fail "http://$HOST/ answered '$TARGET', want a redirect to https://" ;;
    esac
fi

step "Upload a file through the portal"
head -c 20000 /dev/urandom > "$WORK/smoke.bin"
SHA="$(openssl dgst -sha256 -r "$WORK/smoke.bin" | cut -d' ' -f1)"
ID="$(uuidgen | tr 'A-F' 'a-f')"
STATUS="$("${CURL[@]}" "${AUTH[@]}" -o "$WORK/created.json" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/octet-stream' -H "X-Content-SHA256: $SHA" \
    --data-binary "@$WORK/smoke.bin" "$URL/api/packages?file_name=smoke-test.bin.enc&id=$ID")"
[ "$STATUS" = 201 ] || fail "the upload answered $STATUS: $(cat "$WORK/created.json")"
grep -q "\"sha256\":\"$SHA\"" "$WORK/created.json" || fail "the platform recorded another checksum: $(cat "$WORK/created.json")"
echo "201, package $ID"

step "The worker encodes it: the package reaches awaiting_write"
NOW=""
for _ in $(seq 1 60); do
    NOW="$("${CURL[@]}" "${AUTH[@]}" "$URL/api/packages/$ID" | sed -n 's/.*"status":"\([a-z_]*\)".*/\1/p')"
    [ "$NOW" = awaiting_write ] && break
    [ "$NOW" = failed ] && fail "the package failed: $("${CURL[@]}" "${AUTH[@]}" "$URL/api/packages/$ID")"
    sleep 1
done
[ "$NOW" = awaiting_write ] || fail "the package is still '$NOW' after 60 seconds"
"${CURL[@]}" "${AUTH[@]}" "$URL/api/packages/$ID/design-preview" | grep -q '^>strand_000001' \
    || fail "the design preview does not show strands"
echo "awaiting_write, and its DNA design can be read"

if [ -n "${OPERATOR_URL:-}" ]; then
    step "The operator page asks for its password"
    STATUS="$("${CURL[@]}" -o /dev/null -w '%{http_code}' "${OPERATOR_URL%/}/")"
    [ "$STATUS" = 401 ] || fail "the operator page answered $STATUS without a password, want 401"
    # The portal's password must not open the operator page.
    if [ "${#AUTH[@]}" -gt 0 ]; then
        STATUS="$("${CURL[@]}" --user "operator:$PORTAL_PASSWORD" -o /dev/null -w '%{http_code}' "${OPERATOR_URL%/}/")"
        [ "$STATUS" = 401 ] || fail "the portal's password opens the operator page ($STATUS)"
    fi
    echo "401"
fi

step "Nothing else is reachable from outside"
# For each port: try to connect. curl's exit code tells what happened:
#   7  connection refused      closed: good
#   28 no answer in time       filtered by a firewall: good
#   anything else              something answered: the port is open
for port in $PORTS; do
    code=0
    curl -s -o /dev/null --connect-timeout 4 --max-time 6 "http://$HOST:$port/" || code=$?
    case "$code" in
        7) echo "port $port: closed" ;;
        28) echo "port $port: no answer (filtered)" ;;
        *) fail "port $port on $HOST is reachable from here (curl exit $code): it must not be published" ;;
    esac
done

cat <<DONE

smoke passed

The test package $ID is waiting for the operator.
Reject it on the operator page (reason: "smoke test").
DONE
