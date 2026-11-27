package httpapi

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSNMPProvisionSecret(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		key, err := snmpProvisionKey()
		if err != nil {
			t.Fatal(err)
		}
		if len(key) != 32 || seen[key] || strings.Trim(key, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
			t.Fatal("invalid or repeated credential")
		}
		seen[key] = true
	}
	if _, err := ensureSNMPProvisionScript(nil, "freebsd", time.Now()); err == nil {
		t.Fatal("unsupported platform accepted")
	}
}

func TestSNMPProvisionIdentityPostgres(t *testing.T) {
	if os.Getenv("TRMM_SNMP_PROVISION_TEST") != "1" {
		t.Skip("isolated local PostgreSQL opt-in")
	}
	dsn := os.Getenv("TRMM_SNMP_PROVISION_TEST_POSTGRES")
	if dsn == "" {
		dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminPool, _ := admin.DB()
	defer adminPool.Close()
	schema := fmt.Sprintf("snmp_provision_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Exec(strings.ReplaceAll(string(sql), "public", schema)).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	db, err := gorm.Open(postgres.Open(dsn+"?search_path="+schema), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	for _, name := range []string{"023_mdm.sql", "030_usb_control.sql", "045_mcp_permissions.sql", "048_remote_permissions.sql", "052_account_security.sql"} {
		migration, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(string(migration)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Local only',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'One',1,false,'{}'),(2,'Two',1,false,'{}')`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	t.Run("create-repair-rotation", func(t *testing.T) {
		tx := db.Begin()
		defer tx.Rollback()
		exec := func(q string, args ...any) {
			t.Helper()
			if err := tx.Exec(q, args...).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := ensureSNMPProvisionIdentity(tx, 1, now); err != nil {
			t.Fatal(err)
		}
		var user accounts.User
		if err := tx.Where("username=?", "snmp-probe-1").Take(&user).Error; err != nil {
			t.Fatal(err)
		}
		if !user.BlockDashboardLogin || !user.IsActive || user.IsSuperuser || !strings.HasPrefix(user.Password, "!") || user.RoleID == nil {
			t.Fatal("service identity flags")
		}
		var role accounts.Role
		if err := tx.First(&role, *user.RoleID).Error; err != nil {
			t.Fatal(err)
		}
		assertMinimalSNMPRole(t, role)
		var key accounts.APIKey
		if err := tx.Where("name=?", "snmp-probe-1").Take(&key).Error; err != nil {
			t.Fatal(err)
		}
		oldKey := key.Key
		assertSNMPKVMatches(t, tx, 1, key.Key)
		exec("UPDATE accounts_role SET is_superuser=true,can_manage_scripts=true WHERE id=?", role.ID)
		exec("INSERT INTO accounts_role_can_view_clients(role_id,client_id) VALUES(?,1)", role.ID)
		exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,2)", role.ID)
		exec("UPDATE accounts_user SET is_superuser=true,is_staff=true,is_active=false WHERE id=?", user.ID)
		if err := ensureSNMPProvisionIdentity(tx, 1, now); err != nil {
			t.Fatal(err)
		}
		if err := tx.First(&role, role.ID).Error; err != nil {
			t.Fatal(err)
		}
		assertMinimalSNMPRole(t, role)
		var count int64
		tx.Table("accounts_role_can_view_clients").Where("role_id=?", role.ID).Count(&count)
		if count != 0 {
			t.Fatal("client scope retained")
		}
		var sites []int64
		if err := tx.Table("accounts_role_can_view_sites").Where("role_id=?", role.ID).Pluck("site_id", &sites).Error; err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(sites, []int64{1}) {
			t.Fatal("wrong site scope")
		}
		if err := tx.First(&key, key.ID).Error; err != nil {
			t.Fatal(err)
		}
		if key.Key != oldKey {
			t.Fatal("valid key was rotated")
		}
		exec("UPDATE accounts_apikey SET expiration=? WHERE id=?", now, key.ID)
		if err := ensureSNMPProvisionIdentity(tx, 1, now); err != nil {
			t.Fatal(err)
		}
		// Use a fresh struct: GORM does not reset an existing pointer for SQL NULL.
		var rotated accounts.APIKey
		if err := tx.First(&rotated, key.ID).Error; err != nil {
			t.Fatal(err)
		}
		if rotated.Key == oldKey || rotated.Expiration != nil || len(rotated.Key) != len(accounts.HashAPIKey("")) {
			t.Fatal("expired key not rotated")
		}
		assertSNMPKVMatches(t, tx, 1, rotated.Key)
		if err := ensureSNMPProvisionIdentity(tx, 2, now); err != nil {
			t.Fatal(err)
		}
		var second accounts.APIKey
		if err := tx.Where("name=?", "snmp-probe-2").Take(&second).Error; err != nil {
			t.Fatal(err)
		}
		if second.UserID == key.UserID || second.Key == rotated.Key {
			t.Fatal("site credentials shared")
		}
	})
	for _, mutation := range []string{
		"UPDATE accounts_user SET block_dashboard_login=false WHERE username='snmp-probe-1'",
		"UPDATE accounts_user SET password='usable-hash' WHERE username='snmp-probe-1'",
		"UPDATE accounts_user SET is_installer_user=true WHERE username='snmp-probe-1'",
		"UPDATE accounts_user SET role_id=NULL WHERE username='snmp-probe-1'",
		"UPDATE accounts_user SET role_id=(SELECT role_id FROM accounts_user WHERE username='snmp-probe-1') WHERE username='snmp-probe-2'",
		"UPDATE accounts_apikey SET user_id=(SELECT id FROM accounts_user WHERE username='snmp-probe-2') WHERE name='snmp-probe-1'",
		"INSERT INTO core_globalkvstore(name,value) VALUES('snmp_api_key_1','duplicate-local-only')",
	} {
		t.Run("reject-collision", func(t *testing.T) {
			tx := db.Begin()
			defer tx.Rollback()
			if err := ensureSNMPProvisionIdentity(tx, 1, now); err != nil {
				t.Fatal(err)
			}
			if err := ensureSNMPProvisionIdentity(tx, 2, now); err != nil {
				t.Fatal(err)
			}
			if err := tx.Exec(mutation).Error; err != nil {
				t.Fatal(err)
			}
			if err := ensureSNMPProvisionIdentity(tx, 1, now); !errors.Is(err, errSNMPProvisionIdentityConflict) {
				t.Fatalf("expected generic collision; got %T", err)
			}
		})
	}
	t.Run("script-refresh", func(t *testing.T) {
		tx := db.Begin()
		defer tx.Rollback()
		id, err := ensureSNMPProvisionScript(tx, "linux", now)
		if err != nil {
			t.Fatal(err)
		}
		later := now.Add(time.Minute)
		same, err := ensureSNMPProvisionScript(tx, "linux", later)
		if err != nil || same != id {
			t.Fatal("script duplicated")
		}
		var modified time.Time
		if err := tx.Table("scripts_script").Where("id=?", id).Pluck("modified_time", &modified).Error; err != nil {
			t.Fatal(err)
		}
		if !modified.Equal(now) {
			t.Fatal("unchanged script touched")
		}
		if err := tx.Exec("UPDATE scripts_script SET script_body='stale',shell='sh',default_timeout=1 WHERE id=?", id).Error; err != nil {
			t.Fatal(err)
		}
		same, err = ensureSNMPProvisionScript(tx, "linux", later)
		if err != nil || same != id {
			t.Fatal("script refresh failed")
		}
		var script struct {
			ScriptBody, Shell string
			DefaultTimeout    int
			ModifiedTime      time.Time
		}
		if err := tx.Table("scripts_script").Where("id=?", id).Take(&script).Error; err != nil {
			t.Fatal(err)
		}
		if script.ScriptBody != snmpProvisionUnix || script.Shell != "shell" || script.DefaultTimeout != 300 || !script.ModifiedTime.Equal(later) {
			t.Fatal("script drift remained")
		}
	})
	t.Run("rollback", func(t *testing.T) {
		sentinel := errors.New("test rollback")
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := ensureSNMPProvisionIdentity(tx, 1, now); err != nil {
				return err
			}
			if _, err := ensureSNMPProvisionScript(tx, "linux", now); err != nil {
				return err
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatal(err)
		}
		for _, table := range []string{"accounts_role", "accounts_user", "accounts_apikey", "core_globalkvstore", "scripts_script"} {
			var count int64
			if err := db.Table(table).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatalf("%s partial commit", table)
			}
		}
	})
	t.Run("concurrent-sites-single-script", func(t *testing.T) {
		var wait sync.WaitGroup
		failures := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wait.Add(1)
			go func(siteID int64) {
				defer wait.Done()
				failures <- db.Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec("SELECT id FROM clients_site WHERE id=? FOR UPDATE", siteID).Error; err != nil {
						return err
					}
					if err := ensureSNMPProvisionIdentity(tx, siteID, now); err != nil {
						return err
					}
					_, err := ensureSNMPProvisionScript(tx, "linux", now)
					return err
				})
			}(int64(i%2 + 1))
		}
		wait.Wait()
		close(failures)
		for err := range failures {
			if err != nil {
				t.Fatal(err)
			}
		}
		for table, want := range map[string]int64{"accounts_user": 2, "accounts_role": 2, "accounts_apikey": 2, "core_globalkvstore": 2, "scripts_script": 1} {
			var count int64
			if err := db.Table(table).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if count != want {
				t.Fatalf("%s: got %d want %d", table, count, want)
			}
		}
	})
}

func assertMinimalSNMPRole(t *testing.T, role accounts.Role) {
	t.Helper()
	value := reflect.ValueOf(role)
	kind := value.Type()
	for i := 0; i < value.NumField(); i++ {
		if value.Field(i).Kind() == reflect.Bool && value.Field(i).Bool() != (kind.Field(i).Name == "CanListSites") {
			t.Fatalf("unexpected permission %s", kind.Field(i).Name)
		}
	}
}
func assertSNMPKVMatches(t *testing.T, tx *gorm.DB, siteID int64, key string) {
	t.Helper()
	var value string
	if err := tx.Table("core_globalkvstore").Where("name=?", fmt.Sprintf("snmp_api_key_%d", siteID)).Pluck("value", &value).Error; err != nil {
		t.Fatal(err)
	}
	if accounts.HashAPIKey(value) != key {
		t.Fatal("site keystore credential differs")
	}
}
