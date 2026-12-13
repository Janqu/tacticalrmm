package httpapi

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestSystemKeyName(t *testing.T) {
	for _, name := range []string{"qdt_backup_s3_secret_key", "qdt_backup_s3_access_key", "snmp_api_key_7", "wazuh_x"} {
		if !systemKeyName(name) {
			t.Fatalf("%s not a system key", name)
		}
	}
	for _, name := range []string{"", "matrix_bot", "my_qdt_key", "snmp_community"} {
		if systemKeyName(name) {
			t.Fatalf("%s treated as system key", name)
		}
	}
}

// System secrets in core_globalkvstore stay out of the generic keystore API and
// out of {{global.*}}; Matrix bot tokens stay manageable but write-only.
func TestKeyStoreHidesSystemSecretsPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.coreRoutes(f.app)
	for name, value := range map[string]string{"qdt_backup_s3_secret_key": "s3-secret", "snmp_api_key_11": "snmp-secret",
		"wazuh_manager": "wazuh-secret", "matrix_bot": "matrix-secret", "plain": "plain-value"} {
		f.exec(`INSERT INTO core_globalkvstore (name, value, created_time, modified_time) VALUES (?, ?, now(), now())`, name, value)
	}
	f.exec(`UPDATE alerts_matrixchannel SET token_key='matrix_bot'`)
	id := func(name string) string {
		var id int64
		if err := f.tx.Table("core_globalkvstore").Select("id").Where("name=?", name).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return strconv.FormatInt(id, 10)
	}

	body := f.call("GET", "/core/keystore/", "admin-key", "", 200)
	for _, secret := range []string{"s3-secret", "snmp-secret", "wazuh-secret", "matrix-secret", "qdt_backup_s3_secret_key"} {
		if strings.Contains(body, secret) {
			t.Fatalf("keystore list leaks %s: %s", secret, body)
		}
	}
	if !strings.Contains(body, "plain-value") || !strings.Contains(body, `"value":"`+keyStoreMaskedValue+`"`) {
		t.Fatal(body)
	}
	f.call("PUT", "/core/keystore/"+id("qdt_backup_s3_secret_key")+"/", "admin-key", `{"name":"qdt_backup_s3_secret_key","value":"x"}`, 404)
	f.call("DELETE", "/core/keystore/"+id("snmp_api_key_11")+"/", "admin-key", "", 404)
	f.call("POST", "/core/keystore/", "admin-key", `{"name":"qdt_backup_s3_endpoint","value":"https://evil.example"}`, 400)
	f.call("PUT", "/core/keystore/"+id("plain")+"/", "admin-key", `{"name":"wazuh_manager","value":"x"}`, 400)
	// Saving the form unchanged keeps the stored token.
	f.call("PUT", "/core/keystore/"+id("matrix_bot")+"/", "admin-key", `{"name":"matrix_bot","value":"`+keyStoreMaskedValue+`"}`, 200)
	if f.count("core_globalkvstore", "name='matrix_bot' AND value='matrix-secret'") != 1 {
		t.Fatal("masked value overwrote the token")
	}
	f.call("PUT", "/core/keystore/"+id("matrix_bot")+"/", "admin-key", `{"name":"matrix_bot","value":"rotated"}`, 200)
	if f.count("core_globalkvstore", "name='matrix_bot' AND value='rotated'") != 1 {
		t.Fatal("token not rotated")
	}

	resolve := newScriptValueResolver(f.tx, "agent", 21) // agent 21 is in site 11
	for name, want := range map[string]string{"plain": "plain-value", "snmp_api_key_11": "snmp-secret", "wazuh_manager": "wazuh-secret"} {
		if value, err := resolve("global." + name); err != nil || value != want {
			t.Fatalf("global.%s = %v, %v", name, value, err)
		}
	}
	for _, name := range []string{"qdt_backup_s3_secret_key", "matrix_bot"} {
		if _, err := resolve("global." + name); !errors.Is(err, ErrScriptValueMissing) {
			t.Fatalf("global.%s resolved: %v", name, err)
		}
	}
}
