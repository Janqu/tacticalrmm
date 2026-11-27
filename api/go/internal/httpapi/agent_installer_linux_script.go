package httpapi

// Package sets match the agent's build/linux-remote-desktop/install.sh.
const linuxRemoteDependencies = `
run_root() {
    if [ "$(id -u)" -eq 0 ]; then "$@"; else sudo "$@"; fi
}
remote_programs="Xvfb xauth xterm import xdotool xclip dbus-run-session xfce4-session xfwm4 xfce4-panel xfdesktop thunar"
missing=0
installed=0
for program in $remote_programs; do
    command -v "$program" >/dev/null 2>&1 || missing=1
done
if [ "$missing" -eq 1 ]; then
    if command -v apt-get >/dev/null 2>&1; then
        installed=1
        run_root apt-get update
        run_root env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
            xvfb xauth xterm imagemagick xdotool xclip fonts-dejavu-core dbus \
            xfce4-session xfwm4 xfce4-panel xfdesktop4 thunar
    elif command -v apk >/dev/null 2>&1; then
        installed=1
        run_root apk add --no-cache xvfb xauth xterm imagemagick xdotool xclip font-dejavu \
            dbus xfce4-session xfwm4 xfce4-panel xfdesktop thunar
    else
        echo 'Remote desktop dependencies could not be installed automatically. Install Xvfb, xauth, xterm, ImageMagick, xdotool, xclip, D-Bus and XFCE for a graphical maintenance session.' >&2
    fi
fi
if [ "$installed" -eq 1 ]; then
    for program in $remote_programs; do
        command -v "$program" >/dev/null 2>&1 || {
            echo "Remote desktop installation incomplete: $program is missing." >&2
            exit 1
        }
    done
fi
`
