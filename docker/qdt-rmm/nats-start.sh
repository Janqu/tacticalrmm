#!/bin/sh
set -eu
config=/etc/nats/generated/auth.conf
while [ ! -s "$config" ]; do sleep 1; done
runtime=/tmp/nats.conf
cp /etc/nats/nats.conf "$runtime"
if [ -s /etc/nats/tls/ca.pem ] && [ -s /etc/nats/tls/server.pem ] && [ -s /etc/nats/tls/server-key.pem ]; then
  cat >>"$runtime" <<'EOF'
tls {
  cert_file: /etc/nats/tls/server.pem
  key_file: /etc/nats/tls/server-key.pem
  ca_file: /etc/nats/tls/ca.pem
  verify: true
  allow_non_tls: true
}
EOF
else
  echo 'NATS TLS assets absent; compatibility transport only' >&2
fi
nats-server -c "$runtime" &
server=$!
trap 'kill -TERM "$server" 2>/dev/null || true; wait "$server" || true; exit 0' TERM INT
previous=$(cksum "$config")
while kill -0 "$server" 2>/dev/null; do
  sleep 2 &
  wait $! || true
  current=$(cksum "$config")
  if [ "$current" != "$previous" ]; then
    if nats-server -t -c "$runtime" >/dev/null 2>&1; then
      kill -HUP "$server"
      previous=$current
    else
      echo 'NATS authorization configuration rejected' >&2
    fi
  fi
done
wait "$server"
