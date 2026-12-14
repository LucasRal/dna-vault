#!/usr/bin/env bash
# Checks docker-compose.prod.yml without starting anything (run by make lint).
#
# The production file is a separate file, not an override of the development
# one, so the two can drift. This script reads both the way Compose itself
# resolves them (`docker compose config`) and checks the properties that make
# the production file safe to put on a server.
set -euo pipefail
cd "$(dirname "$0")/.."

# Placeholder values: nothing is started, the file is only resolved.
export IMAGE_PREFIX=registry.example/owner/dna-vault IMAGE_TAG=check
export DOMAIN=vault.example OPERATOR_DOMAIN=lab.example
export POSTGRES_PASSWORD=p S3_ACCESS_KEY=a S3_SECRET_KEY=s CUSTOMER_TOKEN=c LAB_TOKEN=l
export OPERATOR_PASSWORD=o PORTAL_USER=demo PORTAL_PASSWORD_HASH=h

# --env-file /dev/null: Compose would otherwise read the developer's own .env
# and fill in the very values this check expects to be missing.
PROD="$(docker compose --env-file /dev/null -f docker-compose.prod.yml config --format json)"
DEV="$(docker compose --env-file /dev/null -f docker-compose.yml config --format json)"

# A missing secret must stop Compose, not fall back to a development value.
for secret in POSTGRES_PASSWORD S3_SECRET_KEY CUSTOMER_TOKEN LAB_TOKEN OPERATOR_PASSWORD PORTAL_PASSWORD_HASH DOMAIN IMAGE_TAG; do
    if env -u "$secret" docker compose --env-file /dev/null -f docker-compose.prod.yml config >/dev/null 2>&1; then
        echo "check-prod-compose: the file resolves without $secret; it must be required" >&2
        exit 1
    fi
done

PROD="$PROD" DEV="$DEV" python3 - <<'PY'
import json, os, sys

prod = json.loads(os.environ["PROD"])["services"]
dev = json.loads(os.environ["DEV"])["services"]
problems = []

def check(ok, message):
    if not ok:
        problems.append(message)

# 1. Only the proxy publishes ports, and only the web's.
for name, service in prod.items():
    published = sorted((str(p["published"]), p.get("protocol", "tcp")) for p in service.get("ports", []))
    if name == "caddy":
        check(published == [("443", "tcp"), ("443", "udp"), ("80", "tcp")], f"caddy publishes {published}")
    else:
        check(not published, f"{name} publishes ports: {published}")

# 2. Everything restarts by itself; nothing is built on the server.
for name, service in prod.items():
    check(service.get("restart") == "unless-stopped", f"{name} has no restart policy")
    check("build" not in service, f"{name} is built, not pulled")

# 3. Our four images come from the registry, at the chosen tag.
for name in ["api", "worker", "lab", "portal"]:
    image = prod[name]["image"]
    check(image == f"registry.example/owner/dna-vault-{name}:check", f"{name} image is {image}")

# 4. Same services, and every setting the development file passes is passed.
check(set(dev) | {"caddy"} == set(prod), f"services differ: dev {sorted(dev)}, prod {sorted(prod)}")
# The settings of the sign-in (lesson 7.2) mean something only when users
# sign in. Production says AUTH_MODE: token, so it may leave them out; the
# day it says anything else, they are required like the rest.
SIGN_IN_ONLY = {"OIDC_ISSUER", "OIDC_INTERNAL_URL", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET",
                "ZITADEL_PROJECT_ID", "PORTAL_URL", "SESSION_SECRET", "AUTH_DEBUG"}
for name in dev:
    missing = set(dev[name].get("environment", {})) - set(prod.get(name, {}).get("environment", {}))
    if prod.get(name, {}).get("environment", {}).get("AUTH_MODE") == "token":
        missing -= SIGN_IN_ONLY
    check(not missing, f"{name} lacks settings the development file has: {sorted(missing)}")

# 5. No development secret survives.
text = os.environ["PROD"]
for word in ["dev-customer-token", "dev-lab-token", "dev-operator-password", "dnavault-secret"]:
    check(word not in text, f"the development value {word} is in the production file")

# 6. Who can reach whom. Two services can talk only if they share a network.
def networks(name):
    return set(prod[name].get("networks", {}))

def apart(a, b):
    check(not (networks(a) & networks(b)), f"{a} and {b} share a network: {sorted(networks(a) & networks(b))}")

for inner in ["postgres", "objectstore", "api", "worker"]:
    apart("caddy", inner)     # the proxy reaches the two pages, nothing else
for store in ["postgres", "objectstore"]:
    apart("lab", store)       # the lab reaches the api only
    apart("portal", store)    # so does the portal
check(networks("lab") & networks("api"), "the lab cannot reach the api")
check(networks("portal") & networks("api"), "the portal cannot reach the api")
check(networks("caddy") & networks("portal"), "the proxy cannot reach the portal")
check(networks("caddy") & networks("lab"), "the proxy cannot reach the operator page")

# 7. The vault is mounted by the lab, and by nothing else.
for name, service in prod.items():
    mounts = [v.get("source") for v in service.get("volumes", [])]
    check(("vault-data" in mounts) == (name == "lab"), f"{name} and the vault volume: {mounts}")

if problems:
    print("check-prod-compose: docker-compose.prod.yml has problems:", file=sys.stderr)
    for p in problems:
        print("  - " + p, file=sys.stderr)
    sys.exit(1)
print("docker-compose.prod.yml: ok (only the proxy is published; secrets required; zones apart)")
PY
