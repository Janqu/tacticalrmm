package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func message(text string, flags uintptr) uintptr {
	body, _ := windows.UTF16PtrFromString(text)
	title, _ := windows.UTF16PtrFromString("QDT Agent Setup")
	result, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), flags)
	return result
}

func verifySignature(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	file := windows.WinTrustFileInfo{FilePath: name}
	file.Size = uint32(unsafe.Sizeof(file))
	data := windows.WinTrustData{UIChoice: windows.WTD_UI_NONE, RevocationChecks: windows.WTD_REVOKE_WHOLECHAIN, UnionChoice: windows.WTD_CHOICE_FILE, FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file), StateAction: windows.WTD_STATEACTION_VERIFY}
	data.Size = uint32(unsafe.Sizeof(data))
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	if err != nil {
		return fmt.Errorf("Die digitale Agent-Signatur konnte nicht geprüft werden. Installation abgebrochen.")
	}
	return nil
}

func install(id string) error {
	lock, err := acquireSetupLock()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	if err := checkExistingInstallation(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	client := setupClient()
	fmt.Println("Installationsfreigabe wird geprüft …")
	cfg, err := resolveSetup(ctx, client, setupAPI, id)
	if err != nil {
		return err
	}
	// Download only into an administrator-controlled directory before executing elevated.
	root := os.Getenv("ProgramFiles")
	if root == "" {
		return fmt.Errorf("Windows-Programmverzeichnis nicht gefunden.")
	}
	dir, err := os.MkdirTemp(root, "QDT-Setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "qdt-agent.exe")
	fmt.Println("Agent wird heruntergeladen …")
	if err := downloadAgent(ctx, client, cfg, path); err != nil {
		return err
	}
	fmt.Println("Digitale Signatur und Zertifikatskette werden geprüft …")
	if err := verifySignature(path); err != nil {
		return err
	}
	fmt.Println("Installationsfreigabe wird für den Installerstart aktualisiert …")
	if cfg, err = refreshSetupToken(ctx, client, cfg, id); err != nil {
		return err
	}
	fmt.Println("Agent wird installiert. Bitte dieses Fenster nicht schließen …")
	command := exec.CommandContext(ctx, path, "-m", "install", "-nomesh", "-api", cfg.API, "-auth", cfg.Token, "-silent", "-logto", "stdout")
	if err := runInstallerCommand(ctx, command); err != nil {
		return err
	}
	fmt.Println("Windows-Dienst wird geprüft …")
	return waitForAgentService(ctx)
}

func acquireSetupLock() (windows.Handle, error) {
	name, _ := windows.UTF16PtrFromString(`Global\QDTAgentSetup`)
	// The handle keeps the named object alive across user sessions; no thread owns it.
	lock, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if lock != 0 {
			windows.CloseHandle(lock)
		}
		if err == windows.ERROR_ALREADY_EXISTS {
			return 0, fmt.Errorf("Ein QDT-Setup läuft bereits. Bitte dessen Abschluss abwarten.")
		}
		return 0, fmt.Errorf("Die Installationssperre konnte nicht angelegt werden. Setup erneut als Administrator starten.")
	}
	return lock, nil
}

func checkExistingInstallation() error {
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\TacticalRMM`, registry.QUERY_VALUE|view)
		if err == nil {
			key.Close()
			return fmt.Errorf("Auf diesem Gerät ist bereits ein QDT-Agent eingerichtet. Bitte den vorhandenen Agenten im RMM prüfen. Für eine Neuinstallation zuerst die bestehende Installation regulär entfernen.")
		}
		if err != registry.ErrNotExist {
			return fmt.Errorf("Die vorhandene Agent-Konfiguration konnte nicht geprüft werden. Installation abgebrochen.")
		}
	}
	return nil
}

func waitForAgentService(ctx context.Context) error {
	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("Der Windows-Dienststatus konnte nicht geprüft werden. Bitte den QDT-Agent-Dienst prüfen.")
	}
	defer manager.Disconnect()
	service, err := manager.OpenService("tacticalrmm")
	if err != nil {
		return fmt.Errorf("Der QDT-Agent-Dienst fehlt nach der Installation. Bitte die Installation im RMM prüfen.")
	}
	defer service.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		status, err := service.Query()
		if err != nil || status.State == svc.Stopped {
			return fmt.Errorf("Der QDT-Agent-Dienst läuft nicht. Bitte den Dienst und den Agent-Status im RMM prüfen.")
		}
		if status.State == svc.Running {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Der Start des QDT-Agent-Dienstes wurde nicht bestätigt. Bitte den Dienst prüfen, bevor Setup erneut gestartet wird.")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		message("Setup-Datei nicht gefunden.", 0x10)
		return
	}
	id, err := setupID(exe)
	if err != nil {
		message(err.Error(), 0x10)
		return
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		verb, _ := windows.UTF16PtrFromString("runas")
		file, _ := windows.UTF16PtrFromString(exe)
		if err := windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL); err != nil {
			message("Installation benötigt Administratorrechte. Die Windows-Abfrage wurde abgebrochen oder konnte nicht geöffnet werden.", 0x10)
		}
		return
	}
	if err := install(id); err != nil {
		message(err.Error(), 0x10)
		return
	}
	message("Der QDT-Agent wurde installiert. Er meldet sich automatisch beim zugeordneten Standort im RMM.", 0x40)
}
