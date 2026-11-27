package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestSetupLock(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("run elevated on Windows to exercise the cross-session setup lock")
	}
	first, err := acquireSetupLock()
	if err != nil {
		t.Fatal(err)
	}
	if second, err := acquireSetupLock(); err == nil {
		windows.CloseHandle(second)
		windows.CloseHandle(first)
		t.Fatal("parallel setup acquired the lock")
	}
	if err := windows.CloseHandle(first); err != nil {
		t.Fatal(err)
	}
	next, err := acquireSetupLock()
	if err != nil {
		t.Fatal("lock survived the previous setup", err)
	}
	windows.CloseHandle(next)
}
