package httpapi

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errSNMPProvisionIdentityConflict = errors.New("Reserved SNMP provisioning identity is in use")

func snmpProvisionKey() (string, error) {
	var secret [20]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret[:]), nil
}

// The caller holds the site's row lock and owns the transaction. Nothing here
// commits independently or returns the probe's credential to an HTTP response.
func ensureSNMPProvisionIdentity(tx *gorm.DB, siteID int64, now time.Time) error {
	name := fmt.Sprintf("snmp-probe-%d", siteID)
	var role accounts.Role
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("name=?", name).Take(&role).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		role = accounts.Role{Name: name, CanListSites: true, CreatedTime: &now, ModifiedTime: &now}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
	}
	var user accounts.User
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("username=?", name).Take(&user).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	exists := err == nil
	if exists && (!user.BlockDashboardLogin || !strings.HasPrefix(user.Password, "!") || user.AgentID != nil || user.IsInstallerUser || user.RoleID == nil || *user.RoleID != role.ID) {
		return errSNMPProvisionIdentityConflict
	}
	var otherUsers int64
	if err := tx.Table("accounts_user").Where("role_id=? AND id<>?", role.ID, user.ID).Count(&otherUsers).Error; err != nil {
		return err
	}
	if otherUsers != 0 {
		return errSNMPProvisionIdentityConflict
	}
	var key accounts.APIKey
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("name=?", name).Take(&key).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && (!exists || key.UserID != user.ID) {
		return errSNMPProvisionIdentityConflict
	}

	// A zero-value Role resets every permission, retaining only site listing.
	minimal := accounts.Role{ID: role.ID, Name: name, CanListSites: true, CreatedTime: role.CreatedTime, CreatedBy: role.CreatedBy, ModifiedTime: &now, ModifiedBy: role.ModifiedBy}
	if err := tx.Model(&accounts.Role{}).Where("id=?", role.ID).Select("*").Omit("id").Updates(&minimal).Error; err != nil {
		return err
	}
	if err := setRoleRelations(tx, role.ID, []int64{}, []int64{siteID}); err != nil {
		return err
	}
	password := "!" + rand.Text()
	if !exists {
		values := map[string]any{
			"username": name, "password": password, "email": "", "first_name": "", "last_name": "",
			"is_active": true, "is_staff": false, "is_superuser": false, "date_joined": now,
			"created_time": now, "modified_time": now, "role_id": role.ID,
			"block_dashboard_login": true, "dark_mode": true, "show_community_scripts": true,
			"agent_dblclick_action": "editagent", "default_agent_tbl_tab": "mixed", "agents_per_page": 50,
			"client_tree_sort": "alphafail", "client_tree_splitter": 11, "loading_bar_color": "red",
			"dash_info_color": "info", "dash_positive_color": "positive", "dash_negative_color": "negative",
			"dash_warning_color": "warning", "clear_search_when_switching": true, "is_installer_user": false,
		}
		if err := tx.Table("accounts_user").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
			return err
		}
		user.ID = int64(checkResultInt(values["id"]))
	} else {
		if err := tx.Table("accounts_user").Where("id=?", user.ID).Updates(map[string]any{"role_id": role.ID, "is_active": true, "is_staff": false, "is_superuser": false, "block_dashboard_login": true, "password": password, "modified_time": now}).Error; err != nil {
			return err
		}
	}
	kvName := fmt.Sprintf("snmp_api_key_%d", siteID)
	var stores []struct {
		ID    int64
		Value string
	}
	if err := tx.Table("core_globalkvstore").Select("id,value").Clauses(clause.Locking{Strength: "UPDATE"}).Where("name=?", kvName).Find(&stores).Error; err != nil {
		return err
	}
	if len(stores) > 1 {
		return errSNMPProvisionIdentityConflict
	}
	secret := ""
	if len(stores) == 1 {
		secret = stores[0].Value
	}
	if key.ID == 0 || secret == "" || accounts.HashAPIKey(secret) != key.Key || (key.Expiration != nil && !key.Expiration.After(now)) {
		secret, err = snmpProvisionKey()
		if err != nil {
			return err
		}
		if key.ID == 0 {
			key = accounts.APIKey{Name: name, Key: accounts.HashAPIKey(secret), UserID: user.ID, CreatedTime: &now, ModifiedTime: &now}
			if err := tx.Create(&key).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&accounts.APIKey{}).Where("id=?", key.ID).Updates(map[string]any{"key": accounts.HashAPIKey(secret), "expiration": nil}).Error; err != nil {
			return err
		}
	}
	// The launcher needs the original secret; the authentication table holds only its hash.
	if len(stores) == 0 {
		return tx.Table("core_globalkvstore").Create(map[string]any{"name": kvName, "value": secret, "created_time": now, "modified_time": now}).Error
	}
	return tx.Table("core_globalkvstore").Where("id=?", stores[0].ID).Updates(map[string]any{"value": secret, "modified_time": now}).Error
}

func ensureSNMPProvisionScript(tx *gorm.DB, platform string, now time.Time) (int64, error) {
	name, shell, body, ok := snmpProbeLauncher(platform)
	if !ok || !snmpProbeScriptCurrent(body, shell) {
		return 0, errors.New("SNMP probe payload does not match the shipped version")
	}
	// Platform launchers have no unique name/category constraint. Site locks alone
	// would let simultaneous first-time provisioning create duplicate scripts.
	if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(0x534e4d5053435250)).Error; err != nil {
		return 0, err
	}
	var script struct {
		ID                int64
		ScriptBody, Shell string
	}
	if err := tx.Table("scripts_script").Select("id,script_body,shell").Clauses(clause.Locking{Strength: "UPDATE"}).Where("name=? AND category=?", name, "QDT").Order("id").Limit(1).Find(&script).Error; err != nil {
		return 0, err
	}
	if script.ID != 0 {
		if script.ScriptBody != body || script.Shell != shell {
			if err := tx.Table("scripts_script").Where("id=?", script.ID).Updates(map[string]any{"script_body": body, "shell": shell, "default_timeout": 300, "modified_time": now}).Error; err != nil {
				return 0, err
			}
		}
		return script.ID, nil
	}
	values := map[string]any{
		"name": name, "category": "QDT", "shell": shell, "script_body": body, "default_timeout": 300,
		"description": "Launches the native qdt-snmp-probe binary for this site. Managed by qdt_snmp provisioning - edits are overwritten.",
		"script_type": "userdefined", "args": gorm.Expr("ARRAY[]::text[]"), "env_vars": gorm.Expr("ARRAY[]::text[]"), "supported_platforms": gorm.Expr("ARRAY[]::varchar[]"),
		"favorite": false, "hidden": false, "run_as_user": false, "code_base64": "", "created_time": now, "modified_time": now,
	}
	if err := tx.Table("scripts_script").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
		return 0, err
	}
	return int64(checkResultInt(values["id"])), nil
}
