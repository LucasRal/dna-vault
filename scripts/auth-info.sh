#!/usr/bin/env bash
# Prints where the identity provider's console is and how to sign in the
# first time. Called by "make auth-up".
#
# The port and the password come from .env when it has them, otherwise from
# the same defaults as docker-compose.yml. The password is a local
# development value; it is printed so that the first sign-in needs no search.
set -euo pipefail
cd "$(dirname "$0")/.."

# Reads one setting from .env, without running the file as a script.
setting() {
    local value=""
    [ -f .env ] && value="$(grep -E "^$1=" .env | tail -1 | cut -d= -f2- || true)"
    echo "${value:-$2}"
}
PORT="$(setting ZITADEL_PORT 8081)"
PASSWORD="$(setting ZITADEL_ADMIN_PASSWORD Dev-admin-password-1)"

cat <<TEXT

The identity provider is running.

  Console (administration):  http://localhost:$PORT/ui/console
  Sign-in screen:            http://localhost:$PORT
  Login name:                zitadel-admin@zitadel.localhost
  Password:                  $PASSWORD

The password is the one of the FIRST start. If it was changed in the console
since, or if .env changed after that first start, the console's value wins.
Stop it with: make auth-down
TEXT
