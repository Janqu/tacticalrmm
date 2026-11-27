package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Only fixed messages leave this writer: agent output can contain credentials.
type installerOutput struct {
	tail, stage, reason string
	progress            io.Writer
}

func (out *installerOutput) Write(p []byte) (int, error) {
	text := strings.ToLower(out.tail + string(p))
	nextStage, latestStep := out.stage, -1
	for _, step := range []struct{ match, label string }{
		{"adding agent to dashboard", "Registrierung im RMM"},
		{"installing service", "Windows-Dienst einrichten"},
		{"starting service", "Windows-Dienst starten"},
	} {
		if at := strings.LastIndex(text, step.match); at > latestStep {
			nextStage, latestStep = step.label, at
		}
	}
	if nextStage != out.stage {
		out.stage = nextStage
		if out.progress != nil {
			fmt.Fprintln(out.progress, nextStage+" …")
		}
	}
	latestFailure := -1
	for _, failure := range []struct{ match, message string }{
		{"existing installation found", "Eine alte lokale Agent-Installation muss zuerst regulär entfernt werden."},
		{"installer token has expired", "Die Installationsfreigabe ist abgelaufen. Bitte eine neue EXE im RMM herunterladen."},
		{"old installer detected", "Der veröffentlichte Agent ist veraltet. Bitte die Agent-Downloads auf dem RMM-Server aktualisieren."},
		{"no such host", "Der API-Hostname kann nicht aufgelöst werden. Bitte DNS prüfen."},
		{"x509:", "Das TLS-Zertifikat der API wird nicht akzeptiert. Bitte Zertifikatskette und Windows-Uhrzeit prüfen."},
		{"connection refused", "Die Verbindung zur API wurde abgelehnt. Bitte Firewall und API-Erreichbarkeit prüfen."},
		{"timeout", "Eine Anfrage an die API hat das Zeitlimit überschritten. Bitte Netzwerk, Proxy und Firewall prüfen."},
		{"access is denied", "Windows verweigert den Dateizugriff oder die Diensteinrichtung. Bitte Rechte und Virenschutz-Ereignisse prüfen."},
		{"being used by another process", "Eine Agent-Datei wird noch von einem anderen Prozess verwendet. Bitte die bestehende Installation prüfen."},
	} {
		if at := strings.LastIndex(text, failure.match); at > latestFailure {
			out.reason = failure.message
			latestFailure = at
		}
	}
	if len(text) > 2048 {
		text = text[len(text)-2048:]
	}
	out.tail = text
	return len(p), nil
}

func runInstallerCommand(ctx context.Context, command *exec.Cmd) error {
	out := &installerOutput{stage: "Agent-Installer starten", progress: os.Stdout}
	// A shared writer makes os/exec serialize stdout and stderr writes.
	command.Stdout, command.Stderr = out, out
	command.WaitDelay = 5 * time.Second
	if err := command.Run(); err != nil {
		reason := out.reason
		if ctx.Err() != nil {
			reason = "Das Setup-Zeitlimit wurde überschritten. Bitte vor einem weiteren Versuch den Agent-Status im RMM prüfen."
		} else if command.Process == nil {
			reason = "Der Agent-Installer konnte nicht gestartet werden. Bitte Virenschutz-Ereignisse und Ausführungsrechte prüfen."
		} else if errors.Is(err, exec.ErrWaitDelay) {
			reason = "Der Agent-Installer ist beendet, aber ein Unterprozess hält die Ausgabe offen. Bitte den Agent-Dienst und den Status im RMM prüfen, bevor Setup erneut gestartet wird."
		} else if reason == "" {
			reason = fmt.Sprintf("Exit-Code %d. Bitte den lokalen Agent-Dienst und den Agent-Status im RMM prüfen.", command.ProcessState.ExitCode())
		}
		return fmt.Errorf("Installation fehlgeschlagen. Letzter Schritt: %s. %s", out.stage, reason)
	}
	return nil
}
