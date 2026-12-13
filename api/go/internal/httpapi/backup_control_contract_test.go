package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Sample answers of the RMM bridge routes the ERP reads, built from the handler types. The
// ERP keeps copies as contract fixtures; QDT_UPDATE_CONTRACT=1 rewrites them here.
func TestBackupControlContractSamples(t *testing.T) {
	const profile, plan = "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11", "1c2d3e4f-0000-4000-8000-000000000001"
	at := func(hour int) time.Time { return time.Date(2026, 12, 13, hour, 0, 0, 0, time.UTC) }
	finished := at(3)
	snapshot := backupControlProfile{ID: profile, Name: "Server [Plan 1c2d3e4f]", AgentID: "AGENT-SRV", RepoID: "repo-1", Paths: []string{"C:/Daten"}, StorageMode: "online", CreatedAt: at(1)}
	runs := []backupControlRun{
		{ID: 42, ProfileID: profile, AgentID: "AGENT-SRV", RepoID: "repo-1", Status: "verified", CreatedAt: at(4), FinishedAt: &finished, Trigger: "policy", ProfileSnapshot: snapshot,
			Task: &backupControlRecoveryTask{Kind: "verify", SourceRunID: 41, SourceAgentID: "AGENT-SRV", SourceLocation: "online", Paths: []string{}}},
		{ID: 41, ProfileID: profile, AgentID: "AGENT-SRV", RepoID: "repo-1", Status: "uploaded", CreatedAt: at(2), FinishedAt: &finished, BytesUploaded: 52428800, Trigger: "schedule",
			Progress: &backupControlProgress{Phase: "done", BytesProcessed: 1073741824, BytesEstimated: 1073741824, Files: 1200}, ProfileSnapshot: snapshot},
		{ID: 40, ProfileID: profile, AgentID: "AGENT-SRV", RepoID: "repo-1", Status: "failed", CreatedAt: at(1), FinishedAt: &finished, Trigger: "manual", StartedBy: "admin", ProfileSnapshot: snapshot},
	}
	samples := map[string]any{
		"fleet": []backupControlFleetSite{{SiteID: 11, CanManage: true, State: "ok", Profiles: []backupControlProfile{snapshot}, Runs: runs,
			Alerts: []backupControlAlert{{Kind: "verify_overdue", ProfileID: profile, ProfileName: snapshot.Name, AgentID: "AGENT-SRV", Since: at(0)}}},
			{SiteID: 12, State: "error", Profiles: []backupControlProfile{}, Runs: []backupControlRun{}, Alerts: []backupControlAlert{}}},
		"runs": runs,
		"plans": []backupControlPlan{{ID: plan, Name: "Server täglich", Version: 3, CanManage: true,
			Settings: backupControlPlanSettings{SourceKind: "files", Paths: []string{"C:/Daten"}, Excludes: []string{}, VSSMode: "auto", StorageMode: "online", Enabled: true,
				Schedule: backupPlanSchedule{Calendar: &backupControlCalendar{Kind: "daily", Time: "02:00", Timezone: "Europe/Berlin"}}, Retention: backupPlanRetention{Mode: "days", Days: 30}},
			Members: []backupControlPlanMember{{SiteID: 11, AgentID: "AGENT-SRV", ProfileID: ptr(profile), KeyReady: true, AppliedVersion: 3, LastState: "done", Hostname: "SRV01", Plat: "windows", Client: "Muster GmbH", Site: "Zentrale"}}}},
		"plan_member": backupControlPlanMember{SiteID: 11, AgentID: "AGENT-PC", ProfileID: ptr("5d0c8a9b-1111-4c55-9a7e-2f8f8f1d0a22"), AppliedVersion: 3, LastState: "done", Hostname: "PC07", Plat: "windows", Client: "Muster GmbH", Site: "Zentrale"},
		"recovery_status": backupControlRecoveryStatus{ProfileID: profile, LastBackup: &backupControlEvidence{RunID: 41, Status: "uploaded", FinishedAt: finished},
			LastVerified: &backupControlEvidence{RunID: 42, SourceRunID: 41, Status: "verified", FinishedAt: finished}, LatestBackupVerified: true},
	}
	for name, sample := range samples {
		raw, err := json.MarshalIndent(sample, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, '\n')
		path := filepath.Join("testdata", "backup_control_contract", name+".json")
		if os.Getenv("QDT_UPDATE_CONTRACT") == "1" {
			if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, want) {
			t.Errorf("%s changed: the ERP reads this shape (api/Erp.Api.Tests/Fixtures/RmmBackupControl); update both with QDT_UPDATE_CONTRACT=1", name)
		}
	}
}
