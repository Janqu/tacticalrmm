package mesh

import "testing"

func TestRestrictedRemoteRolesCannotUseMesh(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name             string
		input, clipboard *bool
		want             bool
	}{
		{"legacy", nil, nil, true}, {"explicit", &yes, &yes, true}, {"view only", &no, &yes, false}, {"no clipboard", &yes, &no, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := user{CanUseMesh: true, CanRemoteInput: tc.input, CanRemoteClipboard: tc.clipboard}
			if got := permitted(u, agent{}, snapshot{}); got != tc.want {
				t.Fatalf("allowed=%v want=%v", got, tc.want)
			}
		})
	}
	if !permitted(user{IsSuperuser: true, CanRemoteInput: &no, CanRemoteClipboard: &no}, agent{}, snapshot{}) {
		t.Fatal("superuser bypass changed")
	}
	if permitted(user{}, agent{}, snapshot{}) {
		t.Fatal("missing mesh permission accepted")
	}
}
