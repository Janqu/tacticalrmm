package httpapi

import (
	"context"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// Terminal-Tickets teilen sich Speicher, Laufzeit und Einmalverwendung mit den
// Fernsteuerungs-Tickets; die Art trennt sie, damit kein Ticket die Rechte des anderen Wegs öffnet.
const remoteSessionKindTerminal = "terminal"

const terminalTicketLocal = "terminal_ticket"

func (s *Server) startTerminalSession(c fiber.Ctx) error {
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	p := principal(c)
	if p.Token == nil {
		return errForbidden()
	}
	now := time.Now()
	ticket, ok := s.storeRemoteSessionTicket(remoteSessionTicket{ID: uuid.NewString(), AgentID: id, Hostname: hostname, UserID: p.User.ID,
		Username: p.User.Username, TokenDigest: p.Token.Digest, Kind: remoteSessionKindTerminal, ExpiresAt: now.Add(remoteTicketTTL)}, now)
	if !ok {
		return fiber.NewError(429, "Too many pending terminal sessions.")
	}
	return c.JSON(fiber.Map{"session_id": ticket.ID, "expires_at": ticket.ExpiresAt.UTC().Format(time.RFC3339)})
}

// terminalWSAuthenticate löst das Ticket aus dem Pfad ein. Ohne gültiges Ticket gilt das
// Sitzungscookie. access_token bleibt als Übergang erhalten, bis alle ausgelieferten
// Oberflächen das Ticket holen; diese Wege prüfen dieselben Rechte und dieselbe Einwilligung.
func (s *Server) terminalWSAuthenticate(origins []string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if c.Query("access_token") != "" {
			return s.wsAuthenticate(c)
		}
		id, err := agentID(c)
		if err != nil {
			return err
		}
		if !remoteOriginAllowed(c.Get("Origin"), origins) {
			return errForbidden()
		}
		ticket, ok := s.claimRemoteSessionTicketKind(c.Params("session_id"), id, remoteSessionKindTerminal, time.Now())
		if !ok {
			// Ohne Ticket gilt das Sitzungscookie (von der Middleware als Authorization gesetzt),
			// wie bei cmd und dashinfo: Herkunft oben geprüft, Terminalrecht, Agentrecht und
			// Einwilligung prüft agentTerminalWS. So greift der Rückfall des Dashboards.
			if requestKnoxToken(c) != "" {
				return s.wsAuthenticate(c)
			}
			return &accounts.AuthError{Detail: "Authentication credentials were not provided."}
		}
		p, err := s.terminalTicketPrincipal(c.Context(), ticket, time.Now())
		if err != nil {
			return errForbidden()
		}
		c.Locals("principal", p)
		c.Locals(terminalTicketLocal, ticket)
		return c.Next()
	}
}

// terminalTicketPrincipal prüft bei jedem Aufruf neu, ob das Token des Ticket-Inhabers
// noch gilt, Terminal- sowie Standortrecht bestehen und keine Einwilligung verlangt ist. Anders als remoteSessionPrincipal
// verlangt es can_use_terminal statt can_use_mesh.
func (s *Server) terminalTicketPrincipal(ctx context.Context, ticket remoteSessionTicket, now time.Time) (*accounts.Principal, error) {
	if ticket.UserID <= 0 || ticket.TokenDigest == "" || ticket.Kind != remoteSessionKindTerminal {
		return nil, errForbidden()
	}
	db := s.DB.WithContext(ctx)
	p := &accounts.Principal{}
	var token accounts.Token
	if err := db.Where("digest = ? AND user_id = ? AND NOT setup_only AND (expiry IS NULL OR expiry > ?)", ticket.TokenDigest, ticket.UserID, now.UTC()).First(&token).Error; err != nil {
		return nil, err
	}
	p.Token = &token
	if err := db.First(&p.User, ticket.UserID).Error; err != nil {
		return nil, err
	}
	if !p.User.IsActive || p.User.BlockDashboardLogin || p.User.IsInstallerUser {
		return nil, errForbidden()
	}
	if p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		if err := db.First(p.Role, *p.User.RoleID).Error; err != nil {
			return nil, err
		}
	}
	if !p.Can("can_use_terminal") {
		return nil, errForbidden()
	}
	if err := s.hasPermOnAgentFor(ctx, p, ticket.AgentID); err != nil {
		return nil, err
	}
	// Auch während der Sitzung: eine nachträglich verlangte Einwilligung beendet sie.
	if err := s.requireNoRemoteConsent(ctx, ticket.AgentID); err != nil {
		return nil, err
	}
	return p, nil
}

// terminalAuditor schreibt Beginn und Ende einer Terminal-Sitzung. Ein- und Ausgaben
// gelangen nie ins Audit; nur Shell, Dauer und Herkunft.
func (s *Server) terminalAuditor(username, hostname, agentID, sessionID, ip string) func(context.Context, string, map[string]any) error {
	return func(ctx context.Context, event string, metadata map[string]any) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		message := username + " started a terminal session on " + hostname + "."
		if event == "end" {
			message = username + " ended a terminal session on " + hostname + "."
		}
		return audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &hostname, AgentID: &agentID,
			Action: "terminal_session", ObjectType: "agent", Message: message, AfterValue: metadata,
			DebugInfo: map[string]any{"ip": ip, "session_id": sessionID, "event": event}})
	}
}
