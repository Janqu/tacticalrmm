#!/bin/sh
# QDT: Wazuh-Agent installieren (Linux/macOS)
# Args: [group]   default: "default"
# Env (script defaults): WAZUH_MANAGER={{global.wazuh_manager}} WAZUH_VERSION={{global.wazuh_version}}
#   WAZUH_REGISTRATION_PASSWORD={{global.wazuh_registration_password}} QDT_AGENT_ID={{agent.agent_id}}
set -eu
GROUP="${1:-default}"
MANAGER="${WAZUH_MANAGER:-}"; VERSION="${WAZUH_VERSION:-}"
PASSWORD="${WAZUH_REGISTRATION_PASSWORD:-}"; AGENT_ID="${QDT_AGENT_ID:-}"

fail() { echo "ERROR: $*" >&2; exit 1; }
printf '%s' "$MANAGER" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$' || fail "WAZUH_MANAGER missing or invalid"
printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || fail "WAZUH_VERSION missing or invalid"
printf '%s' "$GROUP" | grep -Eq '^[A-Za-z0-9_.-]{1,128}$' || fail "invalid group"
printf '%s' "$AGENT_ID" | grep -Eq '^[A-Za-z0-9-]{1,200}$' || fail "QDT_AGENT_ID missing or invalid"
[ "$(id -u)" = 0 ] || fail "must run as root"

OS="$(uname -s)"
if [ "$OS" = Darwin ]; then DIR=/Library/Ossec; else DIR=/var/ossec; fi
CONF="$DIR/etc/ossec.conf"
NAME="$(hostname -s 2>/dev/null || hostname)"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT

# Adds <labels><label key="qdt.agent_id">…</label></labels>; returns 1 if already there.
set_label() {
  label="<label key=\"qdt.agent_id\">$AGENT_ID</label>"
  grep -qF "$label" "$CONF" && return 1
  awk -v label="$label" '
    /<labels>/ { buf = $0; inlab = 1; next }
    inlab { buf = buf "\n" $0; if ($0 ~ /<\/labels>/) { inlab = 0; if (buf !~ /qdt\.agent_id/) print buf }; next }
    /<\/ossec_config>/ && !done { print "  <labels>"; print "    " label; print "  </labels>"; done = 1 }
    { print }' "$CONF" > "$TMP/ossec.conf"
  cat "$TMP/ossec.conf" > "$CONF"
  return 0
}

restart() {
  if [ "$OS" = Darwin ]; then "$DIR/bin/wazuh-control" restart
  else systemctl enable wazuh-agent >/dev/null 2>&1 || true; systemctl restart wazuh-agent; fi
}

installed=""
[ -x "$DIR/bin/wazuh-control" ] && installed="$("$DIR/bin/wazuh-control" info 2>/dev/null | sed -n 's/^WAZUH_VERSION="v\{0,1\}\(.*\)"/\1/p')"
if [ "$installed" = "$VERSION" ] && [ -s "$DIR/etc/client.keys" ]; then
  if set_label; then restart; echo "Label set, agent restarted."; fi
  echo "Wazuh agent $installed already installed and registered."
  exit 0
fi

export WAZUH_MANAGER="$MANAGER" WAZUH_REGISTRATION_SERVER="$MANAGER" WAZUH_AGENT_GROUP="$GROUP" WAZUH_AGENT_NAME="$NAME"
[ -n "$PASSWORD" ] && export WAZUH_REGISTRATION_PASSWORD="$PASSWORD"
ARCH="$(uname -m)"
BASE=https://packages.wazuh.com/4.x
if [ "$OS" = Darwin ]; then
  case "$ARCH" in arm64) PKG=arm64 ;; *) PKG=intel64 ;; esac
  curl -fsSL -o "$TMP/wazuh.pkg" "$BASE/macos/wazuh-agent-$VERSION-1.$PKG.pkg"
  pkgutil --check-signature "$TMP/wazuh.pkg" | grep -q "Wazuh" || fail "installer signature invalid"
  umask 077
  { echo "WAZUH_MANAGER='$MANAGER'"; echo "WAZUH_REGISTRATION_SERVER='$MANAGER'"; echo "WAZUH_AGENT_GROUP='$GROUP'"
    echo "WAZUH_AGENT_NAME='$NAME'"; [ -n "$PASSWORD" ] && echo "WAZUH_REGISTRATION_PASSWORD='$PASSWORD'"; true; } > /tmp/wazuh_envs
  installer -pkg "$TMP/wazuh.pkg" -target / || { rm -f /tmp/wazuh_envs; fail "installer failed"; }
  rm -f /tmp/wazuh_envs
elif command -v dpkg >/dev/null 2>&1; then
  case "$ARCH" in aarch64|arm64) DEB=arm64 ;; x86_64) DEB=amd64 ;; *) fail "unsupported architecture $ARCH" ;; esac
  # ponytail: deb integrity rests on HTTPS from packages.wazuh.com; add the apt repo + key if that is not enough.
  curl -fsSL -o "$TMP/wazuh.deb" "$BASE/apt/pool/main/w/wazuh-agent/wazuh-agent_$VERSION-1_$DEB.deb"
  apt-mark unhold wazuh-agent >/dev/null 2>&1 || true
  DEBIAN_FRONTEND=noninteractive dpkg -i "$TMP/wazuh.deb"
  apt-mark hold wazuh-agent >/dev/null 2>&1 || true   # never newer than the manager
elif command -v rpm >/dev/null 2>&1; then
  case "$ARCH" in aarch64) RPM=aarch64 ;; x86_64) RPM=x86_64 ;; *) fail "unsupported architecture $ARCH" ;; esac
  rpm --import https://packages.wazuh.com/key/GPG-KEY-WAZUH
  curl -fsSL -o "$TMP/wazuh.rpm" "$BASE/yum/wazuh-agent-$VERSION-1.$RPM.rpm"
  rpm -K "$TMP/wazuh.rpm" | grep -qiE "signatures ok|pgp.*ok" || fail "package signature invalid"
  rpm -U --replacepkgs --oldpackage "$TMP/wazuh.rpm"
else
  fail "no dpkg or rpm found"
fi

set_label || true
restart
sleep 10
[ -s "$DIR/etc/client.keys" ] || { tail -n 15 "$DIR/logs/ossec.log"; fail "agent installed but not registered (see ossec.log above)"; }
echo "Wazuh agent $VERSION installed and registered at $MANAGER (group $GROUP)."
