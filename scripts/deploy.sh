#!/usr/bin/env bash
# Deploys the stack to one Linux server over SSH.
#
#   scripts/deploy.sh <ssh-host>
#
# <ssh-host> is whatever `ssh` accepts: user@203.0.113.10, or a name from
# your ~/.ssh/config. The server needs Docker with the Compose plugin, and
# nothing else: no source code, no compiler. See docs/deploy.md.
#
# What it does:
#   1. checks that the server has Docker and Compose;
#   2. copies three files: the Compose file, the proxy's routes, and the
#      set-up script;
#   3. runs the set-up script there: it writes .env with random secrets if
#      there is none, pulls the images, starts the stack, waits for health.
#
# First deploy:
#   DOMAIN=vault.example.org OPERATOR_DOMAIN=lab.example.org \
#   IMAGE_PREFIX=ghcr.io/<owner>/dna-vault scripts/deploy.sh <ssh-host>
# Later deploys (the server remembers the rest in its .env):
#   scripts/deploy.sh <ssh-host>
# Add the identity provider (once), then switch sign-in on:
#   AUTH_DOMAIN=auth.example.org scripts/deploy.sh <ssh-host>
#   AUTH_MODE=oidc OIDC_CLIENT_ID=... ZITADEL_PROJECT_ID=... scripts/deploy.sh <ssh-host>
#
# IMAGE_TAG defaults to the current git commit, the same default as
# `make images`: build and push first, then deploy the same commit.
set -euo pipefail
cd "$(dirname "$0")/.."

HOST="${1:-}"
if [ -z "$HOST" ] || [ "$#" -ne 1 ]; then
    echo "usage: scripts/deploy.sh <ssh-host>" >&2
    exit 2
fi
# The folder on the server, relative to the SSH user's home.
DIR="${DEPLOY_DIR:-dna-vault}"
IMAGE_TAG="${IMAGE_TAG:-$(git rev-parse --short HEAD)}"

if [ -n "$(git status --porcelain)" ]; then
    echo "Note: there are uncommitted changes. Tag $IMAGE_TAG is the last COMMIT; the images must have been built from it." >&2
fi

echo "== Check the server ($HOST)"
# BatchMode: fail instead of asking for a password in the middle of a script.
ssh -o BatchMode=yes "$HOST" 'docker --version && docker compose version' \
    || { echo "Cannot run Docker Compose on $HOST. See docs/deploy.md, step 2." >&2; exit 1; }

echo "== Copy the files to ~/$DIR"
ssh -o BatchMode=yes "$HOST" "mkdir -p '$DIR'"
scp -q -o BatchMode=yes docker-compose.prod.yml docker-compose.identity.yml deploy/Caddyfile deploy/server-setup.sh \
    deploy/nginx-site.conf.template deploy/nginx-auth-site.conf.template deploy/server-nginx.sh "$HOST:$DIR/"
# The identity provider's own routes: the same file as in development.
scp -q -o BatchMode=yes identity/proxy-routes.yml "$HOST:$DIR/proxy-routes.yml"

echo "== Set up and start"
# Only names and the tag travel in this command. The secrets are generated
# on the server and stay there. %q quotes each value for the remote shell.
REMOTE_ENV="IMAGE_TAG=$(printf %q "$IMAGE_TAG")"
for name in DOMAIN OPERATOR_DOMAIN IMAGE_PREFIX DEPLOY_SKIP_PULL BIND_PREFIX HTTP_PORT HTTPS_PORT SITE_SCHEME \
    AUTH_DOMAIN AUTH_MODE OIDC_CLIENT_ID ZITADEL_PROJECT_ID; do
    if [ -n "${!name:-}" ]; then
        REMOTE_ENV="$REMOTE_ENV $name=$(printf %q "${!name}")"
    fi
done
ssh -o BatchMode=yes "$HOST" "cd '$DIR' && chmod +x server-setup.sh && env $REMOTE_ENV ./server-setup.sh"

cat <<DONE

Deployed tag $IMAGE_TAG to $HOST.

The passwords were generated on the server and are only there. To read them:
  ssh $HOST "grep -E '^(DOMAIN|OPERATOR_DOMAIN|PORTAL_USER|PORTAL_PASSWORD|OPERATOR_PASSWORD)=' $DIR/.env"

Then check from outside:
  PORTAL_PASSWORD=... scripts/smoke.sh https://<DOMAIN>
DONE
