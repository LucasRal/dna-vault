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

# The identity provider is a second file, read together with the first.
# Resolved a second time with both, and its own placeholder values.
export_auth() {
    export AUTH_DOMAIN=auth.example ZITADEL_MASTERKEY=m ZITADEL_ADMIN_PASSWORD=a
    export ZITADEL_COOKIE_SECRET=c ZITADEL_DB_ADMIN_PASSWORD=d ZITADEL_DB_PASSWORD=u
}
BOTH="-f docker-compose.prod.yml -f docker-compose.identity.yml"
# shellcheck disable=SC2086
PROD_AUTH="$(export_auth; docker compose --env-file /dev/null $BOTH config --format json)"
DEV_AUTH="$(docker compose --env-file /dev/null -f docker-compose.yml --profile auth config --format json)"
# With the provider on, each of its secrets is required too.
for secret in AUTH_DOMAIN ZITADEL_MASTERKEY ZITADEL_ADMIN_PASSWORD ZITADEL_COOKIE_SECRET ZITADEL_DB_ADMIN_PASSWORD ZITADEL_DB_PASSWORD; do
    # shellcheck disable=SC2086
    if (export_auth; env -u "$secret" docker compose --env-file /dev/null $BOTH config >/dev/null 2>&1); then
        echo "check-prod-compose: with the identity provider, the files resolve without $secret; it must be required" >&2
        exit 1
    fi
done

PROD="$PROD" DEV="$DEV" PROD_AUTH="$PROD_AUTH" DEV_AUTH="$DEV_AUTH" python3 - <<'PY'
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
for name in dev:
    missing = set(dev[name].get("environment", {})) - set(prod.get(name, {}).get("environment", {}))
    check(not missing, f"{name} lacks settings the development file has: {sorted(missing)}")
# Nobody signs in unless the server's .env says so, and both sides read the
# same setting, so they cannot disagree.
for name in ["api", "portal"]:
    check(prod[name]["environment"].get("AUTH_MODE") == "token", f"{name}: AUTH_MODE must default to token")
# Sign-in is tied to the public names: the portal's own address and the
# provider's are https, built from DOMAIN and AUTH_DOMAIN.
auth_env = json.loads(os.environ["PROD_AUTH"])["services"]
check(auth_env["portal"]["environment"].get("PORTAL_URL") == "https://vault.example", "the portal's PORTAL_URL is not https://<DOMAIN>")
for name in ["api", "portal"]:
    check(auth_env[name]["environment"].get("OIDC_ISSUER") == "https://auth.example", f"{name}: OIDC_ISSUER is not https://<AUTH_DOMAIN>")
check(auth_env["portal"]["environment"].get("AUTH_DEBUG") == "false", "the token debug page must be off on a server")

# 5. No development secret survives.
text = os.environ["PROD"]
text += os.environ["PROD_AUTH"] + open("docker-compose.prod.yml").read() + open("docker-compose.identity.yml").read()
for word in ["dev-customer-token", "dev-lab-token", "dev-operator-password", "dnavault-secret",
             "DevOnlyMasterKey", "Dev-admin-password", "dev-zitadel", "dev-only"]:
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

# 8. The identity provider (docker-compose.identity.yml).
full = json.loads(os.environ["PROD_AUTH"])["services"]
dev_full = json.loads(os.environ["DEV_AUTH"])["services"]
provider = ["zitadel-postgres", "zitadel-api", "zitadel-login", "zitadel-proxy"]
check(set(full) - set(prod) == set(provider), f"the identity file adds {sorted(set(full) - set(prod))}, want {provider}")
if set(provider) <= set(full):
    nets = lambda name: set(full[name].get("networks", {}))
    for name in provider:
        s = full[name]
        check(not s.get("ports"), f"{name} publishes ports; only caddy may")
        check(s.get("restart") == "unless-stopped", f"{name} has no restart policy")
        check(s.get("mem_limit"), f"{name} has no memory limit")
        # The same program versions as the ones tried in development.
        check(s["image"] == dev_full[name]["image"], f"{name}: image {s['image']}, development runs {dev_full[name]['image']}")
    # Its database is its own, and nothing of the vault can reach it.
    check(nets("zitadel-postgres") == {"identity"}, f"zitadel-postgres is on {sorted(nets('zitadel-postgres'))}")
    for name in prod:
        check("identity" not in nets(name), f"{name} is on the provider's own network")
    mounts = lambda name: {v.get("source") for v in full[name].get("volumes", [])}
    check(not (mounts("zitadel-postgres") & mounts("postgres")), "the provider's database shares a volume with ours")
    # Who reaches the provider's proxy: caddy (for browsers), the portal and
    # the api (for the keys and the token exchange). Nothing else.
    for name in ["caddy", "portal", "api"]:
        check(nets(name) & nets("zitadel-proxy"), f"{name} cannot reach the provider's proxy")
    for name in ["postgres", "objectstore", "worker", "lab"]:
        check(not (nets(name) & nets("zitadel-proxy")), f"{name} can reach the provider's proxy")
    # Rule from section 6 still holds with the provider on.
    for inner in ["postgres", "objectstore", "api", "worker", "zitadel-postgres", "zitadel-api"]:
        check(not (nets("caddy") & nets(inner)), f"caddy and {inner} share a network")
    env = full["zitadel-api"]["environment"]
    check(env.get("ZITADEL_EXTERNALDOMAIN") == "auth.example" and str(env.get("ZITADEL_EXTERNALPORT")) == "443"
          and str(env.get("ZITADEL_EXTERNALSECURE")).lower() == "true", "the provider's public address is not https://<AUTH_DOMAIN>")
    check(str(env.get("ZITADEL_FIRSTINSTANCE_ORG_HUMAN_PASSWORDCHANGEREQUIRED")).lower() == "true",
          "the first administrator must change the generated password at the first sign-in")

if problems:
    print("check-prod-compose: docker-compose.prod.yml has problems:", file=sys.stderr)
    for p in problems:
        print("  - " + p, file=sys.stderr)
    sys.exit(1)
print("docker-compose.prod.yml: ok (only the proxy is published; secrets required; zones apart; identity provider in its own file)")
PY
