#!/usr/bin/env bash
# Runs ON THE SERVER, with sudo: puts this stack behind the nginx that
# already serves other sites there, and asks for the certificates.
#
#   sudo ./server-nginx.sh
#
# It reads the names and the port from the .env next to it. It writes only
# files of its own (sites-available/dna-vault*.conf), leaves one that exists
# alone, checks the whole nginx configuration before every reload, and never
# restarts nginx. Run it again after adding a name (the identity provider):
# what is already done is skipped.
set -euo pipefail
cd "$(dirname "$0")"

value() { grep "^$1=" .env | tail -1 | cut -d= -f2- || true; }
DOMAIN="$(value DOMAIN)"
OPERATOR_DOMAIN="$(value OPERATOR_DOMAIN)"
AUTH_DOMAIN="$(value AUTH_DOMAIN)"
PROXY_PORT="$(value HTTP_PORT)"
[ -n "$DOMAIN" ] && [ -n "$OPERATOR_DOMAIN" ] && [ -n "$PROXY_PORT" ] \
    || { echo "DOMAIN, OPERATOR_DOMAIN and HTTP_PORT must be in .env" >&2; exit 1; }

# site <file name> <template> <name>...: one site file and its certificate.
site() {
    local file="/etc/nginx/sites-available/$1" link="/etc/nginx/sites-enabled/$1" template="$2"
    shift 2
    if [ -f "$file" ]; then
        echo "== $file exists: left as it is"
    else
        echo "== Write $file"
        # envsubst replaces only the names listed, so nginx's own variables
        # ($host, $scheme) stay as written.
        DOMAIN="$DOMAIN" OPERATOR_DOMAIN="$OPERATOR_DOMAIN" AUTH_DOMAIN="$AUTH_DOMAIN" PROXY_PORT="$PROXY_PORT" \
            envsubst '${DOMAIN} ${OPERATOR_DOMAIN} ${AUTH_DOMAIN} ${PROXY_PORT}' < "$template" > "$file"
        ln -sf "$file" "$link"
        echo "== Check the whole nginx configuration, then reload"
        if ! nginx -t; then
            echo "nginx refuses the configuration: removing this site again, nothing was reloaded" >&2
            rm -f "$link" "$file"
            exit 1
        fi
        systemctl reload nginx
    fi

    # certbot writes ssl_certificate into the file when it has succeeded.
    if grep -q ssl_certificate "$file"; then
        echo "== $* already has its certificate"
        return
    fi
    echo "== Certificate for $*"
    # The issuer checks each name by calling it: it must already point here.
    local names=()
    for name in "$@"; do names+=(-d "$name"); done
    certbot --nginx "${names[@]}" --redirect --non-interactive
    nginx -t && systemctl reload nginx
}

site dna-vault.conf nginx-site.conf.template "$DOMAIN" "$OPERATOR_DOMAIN"
if [ -n "$AUTH_DOMAIN" ]; then
    site dna-vault-auth.conf nginx-auth-site.conf.template "$AUTH_DOMAIN"
fi
echo "Done: https://$DOMAIN and https://$OPERATOR_DOMAIN${AUTH_DOMAIN:+ and https://$AUTH_DOMAIN}"
