package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

func hasSupportUI(source string) bool {
	info, err := os.Stat(filepath.Join(source, "cmd", "qdt-support", "go.mod"))
	return err == nil && info.Mode().IsRegular()
}

func prepareSupportUI(source, stage, arch string, signing *signingConfig) (func(), error) {
	directory := filepath.Join(source, "agent", "supportpayload")
	if err := os.MkdirAll(directory, 0755); err != nil {
		return nil, err
	}
	payload := filepath.Join(directory, "qdt-support-windows-"+arch+".exe")
	lock := payload + ".lock"
	if err := os.Mkdir(lock, 0700); err != nil {
		return nil, errors.New("another support UI build owns this source/architecture")
	}
	owned, ready := false, false
	cleanup := func() {
		if owned {
			os.Remove(payload)
		}
		os.Remove(lock)
	}
	defer func() {
		if !ready {
			cleanup()
		}
	}()
	file := filepath.Join(stage, "qdt-support.exe")
	cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-tags", "wails", "-ldflags=-s -w -H windowsgui", "-o", file, ".")
	cmd.Dir = filepath.Join(source, "cmd", "qdt-support")
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0")
	if err := cmd.Run(); err != nil {
		return nil, errors.New("Wails support UI build failed; agent release cannot omit the ticket UI")
	}
	if signing != nil {
		signed := file + ".signed"
		if err := signWindowsArtifact(file, signed, signing); err != nil {
			return nil, err
		}
		file = signed
	}
	input, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	output, err := os.OpenFile(payload, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return nil, errors.New("support UI payload already exists or cannot be staged")
	}
	owned = true
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return nil, err
	}
	if err := output.Close(); err != nil {
		return nil, err
	}
	ready = true
	return cleanup, nil
}
