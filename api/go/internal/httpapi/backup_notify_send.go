package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"gorm.io/gorm"
)

const (
	backupNotifyLease    = 2 * time.Minute
	backupNotifyAttempts = 5
)

type backupNotifySender func(context.Context, *gorm.DB, backupNotifyMessage) error

// errBackupNotifyAmbiguous: the message may have been accepted.
var errBackupNotifyAmbiguous = errors.New("Versand ungewiss: Der Mailserver hat die Annahme nicht bestätigt.")

// errBackupNotifyFinal will not get better by repeating.
type errBackupNotifyFinal string

func (e errBackupNotifyFinal) Error() string { return string(e) }

// backupNotifyDeliver sends the oldest due message. Messages for one recipient keep
// their order, so an ending never arrives before its beginning.
func backupNotifyDeliver(ctx context.Context, db *gorm.DB, send backupNotifySender) (sent, more bool, err error) {
	db = db.WithContext(ctx)
	var claimed []backupNotifyMessage
	// A claim whose lease ran out belonged to a crashed pass.
	err = db.Raw(`WITH due AS (SELECT o.id,o.state FROM qdt_backup_notify_outbox o WHERE (o.state='pending' AND o.next_attempt_at<=now() OR o.state='sending' AND o.lease_until<now())
		AND NOT EXISTS(SELECT 1 FROM qdt_backup_notify_outbox e WHERE e.recipient=o.recipient AND e.id<o.id AND e.state IN ('pending','sending')) ORDER BY o.id LIMIT 1 FOR UPDATE SKIP LOCKED)
		UPDATE qdt_backup_notify_outbox o SET state='sending',lease_until=now()+make_interval(secs=>?),attempts=o.attempts+1,ambiguous=o.ambiguous+CASE WHEN due.state='sending' THEN 1 ELSE 0 END FROM due WHERE o.id=due.id
		RETURNING o.id,o.rule_id,o.scope,o.client_id,o.site_id,o.kind,o.recipient,o.subject,o.body,o.transaction_id::text AS transaction_id,o.attempts,o.ambiguous,o.created_at`, backupNotifyLease.Seconds()).Scan(&claimed).Error
	if err != nil || len(claimed) == 0 {
		return false, false, err
	}
	m := claimed[0]
	finish := func(state, problem string, retry time.Duration, forget bool) error {
		// The outcome is stored even if the pass is ending.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`UPDATE qdt_backup_notify_outbox SET state=?,last_error=?,lease_until=NULL,ambiguous=?,sent_at=CASE WHEN ?='sent' THEN now() ELSE sent_at END,next_attempt_at=now()+make_interval(secs=>?) WHERE id=?`, state, problem, m.Ambiguous, state, retry.Seconds(), m.ID).Error; err != nil {
				return err
			}
			if !forget {
				return nil
			}
			// Certainly not delivered: a later pass tells the recipient again.
			return tx.Exec("DELETE FROM qdt_backup_notify_notice WHERE outbox_id=?", m.ID).Error
		})
	}
	reason, err := backupNotifyObsolete(db, m)
	if err != nil {
		return false, true, errors.Join(err, finish("pending", "Prüfung vor dem Versand fehlgeschlagen.", time.Minute, false))
	}
	if reason != "" {
		return false, true, finish("canceled", reason, 0, true)
	}
	// Matrix recognizes the transaction. Mail is repeated once, with the same message
	// ID; afterwards a duplicate is worse than the message staying uncertain.
	if !strings.HasPrefix(m.Recipient, "matrix:") && m.Ambiguous > 1 {
		return false, true, finish("uncertain", errBackupNotifyAmbiguous.Error(), 0, false)
	}
	sendErr := send(ctx, db, m)
	if sendErr == nil {
		return true, true, finish("sent", "", 0, false)
	}
	var final errBackupNotifyFinal
	if errors.As(sendErr, &final) {
		return false, true, finish("failed", sendErr.Error(), 0, false)
	}
	if errors.Is(sendErr, errBackupNotifyAmbiguous) {
		if m.Ambiguous++; m.Ambiguous > 1 {
			return false, true, finish("uncertain", sendErr.Error(), 0, false)
		}
	}
	if m.Attempts >= backupNotifyAttempts {
		return false, true, finish("failed", sendErr.Error(), 0, true)
	}
	return false, true, finish("pending", sendErr.Error(), time.Duration(m.Attempts*m.Attempts)*2*time.Minute, false)
}

