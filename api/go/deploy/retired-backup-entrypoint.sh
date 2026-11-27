#!/bin/sh
set -eu
case "${1:-}" in
  ''|--auto) exec sudo -n /usr/local/sbin/qdt-rmm-server-backup ;;
  --schedule) exec systemctl is-enabled qdt-rmm-server-backup.timer ;;
  *) echo 'Native backup supports --auto or --schedule.' >&2; exit 2 ;;
esac
