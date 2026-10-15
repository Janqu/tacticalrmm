package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Extends the rollback-only PostgreSQL test with an actual local HTTP transport.
func testMDMAndroidLifecycle(t *testing.T, db *gorm.DB, s *Server, call func(string, string, string, string, int) []byte) {
	t.Helper()
	const enterprise = "enterprises/customerA"
	const policy = enterprise + "/policies/company"
	const tokenName = enterprise + "/enrollmentTokens/token1"
	deviceName := enterprise + "/devices/device1"
	connection := `{"client_id":1,"enterprise_name":"` + enterprise + `","policy_name":"` + policy + `"}`
	call("POST", "/mdm/android/connections/", connection, "admin", 503)
	var mu sync.Mutex
	mode, nonce := "pending", ""
	posts, requests, deletes := 0, 0, 0
	expiry := time.Now().Add(time.Hour)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer mock-bearer" {
			t.Error("missing bearer")
		}
		switch {
		case r.Method == "DELETE":
			deletes++
			if r.URL.Path != "/"+tokenName {
				t.Error("attempted device deletion")
			}
			switch mode {
			case "delete-failure":
				w.WriteHeader(500)
			case "delete-accepted":
				w.WriteHeader(202)
			case "delete-missing":
				w.WriteHeader(404)
			}
			fmt.Fprint(w, `{}`)
			return
		case r.Method == "POST" && r.URL.Path == "/"+enterprise+"/enrollmentTokens":
			posts++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			if payload["duration"] != "3600s" || payload["oneTimeOnly"] != true || payload["policyName"] != policy || payload["allowPersonalUsage"] != "PERSONAL_USAGE_DISALLOWED" {
				t.Error("unsafe enrollment payload")
			}
			nonce, _ = payload["additionalData"].(string)
			if nonce == "" {
				t.Error("missing device binding")
			}
			if mode == "403" || mode == "500" {
				if mode == "403" {
					w.WriteHeader(403)
				} else {
					w.WriteHeader(500)
				}
				fmt.Fprint(w, `{"error":"PRIVATE-PROVIDER-ERROR"}`)
				return
			}
			json.NewEncoder(w).Encode(androidToken{Name: tokenName, QRCode: `{"mock":"SECRET-QR"}`, AdditionalData: nonce, PolicyName: policy, OneTimeOnly: true, AllowPersonalUsage: "PERSONAL_USAGE_DISALLOWED", Expiration: expiry})
		case r.URL.Path == "/"+tokenName:
			// The documented GET projection omits additionalData/policy/oneTimeOnly.
			json.NewEncoder(w).Encode(map[string]any{"name": tokenName, "qrCode": `{"mock":"SECRET-QR"}`, "allowPersonalUsage": "PERSONAL_USAGE_DISALLOWED", "expirationTimestamp": expiry})
		case r.URL.Path == "/"+enterprise+"/devices" || r.URL.Path == "/"+deviceName:
			device := androidDevice{Name: deviceName, EnrollmentTokenData: nonce, EnrollmentTokenName: tokenName, Ownership: "COMPANY_OWNED", ManagementMode: "DEVICE_OWNER", State: "ACTIVE", AppliedState: "ACTIVE", AppliedPolicyName: policy}
			device.HardwareInfo.SerialNumber, device.HardwareInfo.Model = "serial-A", "Test phone"
			device.SoftwareInfo.AndroidVersion = "16"
			if mode == "wrong-nonce" {
				device.EnrollmentTokenData = "different"
			}
			if mode == "wrong-owner" {
				device.Ownership = "PERSONALLY_OWNED"
			}
			if mode == "wrong-serial" {
				device.HardwareInfo.SerialNumber = "different"
			}
			if mode == "wrong-enterprise" {
				device.Name = "enterprises/customerB/devices/stolen"
			}
			if r.URL.Path == "/"+deviceName {
				json.NewEncoder(w).Encode(device)
				return
			}
			if mode == "pending" {
				fmt.Fprint(w, `{"devices":[]}`)
				return
			}
			if mode == "duplicate" {
				json.NewEncoder(w).Encode(map[string]any{"devices": []androidDevice{device, device}})
				return
			}
			if r.URL.Query().Get("pageToken") == "" {
				fmt.Fprint(w, `{"devices":[],"nextPageToken":"second"}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"devices": []androidDevice{device}})
		default:
			json.NewEncoder(w).Encode(map[string]string{"name": strings.TrimPrefix(r.URL.Path, "/")})
		}
	}))
	defer server.Close()
	s.Android = &AndroidClient{account: &googleServiceAccount{client: server.Client(), accessToken: "mock-bearer", expires: time.Now().Add(time.Hour)}, baseURL: server.URL + "/"}
	setMode := func(value string) { mu.Lock(); mode = value; mu.Unlock() }
	call("POST", "/mdm/android/connections/", connection, "", 403)
	call("POST", "/mdm/android/connections/", strings.Replace(connection, policy, "enterprises/other/policies/company", 1), "admin", 400)
	call("POST", "/mdm/android/connections/", connection, "admin", 201)
	call("POST", "/mdm/android/connections/", strings.Replace(connection, `"client_id":1`, `"client_id":2`, 1), "admin", 409)
	var row MDMDevice
	create := func(site int) string {
		t.Helper()
		data := call("POST", "/mdm/devices/", fmt.Sprintf(`{"site_id":%d,"name":"Android pilot","platform":"android","serial_number":"serial-A"}`, site), "admin", 201)
		if err := json.Unmarshal(data, &row); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/mdm/devices/%d/", row.ID)
	}
	path := create(2)
	beforeRequests := requests
	call("POST", path+"enroll/", `{"version":1}`, "", 404)
	call("POST", path+"sync/", "", "", 404)
	call("POST", path+"revoke-enrollment/", `{"version":1}`, "", 404)
	if requests != beforeRequests {
		t.Fatal("foreign device triggered provider request")
	}
	path = create(1)
	call("POST", path+"enroll/", `{"version":1}`, "reader", 403)
	data := call("POST", path+"enroll/", `{"version":1}`, "", 200)
	if !strings.Contains(string(data), "SECRET-QR") {
		t.Fatal("missing QR")
	}
	call("POST", path+"enroll/", `{"version":1}`, "", 409)
	call("POST", path+"enroll/", `{"version":2}`, "", 200)
	mu.Lock()
	expiry = time.Now().Add(-time.Minute)
	mu.Unlock()
	call("POST", path+"enroll/", `{"version":2}`, "", 409)
	if posts != 1 {
		t.Fatal("duplicate token creation", posts)
	}
	if data := call("POST", path+"sync/", "", "", 200); !strings.Contains(string(data), `"registered":false`) {
		t.Fatal(string(data))
	}
	for _, check := range []struct {
		mode   string
		status int
	}{{"wrong-owner", 409}, {"wrong-serial", 409}, {"wrong-enterprise", 409}, {"duplicate", 502}} {
		setMode(check.mode)
		call("POST", path+"sync/", "", "", check.status)
	}
	setMode("ok")
	call("POST", path+"sync/", "", "", 200)
	if err := db.First(&row, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.State != "managed" || row.Version != 3 || row.AndroidDeviceName != deviceName || row.ReportedSerial != "serial-A" || row.OSVersion != "16" {
		t.Fatalf("wrong projection: %+v", row)
	}
	call("DELETE", path+"?version=3", "", "", 409)
	call("PUT", path, `{"site_id":1,"name":"changed","platform":"android","version":3}`, "", 409)
	call("POST", path+"enroll/", `{"version":3}`, "", 409)
	call("POST", path+"revoke-enrollment/", `{"version":3}`, "", 409)
	setMode("wrong-nonce")
	call("POST", path+"sync/", "", "", 409)
	for _, endpoint := range []string{"/mdm/devices/", "/mdm/events/"} {
		data := string(call("GET", endpoint, "", "reader", 200))
		if strings.Contains(data, nonce) || strings.Contains(data, "SECRET-QR") || strings.Contains(data, tokenName) {
			t.Fatal("enrollment credential leaked")
		}
	}
	for _, failure := range []string{"403", "500"} {
		setMode(failure)
		path = create(1)
		data := call("POST", path+"enroll/", `{"version":1}`, "", 502)
		if strings.Contains(string(data), "PRIVATE-PROVIDER") {
			t.Fatal("provider error leaked")
		}
		if err := db.First(&row, row.ID).Error; err != nil {
			t.Fatal(err)
		}
		if failure == "403" {
			if row.State != "planned" || row.EnrollmentNonce != "" {
				t.Fatal("rejection did not release reservation")
			}
		} else {
			if row.State != "enrolling" {
				t.Fatal("unknown creation outcome released reservation")
			}
			call("POST", path+"revoke-enrollment/", `{"version":2}`, "", 409)
			count := posts
			call("POST", path+"enroll/", `{"version":2}`, "", 409)
			if posts != count {
				t.Fatal("uncertain token recreated")
			}
		}
	}
	setMode("pending")
	mu.Lock()
	expiry = time.Now().Add(time.Hour)
	deviceName = enterprise + "/devices/device2"
	mu.Unlock()
	path = create(1)
	call("POST", path+"revoke-enrollment/", `{"version":1}`, "", 409)
	call("POST", path+"enroll/", `{"version":1}`, "", 200)
	call("POST", path+"revoke-enrollment/", `{"version":2}`, "reader", 403)
	call("POST", path+"revoke-enrollment/", `{"version":1}`, "", 409)
	call("POST", path+"revoke-enrollment/", `{"version":2,"force":true}`, "", 400)
	if deletes != 0 {
		t.Fatal("invalid request reached Google")
	}
	setMode("delete-accepted")
	call("POST", path+"revoke-enrollment/", `{"version":2}`, "", 502)
	if err := db.First(&row, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.EnrollmentRevokeRequestedAt == nil || row.EnrollmentRevokedAt != nil || row.Version != 3 {
		t.Fatal("accepted != completed")
	}
	call("POST", path+"enroll/", `{"version":3}`, "", 409)
	setMode("delete-failure")
	call("POST", path+"revoke-enrollment/", `{"version":3}`, "", 502)
	setMode("pending")
	if err := db.Exec("ALTER TABLE qdt_mdm_event ADD CONSTRAINT reject_revoke_audit CHECK (action <> 'token_revoked') NOT VALID").Error; err != nil {
		t.Fatal(err)
	}
	call("POST", path+"revoke-enrollment/", `{"version":3}`, "", 500)
	if err := db.Exec("ALTER TABLE qdt_mdm_event DROP CONSTRAINT reject_revoke_audit").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&row, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.EnrollmentRevokedAt != nil || row.Version != 3 {
		t.Fatal("audit failure committed confirmation")
	}
	setMode("delete-missing")
	call("POST", path+"revoke-enrollment/", `{"version":3}`, "", 200)
	if err := db.First(&row, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.State != "enrolling" || row.EnrollmentRevokedAt == nil || row.EnrollmentNonce == "" || row.EnrollmentName != tokenName || row.Version != 4 {
		t.Fatal("revocation lost device binding")
	}
	call("POST", path+"revoke-enrollment/", `{"version":4}`, "", 200)
	if deletes != 4 {
		t.Fatal("revocation was retried automatically or repeated after confirmation", deletes)
	}
	call("POST", path+"enroll/", `{"version":4}`, "", 409)
	call("DELETE", path+"?version=4", "", "", 409)
	setMode("ok") // A provisioning attempt begun before revocation can still report.
	call("POST", path+"sync/", "", "", 200)
	if err := db.First(&row, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.State != "managed" || row.EnrollmentRevokedAt == nil {
		t.Fatal("late device report was lost")
	}
	var auditCount int64
	if err := db.Table("qdt_mdm_event").Where("device_id = ? AND action IN ('revoke_requested','token_revoked')", row.ID).Count(&auditCount).Error; err != nil || auditCount != 2 {
		t.Fatal("revocation audit not idempotent", auditCount, err)
	}

}
