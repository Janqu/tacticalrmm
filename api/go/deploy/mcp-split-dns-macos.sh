#!/bin/sh
set -eu

if [ "$(uname -s)" != Darwin ]; then
  printf 'Dieses Setup ist für macOS.\n' >&2
  exit 1
fi

umask 077
config=$(mktemp "${TMPDIR:-/tmp}/qdt-mcp-dns.XXXXXX")
trap 'rm -f "$config"' EXIT
cat > "$config" <<'RESOLVER'
# QDT MCP WireGuard
nameserver 10.231.97.1
nameserver 1.1.1.1
timeout 2
RESOLVER

for domain in api.q-dt.de rmm.q-dt.de; do
  if [ "$(/usr/bin/dig +short +time=2 +tries=3 @10.231.97.1 "$domain" A)" != 10.231.97.1 ]; then
    printf 'Der private DNS-Server antwortet nicht für %s. Prüfe den WireGuard-Tunnel.\n' "$domain" >&2
    exit 1
  fi
  target=/etc/resolver/$domain
  if { [ -e "$target" ] || [ -L "$target" ]; } && ! cmp -s "$config" "$target"; then
    printf 'Vorhandener DNS-Eintrag bleibt erhalten: %s\n' "$target" >&2
    exit 1
  fi
done

if [ ! -d /etc/resolver ]; then
  sudo /usr/bin/install -d -m 0755 /etc/resolver
fi
for domain in api.q-dt.de rmm.q-dt.de; do
  sudo /usr/bin/install -o root -g wheel -m 0644 "$config" "/etc/resolver/$domain"
done
sudo /usr/bin/dscacheutil -flushcache
sudo /usr/bin/killall -HUP mDNSResponder

curl --noproxy '*' -fsS --max-time 10 \
  https://api.q-dt.de/.well-known/oauth-protected-resource/mcp >/dev/null
curl --noproxy '*' -fsS --max-time 10 \
  https://rmm.q-dt.de/mcp/authorize >/dev/null
printf 'QDT MCP ist über die normale Adresse erreichbar.\n'
