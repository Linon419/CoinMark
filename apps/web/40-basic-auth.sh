#!/bin/sh
# Writes the Nginx Basic Auth config from BASIC_AUTH_USER / BASIC_AUTH_PASSWORD.
# Run by the nginx image entrypoint (/docker-entrypoint.d) before Nginx starts.
set -eu

conf=/etc/nginx/auth.conf

if [ -n "${BASIC_AUTH_USER:-}" ] && [ -n "${BASIC_AUTH_PASSWORD:-}" ]; then
  hash="$(printf '%s\n' "$BASIC_AUTH_PASSWORD" | openssl passwd -apr1 -stdin)"
  printf '%s:%s\n' "$BASIC_AUTH_USER" "$hash" > /etc/nginx/.htpasswd
  printf 'auth_basic "CoinMark";\nauth_basic_user_file /etc/nginx/.htpasswd;\n' > "$conf"
  echo "basic-auth: enabled for user '$BASIC_AUTH_USER'"
else
  : > "$conf"
  echo "basic-auth: WARNING disabled (BASIC_AUTH_USER / BASIC_AUTH_PASSWORD not set)," \
    "anyone who can reach this port can read and change data"
fi
