#!/usr/bin/env bash
# Runs ON THE SERVER, with sudo, once: puts this stack behind the nginx that
# already serves other sites there, and asks for the two certificates.
#
#   sudo ./server-nginx.sh
#
# It reads the names and the port from the .env next to it. It touches one
# file of its own (sites-available/dna-vault.conf), checks the whole nginx
# configuration before reloading, and never restarts nginx.
set -euo pipefail
cd "$(dirname "$0")"

value() { grep "^$1=" .env | cut -d= -f2-; }
DOMAIN="$(value DOMAIN)"
OPERATOR_DOMAIN="$(value OPERATOR_DOMAIN)"
PROXY_PORT="$(value HTTP_PORT)"
[ -n "$DOMAIN" ] && [ -n "$OPERATOR_DOMAIN" ] && [ -n "$PROXY_PORT" ] \
    || { echo "DOMAIN, OPERATOR_DOMAIN and HTTP_PORT must be in .env" >&2; exit 1; }

SITE=/etc/nginx/sites-available/dna-vault.conf
if [ -f "$SITE" ]; then
    echo "== $SITE exists: left as it is (certbot has edited it)"
else
    echo "== Write $SITE"
    # envsubst replaces only the three names listed, so nginx's own
    # variables ($host, $scheme) stay as written.
    DOMAIN="$DOMAIN" OPERATOR_DOMAIN="$OPERATOR_DOMAIN" PROXY_PORT="$PROXY_PORT" \
        envsubst '${DOMAIN} ${OPERATOR_DOMAIN} ${PROXY_PORT}' < nginx-site.conf.template > "$SITE"
    ln -sf "$SITE" /etc/nginx/sites-enabled/dna-vault.conf
fi

echo "== Check the whole nginx configuration, then reload"
if ! nginx -t; then
    echo "nginx refuses the configuration: removing this site again, nothing was reloaded" >&2
    rm -f /etc/nginx/sites-enabled/dna-vault.conf
    exit 1
fi
systemctl reload nginx

echo "== Certificates"
# The issuer checks each name by calling it: both must already point here.
certbot --nginx -d "$DOMAIN" -d "$OPERATOR_DOMAIN" --redirect --non-interactive
nginx -t && systemctl reload nginx
echo "Done: https://$DOMAIN and https://$OPERATOR_DOMAIN"
