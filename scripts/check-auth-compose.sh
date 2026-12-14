#!/usr/bin/env bash
# Checks the identity provider's part of docker-compose.yml without starting
# anything (make lint runs it). It reads the file the way Compose resolves
# it, with no .env, so the result is the same on every machine.
#
# What it holds true:
#   1. Without --profile auth, nothing of the identity provider exists: the
#      usual "docker compose up" is unchanged.
#   2. With it, four services are added, and only the proxy has a door on
#      this machine: port 8081, on the loopback address.
#   3. The provider's database is its own: its own service and its own
#      volume, on a network our services are not on. The portal can reach
#      the provider's proxy (network identity-door) and nothing behind it.
#   6. Users do not sign in unless asked: AUTH_MODE defaults to "token".
#   4. Every image is pinned to a version.
#   5. The default master key is exactly 32 characters (the provider refuses
#      to start with any other length).
set -euo pipefail
cd "$(dirname "$0")/.."

fail() { echo "check-auth-compose: $*" >&2; exit 1; }
compose() { docker compose --env-file /dev/null -f docker-compose.yml "$@"; }

AUTH="zitadel-api zitadel-login zitadel-postgres zitadel-proxy"

plain="$(compose config --services | sort | tr '\n' ' ')"
for s in $AUTH; do
    case " $plain " in *" $s "*) fail "$s is started without --profile auth" ;; esac
done

with="$(compose --profile auth config --services | sort | tr '\n' ' ')"
for s in $AUTH; do
    case " $with " in *" $s "*) ;; *) fail "$s is missing from profile auth" ;; esac
done

json="$(compose --profile auth config --format json)"
python3 - "$json" <<'PY' || exit 1
import json, sys
cfg = json.loads(sys.argv[1])
services = cfg["services"]
auth = ["zitadel-api", "zitadel-login", "zitadel-postgres", "zitadel-proxy"]

def fail(msg):
    print("check-auth-compose: " + msg, file=sys.stderr)
    sys.exit(1)

for name in auth:
    s = services[name]
    image = s["image"]
    tag = image.rsplit(":", 1)[1] if ":" in image.rsplit("/", 1)[-1] else ""
    if not tag or tag == "latest":
        fail(f"{name}: image {image} is not pinned to a version")
    ports = s.get("ports", [])
    if name != "zitadel-proxy":
        if ports:
            fail(f"{name} publishes a port; only the proxy may")
        continue
    if len(ports) != 1 or ports[0].get("host_ip") != "127.0.0.1" or str(ports[0].get("published")) != "8081":
        fail(f"the proxy must publish exactly 127.0.0.1:8081, got {ports}")
    for volume in s.get("volumes", []):
        if "docker.sock" in str(volume.get("source", "")):
            fail("the proxy mounts the Docker socket")

# Its own network: none of ours is on it. The one way in is the proxy,
# which shares the network identity-door with the portal.
want = {name: {"identity"} for name in auth}
want["zitadel-proxy"] = {"identity", "identity-door"}
for name, s in services.items():
    nets = set(s.get("networks", {}))
    if name in auth and nets != want[name]:
        fail(f"{name} must be on {sorted(want[name])}, got {sorted(nets)}")
    if name not in auth and "identity" in nets:
        fail(f"{name} is on the identity network")
    # The portal signs users in; the api fetches the keys to check tokens.
    if "identity-door" in nets and name not in ("zitadel-proxy", "portal", "api"):
        fail(f"{name} is on the identity-door network; only the proxy, the portal and the api may")

portal = services["portal"]["environment"]
if portal.get("AUTH_MODE") != "token":
    fail(f"AUTH_MODE must default to token, got {portal.get('AUTH_MODE')!r}")
api = services["api"]["environment"]
if api.get("AUTH_MODE") != "token":
    fail(f"the api's AUTH_MODE must default to token, got {api.get('AUTH_MODE')!r}")
if len(portal.get("SESSION_SECRET", "")) < 32:
    fail("the default session secret is shorter than 32 characters")

# Its own database volume.
mounts = {v.get("source") for v in services["zitadel-postgres"].get("volumes", [])}
ours = {v.get("source") for v in services["postgres"].get("volumes", [])}
if not mounts or mounts & ours:
    fail("the provider's database shares a volume with ours")

key = services["zitadel-api"]["environment"].get("ZITADEL_MASTERKEY", "")
if len(key) != 32:
    fail(f"the default master key has {len(key)} characters, it must have exactly 32")
if len(services["zitadel-login"]["environment"].get("ZITADEL_SESSION_COOKIE_SECRET", "")) < 32:
    fail("the default cookie secret is shorter than 32 characters")
PY
echo "docker-compose.yml: profile auth is separate, pinned, and opens only 127.0.0.1:8081; AUTH_MODE defaults to token"
