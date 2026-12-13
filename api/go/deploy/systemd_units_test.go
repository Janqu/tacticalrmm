package deploy

import (
	"os"
	"strings"
	"testing"
)

func TestHardenedUnitsShipped(t *testing.T) {
	required := []string{"NoNewPrivileges=yes", "PrivateTmp=yes", "ProtectSystem=strict", "ProtectHome=yes", "CapabilityBoundingSet=\n", "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6", "ProtectKernelTunables=yes", "ProtectControlGroups=yes", "RestrictSUIDSGID=yes", "LockPersonality=yes"}
	for unit, extra := range map[string][]string{
		"rmm-go-callbacks.service":                        {"EnvironmentFile=/etc/qdt-rmm/api.env"},
		"qdt-backup-monitor.service":                      {"EnvironmentFile=/etc/qdt-rmm/api.env"},
		"qdt-backup-notify.service":                       {"EnvironmentFile=/etc/qdt-rmm/api.env"},
		"../../../deploy/wazuh/qdt-rmm-connector.service": {"User=qdt-rmm-connector", "SupplementaryGroups=wazuh", "LoadCredential=config.json:/etc/qdt-rmm-connector/config.json", "StateDirectory=qdt-rmm-connector"},
	} {
		body, err := os.ReadFile(unit)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range append(required, extra...) {
			if !strings.Contains(string(body), line) {
				t.Errorf("%s lacks %q", unit, strings.TrimSpace(line))
			}
		}
		// ProtectHome=yes hides /root: no unit may depend on it.
		if strings.Contains(string(body), "/root/") {
			t.Errorf("%s still references /root", unit)
		}
	}
}
