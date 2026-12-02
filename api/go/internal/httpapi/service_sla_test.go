package httpapi

import (
	"slices"
	"testing"
	"time"
)

func TestServiceSLAStateAndEscalationStages(t *testing.T) {
	created := time.Date(2030, 1, 1, 8, 0, 0, 0, time.UTC)
	at := func(minutes int) *time.Time { v := created.Add(time.Duration(minutes) * time.Minute); return &v }
	// 100 min response, 1000 min resolution.
	r := serviceRecord{Kind: "tickets", Status: "open", CreatedAt: created, ResponseDueAt: at(100), ResolutionDueAt: at(1000)}
	for _, tc := range []struct {
		now    int
		state  string
		target string
		stages []string
	}{
		{10, "ok", "response", []string{}},
		{81, "risk", "response", []string{"response_risk"}},
		{100, "breached", "response", []string{"response_breached"}},
		{850, "breached", "response", []string{"resolution_risk", "response_breached"}},
	} {
		got := serviceSLAFor(r, *at(tc.now))
		if got == nil || got.State != tc.state || got.Target != tc.target {
			t.Fatalf("minute %d: %+v", tc.now, got)
		}
		if stages := serviceSLAStages(r, nil, *at(tc.now)); !slices.Equal(stages, tc.stages) {
			t.Fatalf("minute %d stages: %v", tc.now, stages)
		}
	}
	// Sent stages are not repeated; a first response ends the response target.
	if stages := serviceSLAStages(r, []string{"response_breached"}, *at(1000)); !slices.Equal(stages, []string{"resolution_breached"}) {
		t.Fatalf("repeat: %v", stages)
	}
	r.FirstResponseAt = at(5)
	if got := serviceSLAFor(r, *at(150)); got.Target != "resolution" || got.State != "ok" {
		t.Fatalf("after response: %+v", got)
	}
	// Paused time is not part of the target: 30 min pause shifted the due date to 1030.
	r.ResolutionDueAt, r.SLAPausedSeconds = at(1030), 1800
	if got := serviceSLAFor(r, *at(829)); got.State != "ok" {
		t.Fatalf("pause shifted target: %+v", got)
	}
	r.Status, r.SLAPausedAt = "waiting", at(500)
	if got := serviceSLAFor(r, *at(2000)); got.State != "paused" || len(serviceSLAStages(r, nil, *at(2000))) != 0 {
		t.Fatalf("waiting: %+v", got)
	}
	r.Status, r.SLAPausedAt = "closed", nil
	if serviceSLAFor(r, *at(2000)) != nil || len(serviceSLAStages(r, nil, *at(2000))) != 0 {
		t.Fatal("closed ticket has SLA")
	}
	r.Status, r.ResponseDueAt, r.ResolutionDueAt = "open", nil, nil
	if serviceSLAFor(r, *at(2000)) != nil {
		t.Fatal("ticket without policy has SLA")
	}
}
