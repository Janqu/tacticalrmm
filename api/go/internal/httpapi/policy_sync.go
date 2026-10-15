package httpapi

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

func enqueuePolicySync(tx *gorm.DB) error {
	return tx.Exec(`INSERT INTO go_policy_sync(id,generation) VALUES(1,1)
 ON CONFLICT(id) DO UPDATE SET generation=go_policy_sync.generation+1`).Error
}

// ProcessPolicySync replaces cache_agents_alert_template. The singleton row is
// generation is acknowledged only after reconciliation, retaining concurrent requests.
func (s *Server) ProcessPolicySync(ctx context.Context) (bool, error) {
	processed := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var acquired bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", int64(0x514454504f4c4943)).Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			return nil
		}
		var job struct{ Generation int64 }
		result := tx.Raw(`SELECT generation FROM go_policy_sync WHERE id=1 AND generation>completed_generation`).Scan(&job)
		if result.Error != nil {
			return result.Error
		}
		if job.Generation == 0 {
			return nil
		}
		processed = true
		// Go resolves policies directly; invalidate Django's compatible cache while
		// hybrid deployments still have Python consumers. Failure leaves the job pending.
		if s.Cache != nil {
			for _, pattern := range []string{":1:site_workstation_*", ":1:site_server_*", ":1:agent_*", ":1:core_settings", ":1:site_*_checks", ":1:site_*_tasks"} {
				var cursor uint64
				for {
					keys, next, err := s.Cache.Scan(ctx, cursor, pattern, 500).Result()
					if err != nil {
						return errors.New("invalidate policy cache")
					}
					if len(keys) > 0 {
						if err := s.Cache.Del(ctx, keys...).Err(); err != nil {
							return errors.New("invalidate policy cache")
						}
					}
					cursor = next
					if cursor == 0 {
						break
					}
				}
			}
		}
		var ids []int64
		if err := tx.Table("agents_agent").Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
		// ponytail: reconcile all agents per policy change, batch the resolver if this becomes a measured bottleneck.
		for _, id := range ids {
			agent, err := readRow(tx, "agents_agent", id, true)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			template, err := effectiveCheckAlertTemplate(tx, agent)
			if err != nil {
				return err
			}
			var templateID any
			if template != nil {
				templateID = template["id"]
			}
			if err := tx.Table("agents_agent").Where("id=?", id).Update("alert_template_id", templateID).Error; err != nil {
				return err
			}
		}
		return tx.Exec("UPDATE go_policy_sync SET completed_generation=? WHERE id=1", job.Generation).Error
	})
	return processed, err
}
