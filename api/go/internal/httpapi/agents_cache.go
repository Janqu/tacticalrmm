package httpapi

import (
	"context"
	"encoding/binary"
	"errors"

	"gorm.io/gorm"
)

// Django's Redis cache key prefix for calculate_agent_checks pickles. Still used
// by CacheDBFields when a hybrid installation wants pickle writers.
const agentChecksKeyPrefix = ":1:agent_checks_data_"

// agentChecks reads live Go-owned summaries; it no longer depends on Django pickle caches.
func (s *Server) agentChecks(ctx context.Context, ids []int64) (map[int64]map[string]any, error) {
	return agentCheckSummaries(s.DB.WithContext(ctx), ids)
}

func agentCheckSummaries(db *gorm.DB, ids []int64) (map[int64]map[string]any, error) {
	out := make(map[int64]map[string]any, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	contexts, err := batchAgentPolicies(db, ids)
	if err != nil {
		return nil, err
	}
	policyIDs := []int64{}
	seenPolicies := map[int64]bool{}
	for _, context := range contexts {
		for _, policy := range context.Policies {
			if !seenPolicies[policy.ID] {
				seenPolicies[policy.ID] = true
				policyIDs = append(policyIDs, policy.ID)
			}
		}
	}
	query := db.Table("checks_check ch").Joins("LEFT JOIN scripts_script sc ON sc.id=ch.script_id").Where("ch.agent_id IN ?", ids)
	if len(policyIDs) > 0 {
		query = query.Or("ch.policy_id IN ?", policyIDs)
	}
	type checkRow struct {
		Definition    inheritedCheck `gorm:"embedded"`
		AlertSeverity string
	}
	checks := []checkRow{}
	if err := query.Select(`ch.id,ch.agent_id,ch.policy_id,ch.check_type,ch.disk,ch.ip,ch.svc_name,ch.script_id,ch.log_name,ch.event_id,
 ch.alert_severity,to_jsonb(sc.supported_platforms) AS platforms`).Order("ch.id").Find(&checks).Error; err != nil {
		return nil, err
	}
	byID := map[int64]checkRow{}
	direct := map[int64][]inheritedCheck{}
	byPolicy := map[int64][]inheritedCheck{}
	for _, check := range checks {
		definition := check.Definition
		byID[definition.ID] = check
		if definition.Agent != nil {
			direct[*definition.Agent] = append(direct[*definition.Agent], definition)
		}
		if definition.Policy != nil {
			byPolicy[*definition.Policy] = append(byPolicy[*definition.Policy], definition)
		}
	}
	type resultRow struct {
		AgentID, AssignedCheckID int64
		Status, AlertSeverity    string
	}
	results := []resultRow{}
	if len(checks) > 0 {
		selectedChecks := query.Session(&gorm.Session{}).Select("ch.id")
		if err := db.Table("checks_checkresult").Select("agent_id,assigned_check_id,status,alert_severity").Where("agent_id IN ? AND assigned_check_id IN (?)", ids, selectedChecks).Order("id").Find(&results).Error; err != nil {
			return nil, err
		}
	}
	byResult := map[[2]int64]resultRow{}
	for _, result := range results {
		key := [2]int64{result.AgentID, result.AssignedCheckID}
		if _, exists := byResult[key]; !exists {
			byResult[key] = result
		}
	}
	for _, context := range contexts {
		effective, overridden, err := selectInheritedChecks(direct[context.ID], byPolicy, context.Policies, context.Platform)
		if err != nil {
			return nil, err
		}
		excluded := map[int64]bool{}
		for _, id := range overridden {
			excluded[id] = true
		}
		for _, check := range direct[context.ID] {
			if !excluded[check.ID] {
				effective = append(effective, check.ID)
			}
		}
		summary := map[string]any{"total": len(effective), "passing": 0, "failing": 0, "warning": 0, "info": 0, "has_failing_checks": false}
		for _, id := range effective {
			result, exists := byResult[[2]int64{context.ID, id}]
			key := ""
			if !exists || result.Status == "passing" {
				key = "passing"
			} else if result.Status == "failing" {
				check := byID[id]
				severity := check.AlertSeverity
				switch check.Definition.Type {
				case "memory", "cpuload", "diskspace", "script":
					severity = result.AlertSeverity
				}
				switch severity {
				case "error":
					key = "failing"
				case "warning", "info":
					key = severity
				}
			}
			if key != "" {
				summary[key] = summary[key].(int) + 1
			}
		}
		summary["has_failing_checks"] = summary["failing"].(int) > 0 || summary["warning"].(int) > 0
		out[context.ID] = summary
	}
	for _, id := range ids {
		if _, ok := out[id]; !ok {
			out[id] = map[string]any{
				"total": 0, "passing": 0, "failing": 0,
				"warning": 0, "info": 0, "has_failing_checks": false,
			}
		}
	}
	return out, nil
}

// batchAgentPolicies preserves resolveAgentPolicies order, exclusions and duplicate
// removal in one query instead of three queries per agent.
func batchAgentPolicies(db *gorm.DB, ids []int64) ([]agentPolicyContext, error) {
	rows := []struct {
		ID                int64
		AgentID, Platform string
		CoreID            *int64
		PolicyID          *int64
		Enforced          bool
	}{}
	err := db.Raw(`SELECT a.id,a.agent_id,a.plat AS platform,cs.id AS core_id,p.id AS policy_id,COALESCE(p.enforced,false) AS enforced
 FROM agents_agent a JOIN clients_site s ON s.id=a.site_id JOIN clients_client c ON c.id=s.client_id
 LEFT JOIN (SELECT id,server_policy_id,workstation_policy_id FROM core_coresettings ORDER BY id LIMIT 1) cs ON true
 LEFT JOIN LATERAL (SELECT policy.*,candidate.priority FROM (VALUES
 (1,a.policy_id,false),
 (2,CASE a.monitoring_type WHEN 'server' THEN s.server_policy_id WHEN 'workstation' THEN s.workstation_policy_id END,a.block_policy_inheritance),
 (3,CASE a.monitoring_type WHEN 'server' THEN c.server_policy_id WHEN 'workstation' THEN c.workstation_policy_id END,a.block_policy_inheritance OR s.block_policy_inheritance),
 (4,CASE a.monitoring_type WHEN 'server' THEN cs.server_policy_id WHEN 'workstation' THEN cs.workstation_policy_id END,a.block_policy_inheritance OR s.block_policy_inheritance OR c.block_policy_inheritance)
 ) candidate(priority,id,blocked) JOIN automation_policy policy ON policy.id=candidate.id
 WHERE NOT candidate.blocked AND policy.active
 AND NOT EXISTS(SELECT 1 FROM automation_policy_excluded_agents e WHERE e.policy_id=policy.id AND e.agent_id=a.id)
 AND NOT EXISTS(SELECT 1 FROM automation_policy_excluded_sites e WHERE e.policy_id=policy.id AND e.site_id=s.id)
 AND NOT EXISTS(SELECT 1 FROM automation_policy_excluded_clients e WHERE e.policy_id=policy.id AND e.client_id=c.id)
 ORDER BY candidate.priority) p ON true
 WHERE a.id IN ? ORDER BY a.id,p.priority`, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := []agentPolicyContext{}
	positions := map[int64]int{}
	seen := map[[2]int64]bool{}
	for _, row := range rows {
		if row.CoreID == nil {
			return nil, errors.New("CoreSettings not found")
		}
		position, exists := positions[row.ID]
		if !exists {
			position = len(out)
			positions[row.ID] = position
			out = append(out, agentPolicyContext{ID: row.ID, AgentID: row.AgentID, Platform: row.Platform, Policies: []agentInheritedPolicy{}})
		}
		if row.PolicyID != nil && !seen[[2]int64{row.ID, *row.PolicyID}] {
			out[position].Policies = append(out[position].Policies, agentInheritedPolicy{ID: *row.PolicyID, Enforced: row.Enforced})
			seen[[2]int64{row.ID, *row.PolicyID}] = true
		}
	}
	return out, nil
}

// unpickleFlatDict decodes protocol 2-5 pickles of a dict with string keys and
// int/bool values, the only shape calculate_agent_checks produces. Retained for
// hybrid Django cache readers and existing unit tests.
func unpickleFlatDict(b []byte) (map[string]any, error) {
	var stack []any
	var marks []int
	memo := map[uint32]any{}
	var memoN uint32
	bad := errors.New("unsupported cached agent checks value")
	need := func(i, n int) bool { return n >= 0 && i+n <= len(b) }
	for i := 0; i < len(b); {
		op := b[i]
		i++
		switch op {
		case 0x80: // PROTO
			i++
		case 0x95: // FRAME
			i += 8
		case '}':
			stack = append(stack, map[string]any{})
		case 0x94: // MEMOIZE
			if len(stack) == 0 {
				return nil, bad
			}
			memo[memoN] = stack[len(stack)-1]
			memoN++
		case '(':
			marks = append(marks, len(stack))
		case 0x8c, 'X': // SHORT_BINUNICODE, BINUNICODE
			size := 0
			if op == 0x8c {
				if !need(i, 1) {
					return nil, bad
				}
				size = int(b[i])
				i++
			} else {
				if !need(i, 4) {
					return nil, bad
				}
				size = int(binary.LittleEndian.Uint32(b[i:]))
				i += 4
			}
			if !need(i, size) {
				return nil, bad
			}
			stack = append(stack, string(b[i:i+size]))
			i += size
		case 'K':
			if !need(i, 1) {
				return nil, bad
			}
			stack = append(stack, int64(b[i]))
			i++
		case 'M':
			if !need(i, 2) {
				return nil, bad
			}
			stack = append(stack, int64(binary.LittleEndian.Uint16(b[i:])))
			i += 2
		case 'J':
			if !need(i, 4) {
				return nil, bad
			}
			stack = append(stack, int64(int32(binary.LittleEndian.Uint32(b[i:]))))
			i += 4
		case 0x88:
			stack = append(stack, true)
		case 0x89:
			stack = append(stack, false)
		case 'h', 'j':
			var n uint32
			if op == 'h' {
				if !need(i, 1) {
					return nil, bad
				}
				n = uint32(b[i])
				i++
			} else {
				if !need(i, 4) {
					return nil, bad
				}
				n = binary.LittleEndian.Uint32(b[i:])
				i += 4
			}
			v, ok := memo[n]
			if !ok {
				return nil, bad
			}
			stack = append(stack, v)
		case 'u': // SETITEMS
			if len(marks) == 0 {
				return nil, bad
			}
			m := marks[len(marks)-1]
			marks = marks[:len(marks)-1]
			if m < 1 || (len(stack)-m)%2 != 0 {
				return nil, bad
			}
			dict, ok := stack[m-1].(map[string]any)
			if !ok {
				return nil, bad
			}
			for j := m; j < len(stack); j += 2 {
				key, ok := stack[j].(string)
				if !ok {
					return nil, bad
				}
				dict[key] = stack[j+1]
			}
			stack = stack[:m]
		case '.':
			if len(stack) != 1 {
				return nil, bad
			}
			dict, ok := stack[0].(map[string]any)
			if !ok {
				return nil, bad
			}
			return dict, nil
		default:
			return nil, bad
		}
	}
	return nil, bad
}