// backupNotifyObsolete checks a waiting message against its rule as it is now.
func backupNotifyObsolete(db *gorm.DB, m backupNotifyMessage) (string, error) {
	rules, err := backupNotifyLoad(db, "id=?", m.RuleID)
	if err != nil {
		return "", err
	}
	same := func(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
	switch {
	case len(rules) == 0 || !rules[0].Enabled:
		return "Benachrichtigung wurde gelöscht oder ausgeschaltet.", nil
	case !slices.Contains(rules[0].recipients(), m.Recipient):
		return "Empfänger wurde entfernt.", nil
	case rules[0].Scope != m.Scope || !same(rules[0].ClientID, m.ClientID) || !same(rules[0].SiteID, m.SiteID):
		return "Geltungsbereich wurde geändert.", nil
	case time.Since(m.CreatedAt) > 24*time.Hour:
		return "Nach 24 Stunden nicht mehr zugestellt.", nil
	}
	return backupNotifyBlocked(db, rules[0])
}

// backupNotifySend uses the mail server and the Matrix channels of the RMM.
func backupNotifySend(ctx context.Context, db *gorm.DB, m backupNotifyMessage) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	if raw, ok := strings.CutPrefix(m.Recipient, "matrix:"); ok {
		var channel matrixDeliveryChannel
		if err := db.Table("alerts_matrixchannel").Select("id,homeserver,room_id,token_key,enabled,send_resolved").Where("id=?", raw).Take(&channel).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errBackupNotifyFinal("Der Matrix-Kanal existiert nicht mehr.")
			}
			return errors.New("Matrix-Kanal nicht verfügbar.")
		}
		if !channel.Enabled {
			return errBackupNotifyFinal("Der Matrix-Kanal ist ausgeschaltet.")
		}
		if m.Kind == "resolved" && !channel.SendResolved {
			return errBackupNotifyFinal("Der Matrix-Kanal nimmt keine Entwarnungen an.")
		}
		var tokens []string
		if err := db.Table("core_globalkvstore").Where("name=?", channel.TokenKey).Limit(2).Pluck("value", &tokens).Error; err != nil {
			return errors.New("Bot-Token nicht verfügbar.")
		}
		if len(tokens) != 1 || strings.TrimSpace(tokens[0]) == "" {
			return errBackupNotifyFinal("Bot-Token fehlt, ist leer oder mehrdeutig.")
		}
		body := []rune(m.Subject + "\n\n" + m.Body)
		if len(body) > 12000 {
			body = body[:12000]
		}
		return sendMatrixMessage(ctx, http.DefaultClient, channel.Homeserver, channel.RoomID, strings.TrimSpace(tokens[0]), string(body), m.TransactionID)
	}
	core, err := readCore(db, false)
	if err != nil {
		return errors.New("Mail-Einstellungen nicht verfügbar.")
	}
	settings := coreMailSettings(core)
	if !settings.Configured() {
		return errors.New("Im RMM ist kein Mailserver eingerichtet.")
	}
	err = mailer.Send(ctx, settings, mailer.Message{Subject: m.Subject, Body: m.Body, Recipients: []string{m.Recipient}, MessageID: m.TransactionID})
	if errors.Is(err, mailer.ErrUnconfirmed) {
		return errBackupNotifyAmbiguous
	}
	if err != nil {
		// Answers of mail servers can contain credentials or recipients.
		return errors.New("Der Mailserver hat die Nachricht nicht angenommen.")
	}
	return nil
}
