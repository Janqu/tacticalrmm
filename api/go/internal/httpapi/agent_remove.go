package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type agentRemoval struct {
	ID, AgentPK                                                 int64
	AgentID, Hostname, Platform, MeshNodeID, RequestedBy, Stage string
}

// queueAgentRemoval records a durable uninstall intent. The worker publishes
// once and deletes with the same cascade as sync uninstall.
func (s *Server) queueAgentRemoval(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if !principal(c).Can("can_uninstall_agents") {
		return errForbidden()
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging is not configured.")
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	hostname := ""
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		row, err := readRow(tx, "agents_agent", pk, true)
		if err != nil {
			return lookupError(err, "Agent")
		}
		if err := agentRemovalAllowed(tx, pk); err != nil {
			return err
		}
		platform := checkResultText(row["plat"])
		if !uninstallSupported(platform) {
			return fiber.NewError(400, "Agent uninstall is not supported for this platform.")
		}
		hostname = checkResultText(row["hostname"])
		res := tx.Exec(`INSERT INTO go_agent_removal(agent_pk,agent_id,hostname,platform,mesh_node_id,requested_by) VALUES(?,?,?,?,?,?) ON CONFLICT(agent_pk) DO NOTHING`,
			pk, id, hostname, platform, checkResultText(row["mesh_node_id"]), principal(c).User.Username)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		user := principal(c).User.Username
		return audit.Write(tx, audit.Entry{
			Username: user, Agent: &hostname, AgentID: &id, ObjectType: "agent", Action: "modify",
			Message:   user + " queued uninstall of " + hostname,
			DebugInfo: map[string]any{"ip": c.IP()},
		})
	})
	if err != nil {
		return err
	}
	return c.JSON(hostname + " will now be uninstalled.")
}

func uninstallSupported(platform string) bool {
	switch platform {
	case "windows", "linux", "darwin":
		return true
	}
	return false
}

func agentRemovalAllowed(tx *gorm.DB, pk int64) error {
	var n int64
	if err := tx.Table("qdt_snmp_snmpdevice").Where("probe_agent_id=?", pk).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return fiber.NewError(409, "This agent is an SNMP probe. Assign another probe before uninstalling it.")
	}
	return nil
}

// ProcessAgentRemovals processes one intent. A crash during publish deliberately
// leaves 'publishing' for operator review; an uncertain uninstall is never retried.
func (s *Server) ProcessAgentRemovals(ctx context.Context) (bool, error) {
	processed := false
	err := s.DB.WithContext(ctx).Connection(func(db *gorm.DB) (runErr error) {
		// Keep statements independent while retaining the connection for the advisory lock.
		db = db.Session(&gorm.Session{NewDB: true})
		const lockID int64 = 0x514454524d4f5645
		var locked bool
		if err := db.Raw("SELECT pg_try_advisory_lock(?)", lockID).Scan(&locked).Error; err != nil {
			return err
		}
		if !locked {
			return nil
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var released bool
			if err := db.WithContext(cleanup).Raw("SELECT pg_advisory_unlock(?)", lockID).Scan(&released).Error; err != nil || !released {
				runErr = errors.Join(runErr, errors.New("release agent removal lock"))
			}
		}()
		var job agentRemoval
		res := db.Table("go_agent_removal").Where("stage IN ('pending','delete','mesh')").Order("updated_at,id").Take(&job)
		if errors.Is(res.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if res.Error != nil {
			return res.Error
		}
		processed = true
		if err := db.Table("go_agent_removal").Where("id=?", job.ID).Update("updated_at", time.Now().UTC()).Error; err != nil {
			return err
		}
		stage := func(value string) error {
			return db.Table("go_agent_removal").Where("id=?", job.ID).Updates(map[string]any{"stage": value, "updated_at": time.Now().UTC()}).Error
		}
		if job.Stage == "pending" {
			if s.NATS == nil {
				return errors.New("agent removal requires NATS")
			}
			if err := agentRemovalAllowed(db, job.AgentPK); err != nil {
				return err
			}
			if !uninstallSupported(job.Platform) {
				return errors.New("unsupported uninstall platform")
			}
			if err := stage("publishing"); err != nil {
				return err
			}
			acknowledged := false
			if err := db.Transaction(func(tx *gorm.DB) error {
				// Lock the parent row so concurrent SNMP probe assignment cannot
				// pass its FK check between protection and the uninstall command.
				current, err := readRow(tx, "agents_agent", job.AgentPK, true)
				if err != nil {
					return err
				}
				job.MeshNodeID = checkResultText(current["mesh_node_id"])
				if err := tx.Table("go_agent_removal").Where("id=?", job.ID).Update("mesh_node_id", job.MeshNodeID).Error; err != nil {
					return err
				}
				if err := agentRemovalAllowed(tx, job.AgentPK); err != nil {
					return err
				}
				reply, err := s.NATS.Request(ctx, job.AgentID, map[string]any{"func": "uninstall", "code": agentUninstallCode(job.Platform)}, 10*time.Second)
				if err != nil {
					return err
				}
				if !agentUninstallAcknowledged(reply) {
					return errors.New("agent did not acknowledge uninstall")
				}
				acknowledged = true
				return finishAgentRemoval(tx, job)
			}); err != nil {
				// Once a request is issued, lack of an acknowledgement has an
				// ambiguous delivery outcome and must never be replayed. If the
				// acknowledgement arrived, only the local deletion remains.
				if acknowledged {
					_ = stage("delete")
				} else {
					_ = stage("uncertain")
				}
				return errors.New("agent uninstall incomplete; inspect removal stage")
			}
			s.reloadNATSAuth(ctx)
			job.Stage = "done"
		}
		if job.Stage == "delete" {
			if err := db.Transaction(func(tx *gorm.DB) error { return finishAgentRemoval(tx, job) }); err != nil {
				return err
			}
			s.reloadNATSAuth(ctx)
			job.Stage = "done"
		}
		// Legacy rows stopped here after database deletion. Completing them is
		// intentionally local and idempotent; MeshCentral is no longer contacted.
		return completeLegacyAgentRemoval(db, job.ID)
	})
	return processed, err
}

func completeLegacyAgentRemoval(db *gorm.DB, id int64) error {
	return db.Table("go_agent_removal").Where("id=? AND stage<>'done'", id).Updates(map[string]any{
		"stage": "done", "updated_at": time.Now().UTC(),
	}).Error
}

func finishAgentRemoval(tx *gorm.DB, job agentRemoval) error {
	if err := agentRemovalAllowed(tx, job.AgentPK); err != nil {
		return err
	}
	if err := deleteAgentRelations(tx, job.AgentPK); err != nil {
		return err
	}
	if err := tx.Exec("SET CONSTRAINTS ALL IMMEDIATE").Error; err != nil {
		return err
	}
	if err := enqueuePolicySync(tx); err != nil {
		return err
	}
	if err := audit.Write(tx, audit.Entry{
		Username: job.RequestedBy, Agent: &job.Hostname, AgentID: &job.AgentID,
		ObjectType: "agent", Action: "delete", Message: job.RequestedBy + " deleted agent " + job.Hostname,
	}); err != nil {
		return err
	}
	return tx.Table("go_agent_removal").Where("id=?", job.ID).Update("stage", "done").Error
}

func agentUninstallAcknowledged(reply any) bool {
	status, ok := reply.(string)
	return ok && status == "ok"
}
