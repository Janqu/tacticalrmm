#!/bin/sh
set -eu

client=${1:-}
case "$client" in
  claude|codex) ;;
  *) printf 'Aufruf: sh mcp-easy-setup.sh claude|codex\n' >&2; exit 2 ;;
esac
if ! command -v "$client" >/dev/null 2>&1; then
  printf 'Installiere zuerst den CLI-Client %s.\n' "$client" >&2
  exit 1
fi

name=qdt-rmm-mcp
origin=https://mcp.q-dt.de
endpoint=$origin/mcp
if ! curl --noproxy '*' -fsS --max-time 8 "$origin/.well-known/oauth-protected-resource/mcp" >/dev/null; then
  printf 'MCP ist nur über den Anschluss mit der öffentlichen IP 37.24.64.65 erreichbar.\n' >&2
  exit 1
fi

if "$client" mcp get "$name" >/dev/null 2>&1; then
  printf 'Der MCP-Eintrag %s existiert bereits. Anmeldung: %s mcp login %s\n' "$name" "$client" "$name"
  exit 0
fi

case "$client" in
  claude)
    claude mcp add-json --scope user "$name" \
      "{\"type\":\"http\",\"url\":\"$endpoint\",\"oauth\":{\"scopes\":\"mcp\"}}"
    exec claude mcp login "$name"
    ;;
  codex)
    exec codex mcp add "$name" --url "$endpoint" \
      --oauth-client-registration dcr --oauth-resource "$endpoint"
    ;;
esac
