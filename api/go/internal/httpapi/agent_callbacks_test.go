package httpapi

import (
	"encoding/json"
	"testing"
)

func TestChocoInstallSucceeded(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         bool
	}{
		{"7zip", "The install of 7zip was successful. Installed 1 package.", true},
		{"Firefox", "FIREFOX already INSTALLED; use --force to reinstall", true},
		{"7zip", "The install of other was successful. Installed 1 package.", false},
		{"7zip", "7zip installed", false},
		{"7zip", "7zip already installed, reinstall", false},
		{"7zip", "", false},
		{"Ä-package", "INSTALL OF ä-PACKAGE WAS SUCCESSFUL INSTALLED", true},
	} {
		if got := chocoInstallSucceeded(tc.name, tc.output); got != tc.want {
			t.Fatalf("%#v got%v", tc, got)
		}
	}
}

func TestChocoDetectionEvidence(t *testing.T) {
	for _, tc := range []struct {
		body                         string
		wantErr, verified, installed bool
	}{
		{`{}`, false, false, true},
		{`{"verified":true,"installed":true,"installed_version":"1.2.3","detection_rule":"chocolatey-local-package"}`, false, true, true},
		{`{"verified":false,"installed":false,"installed_version":"","detection_rule":"chocolatey-local-package"}`, false, false, false},
		{`{"verified":true,"installed":false,"installed_version":"1","detection_rule":"chocolatey-local-package"}`, true, false, true},
		{`{"verified":true,"installed":true,"installed_version":"","detection_rule":"chocolatey-local-package"}`, true, false, true},
		{`{"verified":"true"}`, true, false, true},
	} {
		details := map[string]any{"installed": true}
		var input map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.body), &input); err != nil {
			t.Fatal(err)
		}
		err := applyChocoEvidence(details, input)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: %v", tc.body, err)
		}
		if err == nil && (details["verified"] != tc.verified || details["installed"] != tc.installed) {
			t.Fatal(details)
		}
	}
}
