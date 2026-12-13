package httpapi

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"gorm.io/gorm"
)

func alertMailMessage(tx *gorm.DB, m alertMailContext, recovery bool) (mailer.Message, error) {
	var message mailer.Message
	if m.prefix == "snmp" {
		message.Subject = checkResultText(m.source["notification_client_name"]) + " - " + checkResultText(m.source["name"])
		message.Body = checkResultText(m.alert["message"])
		message.From = checkResultText(m.template["email_from"])
		for _, recipient := range checkResultArray(m.template["email_recipients"]) {
			message.Recipients = append(message.Recipients, checkResultText(recipient))
		}
		return message, nil
	}

	site, err := readRow(tx, "clients_site", int64(checkResultInt(m.agent["site_id"])), false)
	if err != nil {
		return message, err
	}
	client, err := readRow(tx, "clients_client", int64(checkResultInt(site["client_id"])), false)
	if err != nil {
		return message, err
	}
	if m.source["sensor"] == true {
		base := fmt.Sprintf("%s, %s, %s - Sensor", client["name"], site["name"], m.agent["hostname"])
		message.Subject = base + " Failed"
		if recovery {
			message.Subject = base + " Resolved"
		}
		message.Body = checkResultText(m.alert["message"])
		message.From = checkResultText(m.template["email_from"])
		for _, value := range checkResultArray(m.template["email_recipients"]) {
			message.Recipients = append(message.Recipients, checkResultText(value))
		}
		return message, nil
	}
	if m.prefix == "agent" {
		return availabilityMailMessage(m, checkResultText(client["name"]), checkResultText(site["name"]), recovery), nil
	}
	table, column := "checks_checkresult", "assigned_check_id"
	name := checkResultText(m.source["name"])
	if m.prefix == "task" {
		table, column = "autotasks_taskresult", "task_id"
	} else {
		var scriptName *string
		if id := int64(checkResultInt(m.source["script_id"])); id > 0 {
			script, err := readRow(tx, "scripts_script", id, false)
			if err != nil {
				return message, err
			}
			value := checkResultText(script["name"])
			scriptName = &value
		}
		name, err = checkDescription(m.source, scriptName)
		if err != nil {
			return message, err
		}
		if m.source["agent_id"] == nil {
			policy, err := readRow(tx, "automation_policy", int64(checkResultInt(m.source["policy_id"])), false)
			if err != nil {
				return message, err
			}
			name = checkResultText(policy["name"]) + " - " + name
		}
	}
	var id int64
	res := tx.Table(table).Select("id").Where("agent_id=? AND "+column+"=?", m.agent["id"], m.source["id"]).Limit(1).Scan(&id)
	if res.Error != nil {
		return message, res.Error
	}
	if res.RowsAffected == 0 {
		return message, gorm.ErrRecordNotFound
	}
	result, err := readRow(tx, table, id, false)
	if err != nil {
		return message, err
	}
	base := fmt.Sprintf("%s, %s, %s - %s", client["name"], site["name"], m.agent["hostname"], name)
	message.Subject = base + " Failed"
	if recovery {
		message.Subject = base + " Resolved"
	}
	message.Body, err = alertMailBody(m.prefix, base, message.Subject, m.source, result, m.agent, recovery)
	if err != nil {
		return message, err
	}
	message.From = checkResultText(m.template["email_from"])
	for _, value := range checkResultArray(m.template["email_recipients"]) {
		message.Recipients = append(message.Recipients, checkResultText(value))
	}
	return message, nil
}

func pythonMailText(value any) string {
	if value == nil {
		return "None"
	}
	return fmt.Sprint(value)
}

func alertMailBody(prefix, base, subject string, source, result, agent map[string]any, recovery bool) (string, error) {
	if prefix == "task" || (!recovery && source["check_type"] == "script") {
		return fmt.Sprintf("%s - Return code: %s\nStdout:%s\nStderr: %s", subject, pythonMailText(result["retcode"]), pythonMailText(result["stdout"]), pythonMailText(result["stderr"])), nil
	}
	if recovery {
		return base + " is now back to normal", nil
	}
	threshold := ""
	for _, field := range []struct{ key, label string }{{"warning_threshold", "Warning"}, {"error_threshold", "Error"}} {
		if value := source[field.key]; value != nil && fmt.Sprint(value) != "0" {
			threshold += " " + field.label + " Threshold: " + fmt.Sprint(value) + "%"
		}
	}
	switch source["check_type"] {
	case "diskspace":
		for _, value := range checkResultArray(agent["disks"]) {
			disk, ok := value.(map[string]any)
			if !ok || disk["device"] != source["disk"] {
				continue
			}
			percent, err := strconv.ParseFloat(fmt.Sprint(disk["percent"]), 64)
			if err != nil {
				break
			}
			return fmt.Sprintf("%s - Free: %s%%, %s", subject, strconv.FormatFloat(100-percent, 'f', -1, 64), threshold), nil
		}
		return subject + " - Disk " + pythonMailText(source["disk"]) + " does not exist", nil
	case "ping":
		return checkResultText(result["more_info"]), nil
	case "winsvc":
		return subject + " - Status: " + pythonMailText(result["more_info"]), nil
	case "memory", "cpuload":
		history := checkResultArray(result["history"])
		if len(history) == 0 {
			return "", errors.New("empty utilization history")
		}
		total := 0.0
		for _, value := range history {
			n, err := strconv.ParseFloat(fmt.Sprint(value), 64)
			if err != nil {
				return "", err
			}
			total += n
		}
		label := "CPU utilization"
		if source["check_type"] == "memory" {
			label = "memory usage"
		}
		return fmt.Sprintf("%s - Average %s: %d%%, %s", subject, label, int(total/float64(len(history))), threshold), nil
	case "eventlog":
		body := "Event ID " + pythonMailText(source["event_id"])
		if text := checkResultText(source["event_source"]); text != "" {
			body += ", source " + text
		}
		if text := checkResultText(source["event_message"]); text != "" {
			body += ", containing string " + text
		}
		body += " was found in the " + pythonMailText(source["log_name"]) + " log\n\n"
		details, _ := result["extra_details"].(map[string]any)
		for _, value := range checkResultArray(details["log"]) {
			row, _ := value.(map[string]any)
			if text := checkResultText(row["message"]); text != "" {
				body += text + "\n"
			}
		}
		return body, nil
	}
	return "", nil
}
