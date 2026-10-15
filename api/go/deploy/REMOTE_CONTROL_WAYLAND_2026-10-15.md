# Fernsteuerung: Wayland für unbeaufsichtigte Rechner — 2026-10-15

Bisher bot der Linux-Agent nur einen **privaten Xvfb-Desktop** mit xterm an —
nicht den echten Bildschirm. Auf einem unbeaufsichtigten Wayland-Rechner
(Kiosk, Digital Signage, Werkstattplatz) ist genau der echte Bildschirm
gefragt, und niemand kann einen Consent-Dialog wegklicken.

## Was jetzt passiert

| Schicht | Inhalt |
|---------|--------|
| Agent | `agent/wayland_linux.go` (Session-Erkennung + Capture), `agent/uinput_linux.go` (Eingaben), Backend-Auswahl in `agent/remote_control_linux.go` |
| API | `remote_control`-Telemetrie trägt `desktop_backend` und `desktop_issue` (`internal/agentbus/telemetry.go`) |
| DB | keine Migration; `agents_agent.remote_control` (Migration 038) reicht |

Backend-Auswahl beim Start einer Sitzung:

1. **`wayland_attach`** — laufende Wayland-Session wird übernommen: echter
   Bildschirm, kein Consent-Dialog.
2. **`x11_private`** — Fallback: der bisherige private Xvfb-Desktop.
3. **`none`** — beides nicht möglich; `desktop_issue` nennt den Grund.

`desktop_backend` und `desktop_issue` stehen im Agent-Health und damit in
`agents_agent.remote_control`. Der Grund wird **auch dann** gemeldet, wenn der
X11-Fallback funktioniert — sonst sieht niemand, dass bloß eine
Gruppenmitgliedschaft zwischen Operator und echtem Bildschirm steht.

## Capture: nur wlroots

Unbeaufsichtigter Zugriff schließt das XDG-Screencast-Portal aus (es fragt den
angemeldeten Benutzer). Übrig bleibt `wlr-screencopy`, also `grim`:

- **unterstützt**: sway, labwc, hyprland, river, cage, wayfire, dwl, niri, cosmic-comp
- **nicht unterstützt**: GNOME (gnome-shell/mutter), KDE (kwin_wayland), weston
  → `desktop_issue` erklärt, dass das Portal Consent verlangt, und nennt die
  wlroots-Alternativen. Diese Rechner fallen auf `x11_private` zurück.

`grim` liefert unkomprimiertes PPM, der Agent skaliert und JPEG-kodiert selbst
(kein ImageMagick nötig).

## Eingaben: uinput, deshalb Gruppe `input`

Ein Wayland-Compositor nimmt keine synthetischen X11-Events an. Tastatur und
Maus laufen daher über `/dev/uinput`: der Agent legt zwei virtuelle Geräte an
(Tastatur + **absoluter** Zeiger wie eine VMware/QEMU-USB-Maus, damit die
libinput-Zeigerbeschleunigung die Positionierung nicht verfälscht).

Voraussetzungen auf dem Zielrechner:

```bash
# 1. Kernel-Modul
modprobe uinput
echo uinput > /etc/modules-load.d/uinput.conf

# 2. Zugriff. Agent als root: fertig. Agent als eigener Benutzer:
cat > /etc/udev/rules.d/99-qdt-uinput.rules <<'EOF'
KERNEL=="uinput", GROUP="input", MODE="0660"
EOF
udevadm control --reload-rules && udevadm trigger
usermod -aG input <agent-benutzer>   # danach Agent-Dienst neu starten
```

Fehlt das, meldet `desktop_issue` genau diesen Satz („add its user to the
group input“), und die Sitzung nutzt den X11-Fallback.

Paketbedarf für `wayland_attach`: `grim`, optional `wl-clipboard`
(`wl-copy`/`wl-paste`) für die Zwischenablage. Der private X11-Desktop braucht
weiterhin Xvfb, xauth, xterm, ImageMagick, xdotool, xclip.

## Bekannte Grenzen

- Ein Monitor pro Sitzung (die primäre Ausgabe); Multi-Output-Auswahl fehlt.
- Zeigerkoordinaten werden als Bruchteil des Bildschirms gesendet; bei
  HiDPI-Ausgaben mit Skalierungsfaktor ≠ 1 bleibt die Zuordnung ungetestet.
- Volle Auflösung pro Frame, Skalierung im Agent — bei 4K-Kiosken ggf.
  `grim -s` nachrüsten.
- Läuft der Agent nicht als root und gehört die Session einem anderen
  Benutzer, ist dessen `/run/user/<uid>` (0700) nicht erreichbar;
  `desktop_issue` sagt das.

## Verifikation

```bash
cd ../rmmagent && go test ./agent -run 'Wayland|Uinput|PPM|ScaleRemote|Wheel'
cd ../rmmagent && GOOS=linux go vet ./agent
cd api/go && go test ./internal/agentbus
```

Der Hardware-Test, der echte uinput-Geräte anlegt, läuft nur auf Wunsch:

```bash
QDT_TEST_UINPUT=1 go test ./agent -run TestUinputDeviceCreate   # als root, mit uinput
```

Smoke auf einem sway-Kiosk: Agent-Health prüfen
(`desktop_backend = wayland_attach`), Fernsteuerung öffnen, Mauszeiger an eine
Bildschirmecke setzen, tippen, Strg+C/Strg+V gegen die Zwischenablage testen.
