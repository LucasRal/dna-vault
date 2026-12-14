#!/usr/bin/env bash
# End-to-end check of the demo through its two pages, in a real browser.
#
# scripts/e2e.sh plays the browser's part with curl. This one starts the same
# stack and lets Playwright drive the real pages: the portal as the customer
# and the lab's operator page as the operator (portal/e2e/demo.spec.ts).
#
# By default it runs as its own Compose project on its own ports, so it can
# run next to your development stack and next to `make e2e`. With --running
# it drives the stack that is already up instead.
set -euo pipefail

cd "$(dirname "$0")/.."

# `--running`: do not start anything. Drive the stack that is already up in
# this folder (the one `make demo` started), and leave it running. This is
# `make demo-check`.
if [ "${1:-}" = "--running" ]; then
    address() { docker compose port "$1" "$2" | sed 's/^0\.0\.0\.0/127.0.0.1/'; }
    PORTAL_PORT="$(address portal 3000)"; PORTAL_PORT="${PORTAL_PORT##*:}"
    LAB_PORT="$(address lab 8090)"; LAB_PORT="${LAB_PORT##*:}"
    OPERATOR_PASSWORD="$(docker compose exec -T lab printenv OPERATOR_PASSWORD)"
    export OPERATOR_PASSWORD
    printf '== Use the running stack (portal on %s, operator page on %s)\n' "$PORTAL_PORT" "$LAB_PORT"
else
    export COMPOSE_PROJECT_NAME=dna-vault-e2e-ui
    export POSTGRES_USER=dnavault POSTGRES_PASSWORD=e2e-password POSTGRES_DB=dnavault
    export POSTGRES_PORT=26432 S3_PORT=29333 API_PORT=29080 LAB_PORT=29090 PORTAL_PORT=24000
    export S3_BUCKET=packages S3_ACCESS_KEY=e2e-key S3_SECRET_KEY=e2e-secret
    export CUSTOMER_TOKEN=e2e-ui-customer-token MAX_UPLOAD_MB=1
    export LAB_TOKEN=e2e-ui-lab-token OPERATOR_PASSWORD=e2e-ui-operator-password LAB_POLL_INTERVAL=1s LAB_PRINT_DURATION=4s
    # Nobody signs in during this run, whatever the local .env says.
    export AUTH_MODE=token

    cleanup() {
        status=$?
        if [ "$status" -ne 0 ]; then
            for service in api worker lab portal; do
                printf '\n-- %s logs --\n' "$service" >&2
                docker compose logs --tail 30 "$service" >&2 || true
            done
            printf '\nA trace of the failed run is in portal/test-results/. Open it with:\n  cd portal && npx playwright show-trace test-results/*/trace.zip\n' >&2
        fi
        docker compose down --volumes --remove-orphans >/dev/null 2>&1 || true
        exit "$status"
    }
    trap cleanup EXIT

    printf '== Start the stack\n'
    docker compose up -d --build --wait
fi

printf '\n== Make sure the test browser is installed\n'
cd portal
# Downloads the browser once (about 100 MB); does nothing when it is there.
npx playwright install chromium

printf '\n== Drive the portal and the operator page\n'
PORTAL_URL="http://127.0.0.1:${PORTAL_PORT}" LAB_URL="http://127.0.0.1:${LAB_PORT}" npx playwright test

printf '\ne2e-ui passed\n'
