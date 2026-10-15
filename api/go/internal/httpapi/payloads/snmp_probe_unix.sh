#!/bin/sh
set -eu
for candidate in /opt/tacticalagent/qdt-snmp-probe /usr/local/bin/qdt-snmp-probe; do
  if [ -f "$candidate" ] && [ -x "$candidate" ] && [ ! -L "$candidate" ]; then
    exec "$candidate" "$@"
  fi
done
echo "native SNMP binary unavailable" >&2
exit 1
