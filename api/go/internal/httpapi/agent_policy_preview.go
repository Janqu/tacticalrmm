package httpapi

import (
	"database/sql"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type patchPolicyPreview struct {
	Layers         []agentPolicyLayer `json:"layers"`
	Values         map[string]any     `json:"values"`
	Sources        map[string]string  `json:"sources"`
	ParentPolicyID int64              `json:"parent_policy_id"`
}

func previewAgentPolicy(tx *gorm.DB, agentID string) (patchPolicyPreview, error) {
	result := patchPolicyPreview{Values: map[string]any{}, Sources: map[string]string{}}
	context, err := resolveAgentPolicies(tx, agentID)
	if err != nil {
		return result, err
	}
	result.Layers = context.Layers
	own := defaultWinUpdatePolicy()
	ownSource := "default"
	var ids []int64
	if err := tx.Table("winupdate_winupdatepolicy").Where("agent_id = ?", context.ID).Order("id").Limit(1).Pluck("id", &ids).Error; err != nil {
		return result, err
	}
	if len(ids) > 0 {
		own, err = readRow(tx, "winupdate_winupdatepolicy", ids[0], false)
		if err != nil {
			return result, err
		}
		ownSource = "device_override"
	}
	parent, parentID, err := inheritedWinUpdatePolicy(tx, context)
	if err != nil {
		return result, err
	}
	result.ParentPolicyID = parentID
	source := ownSource
	if parent != nil {
		for _, layer := range context.Layers {
			if layer.Status == "active" && layer.PolicyID != nil && *layer.PolicyID == parentID {
				source = layer.Scope
				break
			}
		}
	}
	effective := mergeWinUpdatePolicy(own, parent)
	for key := range patchPolicyParsers() {
		if key == "created_by" || key == "modified_by" {
			continue
		}
		result.Values[key] = effective[key]
		result.Sources[key] = source
	}
	if parent != nil {
		for _, key := range winUpdateOverrides(own) {
			result.Sources[key] = ownSource
		}
	}
	return result, nil
}

func (s *Server) agentPolicyPreview(c fiber.Ctx) error {
	agentID := c.Params("agent_id")
	if err := s.hasPermOnAgent(c, agentID); err != nil {
		return err
	}
	var result patchPolicyPreview
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = previewAgentPolicy(tx, agentID)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(result)
}
