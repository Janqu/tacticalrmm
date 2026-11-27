#!/bin/bash
set -euo pipefail
umask 077
[[ $EUID == 0 ]] || exit 1
old_port=${1:-8080}
new_port=${2:-18086}
[[ $old_port =~ ^[0-9]+$ && $new_port =~ ^[0-9]+$ ]] || exit 2
work=$(mktemp -d /tmp/qdt-callback-check.XXXXXXXX)
trap 'rm -f "$work"/*; rmdir "$work"' EXIT
query="SELECT agent_id,key,version FROM (SELECT a.agent_id,t.key,a.version,row_number() OVER(PARTITION BY a.version ORDER BY a.last_seen DESC NULLS LAST) AS n FROM agents_agent a JOIN accounts_user u ON u.agent_id=a.id JOIN authtoken_token t ON t.user_id=u.id WHERE u.is_active) s WHERE n=1 ORDER BY version"
runuser -u postgres -- psql tacticalrmm -At -F '|' -c "$query" >"$work/agents"
[[ -s $work/agents ]]
request() {
  printf 'header = "Authorization: Token %s"\nheader = "Host: api.q-dt.de"\nheader = "X-Forwarded-Proto: https"\n' "$token" |
    curl --silent --show-error --max-time 25 --config - --output "$3" --write-out '%{http_code}' "http://127.0.0.1:$1/api/v3/$agent/$2/"
}
while IFS='|' read -r agent token version; do
  for port in "$old_port" "$new_port"; do
    status=$(request "$port" config "$work/$port.json")
    [[ $status == 200 ]] || { echo "config HTTP $status on port $port" >&2; exit 1; }
    jq -e 'has("checkin_syncmesh") and ([to_entries[] | select(.key | startswith("checkin_")) | .value > 0] | all)' "$work/$port.json" >/dev/null
    jq -S 'with_entries(if (.key | startswith("checkin_")) then .value=0 else . end)' "$work/$port.json" >"$work/$port.normalized"
  done
  if ! cmp -s "$work/$old_port.normalized" "$work/$new_port.normalized"; then
    echo "config protocol mismatch for version $version" >&2
    jq -n --slurpfile old "$work/$old_port.normalized" --slurpfile new "$work/$new_port.normalized" '[(($old[0]+$new[0])|keys[]) as $key | select($old[0][$key]!=$new[0][$key]) | $key]' >&2
    exit 1
  fi
  for suffix in checkinterval checkrunner; do
    status=$(request "$new_port" "$suffix" "$work/check.json")
    [[ $status == 200 ]] || { echo "$suffix HTTP $status for version $version" >&2; exit 1; }
    jq -e '.agent > 0 and .check_interval > 0' "$work/check.json" >/dev/null
  done
  status=$(printf 'header = "Authorization: Token %s"\nheader = "Host: api.q-dt.de"\n' "$token" | curl --silent --show-error --max-time 25 --config - --output /dev/null --write-out '%{http_code}' "http://127.0.0.1:$new_port/api/v3/nonexistent-agent/config/")
  [[ $status == 404 ]]
  printf 'PASS config, check interval, checks and agent binding: version %s\n' "$version"
done <"$work/agents"
status=$(curl --silent --show-error --max-time 25 --output /dev/null --write-out '%{http_code}' -H 'Host: api.q-dt.de' "http://127.0.0.1:$new_port/api/v3/nonexistent-agent/config/")
[[ $status == 401 ]]
echo 'PASS anonymous callback access denied'
