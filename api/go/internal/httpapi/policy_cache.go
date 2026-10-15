package httpapi

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

// policyChange is what a CoreSettings, Client or Site save changed.
// Template also covers a site moving to another client.
type policyChange struct {
	Template, Workstation, Server bool
}

func (p policyChange) any() bool { return p.Template || p.Workstation || p.Server }

// applyPolicyChange ports the post-save hooks of CoreSettings, Client and Site
// (core/models.py, clients/models.py). Call it inside the write transaction,
// after the row is updated: agent alert-template reconciliation is enqueued
// (Django: cache_agents_alert_template.delay()), and Django policy cache keys
// are purged. sites == nil means global (CoreSettings).
func (s *Server) applyPolicyChange(ctx context.Context, tx *gorm.DB, change policyChange, sites []int64, global bool) error {
	if !change.any() {
		return nil
	}
	if err := enqueuePolicySync(tx); err != nil {
		return err
	}
	var patterns []string
	for _, kind := range []struct {
		name    string
		changed bool
	}{{"workstation", change.Workstation}, {"server", change.Server}} {
		if !kind.changed {
			continue
		}
		if global {
			patterns = append(patterns, "site_"+kind.name+"_*")
		}
		for _, id := range sites {
			patterns = append(patterns, fmt.Sprintf("site_%s_*%d_*", kind.name, id))
		}
	}
	if global && (change.Workstation || change.Server) {
		patterns = append(patterns, "agent_*")
	}
	return s.deleteDjangoCachePatterns(ctx, patterns...)
}

// deleteDjangoCachePatterns is TacticalRedisCache.delete_many_pattern (key
// version 1). Without DJANGO_CACHE_REDIS_URL there is no Django cache to purge.
func (s *Server) deleteDjangoCachePatterns(ctx context.Context, patterns ...string) error {
	if s.Cache == nil {
		return nil
	}
	for _, pattern := range patterns {
		keys, err := s.Cache.Keys(ctx, ":1:"+pattern).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err := s.Cache.Del(ctx, keys...).Err(); err != nil {
				return err
			}
		}
	}
	return nil
}
