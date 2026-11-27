#!/bin/sh
set -eu
config=/etc/nats/generated/auth.conf
while [ ! -s "$config" ]; do sleep 1; done
runtime=/tmp/nats.conf
write_runtime() {
  target=$1
  cp /etc/nats/nats.conf "$target"
  cat "$config" >>"$target"
  if [ -s /etc/nats/tls/ca.pem ] && [ -s /etc/nats/tls/server.pem ] && [ -s /etc/nats/tls/server-key.pem ]; then
    cat >>"$target" <<'EOF'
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
}
write_runtime "$runtime"
nats-server -c "$runtime" &
server=$!
trap 'kill -TERM "$server" 2>/dev/null || true; wait "$server" || true; exit 0' TERM INT
previous=$(cksum "$config")
while kill -0 "$server" 2>/dev/null; do
  sleep 2 &
  wait $! || true
  current=$(cksum "$config")
  if [ "$current" != "$previous" ]; then
    candidate=/tmp/nats.conf.next
    write_runtime "$candidate"
    if nats-server -t -c "$candidate" >/dev/null 2>&1; then
      mv "$candidate" "$runtime"
      kill -HUP "$server"
      previous=$current
    else
      rm -f "$candidate"
      echo 'NATS authorization configuration rejected' >&2
    fi
  fi
done
wait "$server"
