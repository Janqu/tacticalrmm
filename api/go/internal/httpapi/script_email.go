package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"gorm.io/gorm"
)

// Django's output="email" runs run_script_email_results_task in Celery, which
// waits for the reply and sends SMTP inline. Here the request commits history,
// audit and an awaiting_result row before publishing runscriptfull; the agent's
// history callback completes the row once, and the SMTP worker sends it once.

func scriptEmailStorage(tx *gorm.DB) (bool, error) {
	var exists bool
	err := tx.Raw("SELECT to_regclass('qdt_script_email_delivery') IS NOT NULL").Scan(&exists).Error
	return exists, err
}

// scriptEmailRecipients mirrors `[] if emailMode == "default" else emails`;
// an empty explicit list or an unparsable address is rejected before any side effect.
func scriptEmailRecipients(input map[string]json.RawMessage) ([]string, error) {
	var mode string
	if jsonType(input["emailMode"]) != "str" || json.Unmarshal(input["emailMode"], &mode) != nil {
		return nil, validationError{"emailMode": {"A string is required."}}
	}
	if mode == "default" {
		return []string{}, nil
	}
	var entries []json.RawMessage
	if jsonType(input["emails"]) != "list" || json.Unmarshal(input["emails"], &entries) != nil || len(entries) == 0 {
		return nil, validationError{"emails": {"A non-empty list of email addresses is required."}}
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		var text string
		if jsonType(entry) != "str" || json.Unmarshal(entry, &text) != nil || strings.ContainsAny(text, "\r\n\x00") {
			return nil, validationError{"emails": {"A non-empty list of email addresses is required."}}
		}
		if _, err := mail.ParseAddress(text); err != nil {
			return nil, validationError{"emails": {"Enter valid email addresses."}}
		}
		out = append(out, text)
	}
	return out, nil
}

// queueScriptEmail runs in the pre-publication transaction. The result deadline
// is the agent timeout (timeout+3, as Django's request) plus callback slack.
func queueScriptEmail(tx *gorm.DB, agentPK, historyID int64, hostname, scriptName string, recipients []string, timeout int64) error {
	var names struct{ Client, Site string }
	if err := tx.Raw("SELECT c.name AS client,s.name AS site FROM agents_agent a JOIN clients_site s ON s.id=a.site_id JOIN clients_client c ON c.id=s.client_id WHERE a.id=?", agentPK).Scan(&names).Error; err != nil {
		return err
	}
	if recipients == nil {
		recipients = []string{} // empty means the core alert recipients
	}
	encoded, err := json.Marshal(recipients)
	if err != nil {
		return err
	}
	subject := names.Client + ", " + names.Site + ", " + hostname + " " + scriptName + " Results"
	return tx.Exec("INSERT INTO qdt_script_email_delivery (history_id,subject,recipients,expires_at) VALUES (?,?,?::jsonb,now()+make_interval(secs=>?))",
		historyID, subject, string(encoded), timeout+3+60).Error
}

func cancelScriptEmail(ctx context.Context, db *gorm.DB, historyID int64) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return db.WithContext(ctx).Exec("UPDATE qdt_script_email_delivery SET state='cancelled',completed_at=now(),last_error='Publish failed before sending.' WHERE history_id=? AND state='awaiting_result'", historyID).Error
}

// scriptEmailBody reproduces run_script_email_results_task's body. Missing or
// non-numeric fields make Django's task fail without email; they fail here too.
func scriptEmailBody(subject string, raw json.RawMessage) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var result map[string]any
	if err := decoder.Decode(&result); err != nil || result == nil {
		return "", errors.New("Script result is not an object.")
	}
	for _, key := range []string{"retcode", "execution_time", "stdout", "stderr"} {
		if _, ok := result[key]; !ok {
			return "", errors.New("Script result has no " + key + ".")
		}
	}
	number, ok := result["execution_time"].(json.Number)
	seconds, err := number.Float64()
	if !ok || err != nil {
		return "", errors.New("Script execution_time is not numeric.")
	}
	return subject + "\nReturn code: " + pyStr(result["retcode"]) + "\nExecution time: " + strconv.FormatFloat(seconds, 'f', 4, 64) +
		" seconds\nStdout: " + pyStr(result["stdout"]) + "\nStderr: " + pyStr(result["stderr"]), nil
}

