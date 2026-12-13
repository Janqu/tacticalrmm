#!/bin/sh
# Render first; installation intentionally does not start or enable any timer.
#
# Callers: NATIVE-SCHEDULER-HANDOVER.md; native_schedules_test.go (exec --render/--install).
# No other native-schedules.sh under api/go/deploy (only ignore/output copies).
# Writes systemd unit files under /etc/systemd/system when --install; no DB schemas.
# User instruction: "weiter gehts"
set -eu
mode=${1:---render}
case "$mode" in --render|--install) ;; *) echo 'Usage: native-schedules.sh [--render|--install]' >&2; exit 2;; esac
if [ "$mode" = --install ]; then
	[ "$(id -u)" = 0 ] || { echo 'Installation requires root' >&2; exit 1; }
	test -x /opt/rmm-go-trial/scheduled-jobs
	test -f /etc/qdt-rmm/jobs.env
	include_legacy=false
	if [ -x /opt/rmm-go-trial/legacy-reports ]; then
		include_legacy=true
	fi
	unit_dir=/etc/systemd/system
	stage=$(mktemp -d "$unit_dir/.qdt-native.XXXXXX")
	committed=false
	cleanup() {
		status=$?
		trap - EXIT
		if [ "$committed" = false ]; then
			removed=false
			# Remove only links created by this invocation, never preexisting units.
			for file in "$stage"/*; do
				[ -e "$file" ] || continue
				target="$unit_dir/${file##*/}"
				if [ -f "$file" ] && [ "$file" -ef "$target" ]; then
					rm -f "$target" || status=1
					removed=true
				fi
			done
			if [ "$removed" = true ]; then
				systemctl daemon-reload >/dev/null 2>&1 || true
			fi
		fi
		rm -rf "$stage"
		exit "$status"
	}
	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
fi
emit() {
	if [ "$mode" = --render ]; then
		printf '\n# %s\n' "$1"
		cat
	else
		cat > "$stage/$1"
	fi
}
emit qdt-rmm-scheduled@.service <<'UNIT'
[Unit]
Description=QDT RMM native scheduled job %i
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=oneshot
User=tactical
Group=tactical
EnvironmentFile=/etc/qdt-rmm/jobs.env
ExecStartPre=/bin/sh -ec 'state=$$(/usr/bin/systemctl show --property=ActiveState --value celery.service); test "$$state" = inactive'
ExecStartPre=/bin/sh -ec 'state=$$(/usr/bin/systemctl show --property=ActiveState --value celerybeat.service); test "$$state" = inactive'
ExecStart=/opt/rmm-go-trial/scheduled-jobs --job %i
TimeoutStartSec=11min
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
UNIT
# legacy-reports is optional: EE PDF adapter binary may be absent in this tree.
if [ "$mode" = --render ] || [ "${include_legacy:-false}" = true ]; then
	emit qdt-rmm-legacy-reports.service <<'UNIT'
[Unit]
Description=QDT RMM native scheduled PDF reports
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=oneshot
User=tactical
Group=tactical
EnvironmentFile=/etc/qdt-rmm/jobs.env
ExecStartPre=/bin/sh -ec 'state=$$(/usr/bin/systemctl show --property=ActiveState --value celery.service); test "$$state" = inactive'
ExecStartPre=/bin/sh -ec 'state=$$(/usr/bin/systemctl show --property=ActiveState --value celerybeat.service); test "$$state" = inactive'
ExecStart=/opt/rmm-go-trial/legacy-reports --run-due
TimeoutStartSec=6min
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
UNIT
fi
# UTC matches the effective production Celery timezone. Report/task calendars
# still evaluate each customer's own timezone inside the Go job.
# Names match cmd/scheduled-jobs.
while IFS='|' read -r job calendar interval; do
	[ -n "$job" ] || continue
	if [ "$job" = legacy-reports ]; then
		if [ "$mode" = --install ] && [ "${include_legacy:-false}" != true ]; then
			continue
		fi
		unit=qdt-rmm-legacy-reports.service
	else
		unit="qdt-rmm-scheduled@$job.service"
	fi
	{
		printf '[Unit]\nDescription=QDT RMM schedule: %s\n\n[Timer]\nUnit=%s\n' "$job" "$unit"
		if [ -n "$calendar" ]; then
			printf 'OnCalendar=%s UTC\n' "$calendar"
		else
			printf 'OnActiveSec=%ss\nOnUnitActiveSec=%ss\n' "$interval" "$interval"
		fi
		# No catch-up: never replay an update, script or email after downtime.
		printf 'Persistent=false\nAccuracySec=1s\n\n[Install]\nWantedBy=timers.target\n'
	} | emit "qdt-rmm-native-$job.timer"
done <<'SCHEDULES'
send-due-reports|*-*-* *:*:00|
inventory-due-digest|*-*-* 06:30:00|
auto-approve-win-updates|*-*-* 00,08,16:02:00|
install-scheduled-win-updates|*-*-* *:05:00|
agent-auto-update|*-*-* *:35:00|
agent-rollout|*-*-* *:*:00|
remove-orphaned-tasks|*-*-* 00/2:50:00|
sync-rustdesk|*-*-* *:07/15:00|
firewall-config-capture|*-*-* *:41:00|
agent-availability||150
unsnooze-alerts|*-*-* *:10:00|
core-maintenance|*-*-* *:15:00|
refresh-client-site-checks|*-*-* *:00/3:00|
sync-posix-tasks|*-*-* *:00/2:00|
sync-windows-tasks|*-*-* *:00/2:00|
prune-snmp-readings|*-*-* 03:17:00|
resolve-pending-actions||100
run-scheduled-tasks|*-*-* *:*:00|
resolve-alerts||80
legacy-reports|*-*-* *:*:00|
SCHEDULES
if [ "$mode" = --install ]; then
	# Validate every target before exposing any unit to systemd.
	for file in "$stage"/*; do
		[ -e "$file" ] || continue
		target="$unit_dir/${file##*/}"
		if [ -e "$target" ] || [ -L "$target" ]; then
			echo "Unit already exists: ${file##*/}" >&2
			exit 1
		fi
		chmod 0644 "$file"
	done
	systemd-analyze verify "$stage"/*.service "$stage"/*.timer
	# Same-filesystem hard links refuse concurrent creation instead of overwriting.
	for file in "$stage"/*; do
		[ -e "$file" ] || continue
		ln "$file" "$unit_dir/"
	done
	systemctl daemon-reload
	committed=true
	if [ "$include_legacy" = true ]; then
		echo 'Units installed (including legacy-reports), timers NOT enabled. Drain Python before activation.'
	else
		echo 'Units installed (legacy-reports binary absent, skipped), timers NOT enabled. Drain Python before activation.'
	fi
fi
