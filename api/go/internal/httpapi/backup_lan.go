package httpapi

import (
	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"net"
	"strconv"
	"time"
)

func validBackupLANAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	n, e := strconv.Atoi(port)
	return err == nil && e == nil && n >= 1024 && n <= 65535 && ip != nil && ip.IsPrivate() && !ip.IsLoopback()
}

func (s *Server) backupLANReceiver(c fiber.Ctx, agent, address, path, repo, run, token string, probe bool) (map[string]any, error) {
	if !validBackupLANAddress(address) {
		return nil, fiber.NewError(400, "Ungültige private LAN-Adresse.")
	}
	if s.NATS == nil {
		return nil, fiber.NewError(503, "Agent messaging unavailable.")
	}
	reply, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_lan_receive", "payload": map[string]string{"address": address, "path": path, "repo": repo, "run": run, "token": token, "probe": strconv.FormatBool(probe)}}, 15*time.Second)
	if err != nil {
		return nil, fiber.NewError(503, "Backup-Agent nicht erreichbar oder noch nicht aktualisiert.")
	}
	result, ok := reply.(map[string]any)
	fingerprint, valid := result["fingerprint"].(string)
	if !ok || result["ok"] != true || !valid || !backupBlobPattern.MatchString(fingerprint) {
		return nil, fiber.NewError(503, "LAN-Empfänger konnte nicht gestartet werden. Speicher, private IP und freien Port prüfen; eventuell läuft bereits eine Kopie.")
	}
	return result, nil
}

func (s *Server) backupConnectionTest(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var dest backupDestination
	if err := s.backupDestinationQuery(c).Where("d.id=? AND d.enabled", id).Take(&dest).Error; err != nil {
		return lookupError(err, "BackupDestination")
	}
	var body struct {
		Source string `json:"source"`
		Mode   string `json:"mode"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return err
	}
	var site struct{ SiteID int64 }
	if err := s.DB.Table("agents_agent").Select("site_id").Where("agent_id=?", dest.Agent).Take(&site).Error; err != nil {
		return err
	}
	if _, err := s.backupTarget(c, site.SiteID, body.Source); err != nil {
		return err
	}
	if body.Source == dest.Agent {
		return fiber.NewError(400, "Quell- und Ziel-Agent müssen verschieden sein.")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	if body.Mode == "server" {
		for _, agent := range []string{body.Source, dest.Agent} {
			payload := map[string]any{"func": "backup_transport_probe", "payload": map[string]string{"url": s.backupAPIURL(c) + "/qdt_backup/agent/transport-probe/", "path": ""}}
			if agent == dest.Agent {
				payload["payload"].(map[string]string)["path"] = dest.Path
			}
			reply, err := s.NATS.Request(c.Context(), agent, payload, 15*time.Second)
			result, ok := reply.(map[string]any)
			if err != nil || !ok || result["ok"] != true {
				return fiber.NewError(503, "RMM-Verbindung oder Zielordner nicht erreichbar.")
			}
		}
		return c.JSON(fiber.Map{"ok": true, "mode": "server", "message": "Beide Agenten erreichen die RMM-API; Zielordner ist beschreibbar."})
	}
	if body.Mode != "lan" {
		return fiber.NewError(400, "Ungültiger Übertragungsweg.")
	}
	token := uuid.NewString()
	result, err := s.backupLANReceiver(c, dest.Agent, dest.LanAddress, dest.Path, uuid.NewString(), "1", token, true)
	if err != nil {
		return err
	}
	reply, err := s.NATS.Request(c.Context(), body.Source, map[string]any{"func": "backup_lan_probe", "payload": map[string]string{"address": dest.LanAddress, "token": token, "fingerprint": result["fingerprint"].(string)}}, 15*time.Second)
	probe, ok := reply.(map[string]any)
	if err != nil || !ok || probe["ok"] != true {
		return fiber.NewError(503, "LAN-Test fehlgeschlagen. Quell-Agent muss die private Ziel-IP und den TCP-Port erreichen; Firewall und Routing prüfen.")
	}
	return c.JSON(fiber.Map{"ok": true, "mode": "lan", "message": "Direkte TLS-Verbindung vom Quell-Agenten und Schreibzugriff auf dem Backup-Agenten erfolgreich."})
}

func (s *Server) backupLANNext(c fiber.Ctx) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	var job struct {
		RunID      int64     `json:"run_id"`
		RepoID     uuid.UUID `json:"repo_id"`
		Path       string    `json:"path"`
		Lease      uuid.UUID `json:"lease"`
		LanAddress string    `json:"lan_address"`
		Target     string    `json:"-"`
	}
	err := s.DB.WithContext(c.Context()).Raw(`UPDATE qdt_backup_replica SET status='running',lease=?,retry_at=now()+interval '15 minutes',error=''
 WHERE run_id=(SELECT cp.run_id FROM qdt_backup_replica cp JOIN qdt_backup_run r ON r.id=cp.run_id WHERE r.agent_id=? AND cp.transfer_mode='lan' AND cp.status<>'success' AND cp.retry_at<=now() ORDER BY cp.retry_at,cp.run_id FOR UPDATE OF cp SKIP LOCKED LIMIT 1)
 RETURNING run_id,repo_id,path,lease,lan_address,(SELECT agent_id FROM agents_agent WHERE id=qdt_backup_replica.agent_id) AS target`, uuid.New(), *user.AgentID).Scan(&job).Error
	if err != nil {
		return err
	}
	if job.RunID == 0 {
		return c.SendStatus(204)
	}
	result, err := s.backupLANReceiver(c, job.Target, job.LanAddress, job.Path, job.RepoID.String(), strconv.FormatInt(job.RunID, 10), job.Lease.String(), false)
	if err != nil {
		s.DB.Table("qdt_backup_replica").Where("run_id=? AND lease=?", job.RunID, job.Lease).Updates(map[string]any{"status": "failed", "error": err.Error()})
		return err
	}
	return c.JSON(fiber.Map{"run_id": job.RunID, "repo_id": job.RepoID, "path": job.Path, "lease": job.Lease, "lan_address": job.LanAddress, "fingerprint": result["fingerprint"]})
}