// completeScriptEmail runs in the callback transaction with the history row
// locked. Only the first callback for an awaiting row renders the email; later
// replays (or late results after a timeout) never queue a second message.
func completeScriptEmail(tx *gorm.DB, historyID int64, input map[string]json.RawMessage) error {
	exists, err := scriptEmailStorage(tx)
	if err != nil || !exists {
		return err
	}
	var rows []struct{ Subject string }
	if err := tx.Raw("SELECT subject FROM qdt_script_email_delivery WHERE history_id=? AND state='awaiting_result' FOR UPDATE", historyID).Scan(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	body, err := scriptEmailBody(rows[0].Subject, input["script_results"])
	if err != nil {
		return tx.Exec("UPDATE qdt_script_email_delivery SET state='failed',completed_at=now(),last_error=? WHERE history_id=?", err.Error(), historyID).Error
	}
	return tx.Exec("UPDATE qdt_script_email_delivery SET state='pending',body=?,expires_at=now()+interval '10 minutes' WHERE history_id=?", body, historyID).Error
}

func (s *Server) deliverOneScriptEmail(ctx context.Context, send func(context.Context, mailer.Settings, mailer.Message) error) error {
	if !s.EmailDeliveriesEnabled {
		return nil
	}
	ctx, cancelAttempt := context.WithTimeout(ctx, 30*time.Second)
	defer cancelAttempt()
	var claim struct {
		HistoryID           int64
		AgentID             int64
		Subject, Recipients string
		Body                *string
	}
	var settings mailer.Settings
	ready := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if exists, err := scriptEmailStorage(tx); err != nil || !exists {
			return err
		}
		// Django logs a timed-out script and sends nothing.
		var expired []struct {
			HistoryID, AgentID int64
			Hostname           string
		}
		if err := tx.Raw(`SELECT d.history_id,a.id AS agent_id,a.hostname FROM qdt_script_email_delivery d JOIN agents_agenthistory h ON h.id=d.history_id JOIN agents_agent a ON a.id=h.agent_id
 WHERE d.state='awaiting_result' AND d.expires_at<now() ORDER BY d.expires_at LIMIT 20 FOR UPDATE OF d SKIP LOCKED`).Scan(&expired).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		for _, row := range expired {
			if err := tx.Exec("UPDATE qdt_script_email_delivery SET state='timed_out',completed_at=now(),last_error='No script result before the deadline.' WHERE history_id=?", row.HistoryID).Error; err != nil {
				return err
			}
			if err := writeDebugLog(tx, []string{"info", "warning", "error"}, row.AgentID, "error", "scripting", row.Hostname+"("+strconv.FormatInt(row.AgentID, 10)+") timed out running script.", now); err != nil {
				return err
			}
		}
		if err := tx.Exec("UPDATE qdt_script_email_delivery SET state='cancelled',completed_at=now(),last_error='Delivery expired; no backlog replay.' WHERE state='pending' AND expires_at<now()").Error; err != nil {
			return err
		}
		result := tx.Raw(`SELECT d.history_id,h.agent_id,d.subject,d.recipients::text AS recipients,d.body FROM qdt_script_email_delivery d JOIN agents_agenthistory h ON h.id=d.history_id
 WHERE d.state='pending' ORDER BY d.created_at,d.history_id LIMIT 1 FOR UPDATE OF d SKIP LOCKED`).Scan(&claim)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		core, err := readCore(tx, false)
		if err != nil {
			return err
		}
		settings = coreMailSettings(core)
		settings.FromName = "" // Django sets From to smtp_from_email only.
		if err := tx.Exec("UPDATE qdt_script_email_delivery SET state='sending',attempted_at=now() WHERE history_id=?", claim.HistoryID).Error; err != nil {
			return err
		}
		ready = true
		return nil
	})
	if err != nil || !ready {
		return err
	}
	message := mailer.Message{Subject: claim.Subject}
	if claim.Body != nil {
		message.Body = *claim.Body
	}
	if err := json.Unmarshal([]byte(claim.Recipients), &message.Recipients); err != nil {
		return err // The row stays 'sending': manual review, never a blind resend.
	}
	// Committed before I/O; a failed or abandoned send is never retried.
	deliveryErr := send(ctx, settings, message)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
		state, problem := "sent", ""
		if deliveryErr != nil {
			state, problem = "failed", "SMTP delivery failed; not retried (outcome may be ambiguous)."
			if err := writeDebugLog(tx, []string{"info", "warning", "error"}, claim.AgentID, "error", "system_issues", deliveryErr.Error(), time.Now().UTC()); err != nil {
				return err
			}
		}
		return tx.Exec("UPDATE qdt_script_email_delivery SET state=?,completed_at=now(),last_error=? WHERE history_id=? AND state='sending'", state, problem, claim.HistoryID).Error
	})
}
