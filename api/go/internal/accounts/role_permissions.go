package accounts

import (
	"reflect"
	"strings"
)

// permissionNames lists every can_* column of Role, in declaration order.
var permissionNames = func() []string {
	var names []string
	t := reflect.TypeOf(Role{})
	for i := 0; i < t.NumField(); i++ {
		for _, part := range strings.Split(t.Field(i).Tag.Get("gorm"), ";") {
			if name, ok := strings.CutPrefix(part, "column:"); ok && strings.HasPrefix(name, "can_") {
				names = append(names, name)
			}
		}
	}
	return names
}()

// PermissionNames returns every permission a role can grant.
func PermissionNames() []string { return append([]string(nil), permissionNames...) }

// WithinPermissions reports the first permission r grants that limit lacks.
// A superuser r is never within a non-superuser limit.
func (r *Role) WithinPermissions(limit *Role) (string, bool) {
	if limit != nil && limit.IsSuperuser {
		return "", true
	}
	if r.IsSuperuser {
		return "is_superuser", false
	}
	for _, name := range permissionNames {
		if r.Allows(name) && (limit == nil || !limit.Allows(name)) {
			return name, false
		}
	}
	return "", true
}

// Privileged reports whether the role grants more than read access: any
// manage/edit/run/execute permission, remote control, keystore or stored
// credentials. Only can_list_*, harmless can_view_* and read-only MCP are not.
func (r *Role) Privileged() bool {
	if r.IsSuperuser {
		return true
	}
	for _, name := range permissionNames {
		if r.Allows(name) && !readOnlyPermission(name) {
			return true
		}
	}
	return false
}

func readOnlyPermission(name string) bool {
	switch name {
	case "can_view_global_keystore", "can_view_device_credentials", "can_view_customer_private_notes":
		return false
	case "can_use_mcp":
		return true
	}
	return strings.HasPrefix(name, "can_list_") || strings.HasPrefix(name, "can_view_")
}
