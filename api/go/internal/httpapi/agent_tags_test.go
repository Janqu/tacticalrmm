package httpapi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestAgentTags(t *testing.T) {
	got, err := agentTags(json.RawMessage(`[" Server ","server","","Buchhaltung"]`))
	if err != nil || !reflect.DeepEqual(got, []string{"Server", "Buchhaltung"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := agentTags(json.RawMessage(`null`)); err != nil || len(got) != 0 {
		t.Fatalf("null: %q, %v", got, err)
	}
	for _, bad := range []string{`"x"`, `[1]`, `["` + strings.Repeat("a", 41) + `"]`, `["a\u0000b"]`} {
		if _, err := agentTags(json.RawMessage(bad)); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	many, _ := json.Marshal(strings.Split(strings.Repeat("t,", 30)+"x", ","))
	if _, err := agentTags(many); err != nil { // 30 duplicates of "t" plus "x" are two tags
		t.Fatal(err)
	}
	distinct := make([]string, 31)
	for i := range distinct {
		distinct[i] = fmt.Sprintf("t%d", i)
	}
	raw, _ := json.Marshal(distinct)
	if _, err := agentTags(raw); err == nil {
		t.Fatal("31 tags accepted")
	}
}
