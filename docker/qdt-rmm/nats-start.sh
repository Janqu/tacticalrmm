#!/bin/sh
set -eu
config=/etc/nats/generated/auth.conf
while [ ! -s "$config" ]; do sleep 1; done
nats-server -c /etc/nats/nats.conf &
server=$!
trap 'kill -TERM "$server" 2>/dev/null || true; wait "$server" || true; exit 0' TERM INT
previous=$(cksum "$config")
while kill -0 "$server" 2>/dev/null; do
  sleep 2 &
  wait $! || true
  current=$(cksum "$config")
  if [ "$current" != "$previous" ]; then
    if nats-server -t -c /etc/nats/nats.conf >/dev/null 2>&1; then
      kill -HUP "$server"
      previous=$current
    else
      echo 'NATS authorization configuration rejected' >&2
    fi
  fi
done
wait "$server"
