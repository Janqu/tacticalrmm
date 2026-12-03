package httpapi

import (
	"encoding/json"
	"slices"
	"time"
	"unicode/utf8"
)

// backupControlOptions are the profile options of the controller. A missing
// upload_mbit or window follows the settings of the client; 0 means unlimited, and a
// window that ends when it starts lasts around the clock.
type backupControlOptions struct {
	AlertNoSuccessDays int                      `json:"alert_no_success_days"`
	ValidateAfter      bool                     `json:"validate_after"`
	Includes           []string                 `json:"includes"`
	OnError            *backupControlOnError    `json:"on_error,omitempty"`
	Compression        string                   `json:"compression"`
	Parallel           int                      `json:"parallel"`
	UploadMbit         *int                     `json:"upload_mbit,omitempty"`
	Window             *backupControlWindow     `json:"window"`
	Start              *backupControlStart      `json:"start,omitempty"`
	Rerun              *backupControlRerunLimit `json:"rerun,omitempty"`
}
type backupControlOnError struct {
	SkipUnreadable *bool `json:"skip_unreadable,omitempty"`
	Retries        int   `json:"retries"`
	RetrySeconds   int   `json:"retry_seconds"`
}
type backupControlWindow struct {
	Start    string `json:"from"`
	End      string `json:"to"`
	Timezone string `json:"timezone"`
}
type backupControlStart struct {
	RandomDelayMinutes int  `json:"random_delay_minutes"`
	RequireACPower     bool `json:"require_ac_power"`
}
type backupControlRerunLimit struct {
	Count   int `json:"count"`
	Minutes int `json:"minutes"`
}

func backupTimezone(name string) bool {
	_, err := time.LoadLocation(name)
	return err == nil && name != "" && name != "Local" && len(name) <= 64
}

func (w *backupControlWindow) valid() bool {
	return w == nil || backupPlanTime.MatchString(w.Start) && backupPlanTime.MatchString(w.End) && backupTimezone(w.Timezone)
}

// valid applies the controller's limits, so that no device fails on them later.
func (o *backupControlOptions) valid() bool {
	if o == nil {
		return true
	}
	if o.AlertNoSuccessDays < 0 || o.AlertNoSuccessDays > 365 || o.Parallel < 0 || o.Parallel > 16 || o.UploadMbit != nil && (*o.UploadMbit < 0 || *o.UploadMbit > 100000) || !o.Window.valid() || !slices.Contains([]string{"", "none", "normal", "high"}, o.Compression) || len(o.Includes) > 200 {
		return false
	}
	if slices.ContainsFunc(o.Includes, func(e string) bool { return !backupPlanText(e, 4000) || utf8.RuneCountInString(e) > 1000 }) {
		return false
	}
	if e := o.OnError; e != nil && (e.Retries < 0 || e.Retries > 10 || e.RetrySeconds < 10 || e.RetrySeconds > 3600) {
		return false
	}
	if s := o.Start; s != nil && (s.RandomDelayMinutes < 0 || s.RandomDelayMinutes > 240) {
		return false
	}
	return o.Rerun == nil || o.Rerun.Count >= 0 && o.Rerun.Count <= 5 && o.Rerun.Minutes >= 5 && o.Rerun.Minutes <= 240
}

// resolve fills in the settings of the client. nil means that nothing is to be sent.
func (o *backupControlOptions) resolve(s backupControlSettings) *backupControlOptions {
	out := backupControlOptions{}
	if o != nil {
		out = *o
	}
	if out.UploadMbit == nil && s.UploadMbit > 0 {
		out.UploadMbit = &s.UploadMbit
	}
	if out.Window == nil {
		out.Window = s.Window
	}
	if o == nil && out.UploadMbit == nil && out.Window == nil {
		return nil
	}
	return &out
}

// needs lists the capabilities without which a device would back up something else.
func (o *backupControlOptions) needs() []string {
	var out []string
	if o != nil && len(o.Includes) > 0 {
		out = append(out, "control_includes")
	}
	if o != nil && o.OnError != nil && o.OnError.SkipUnreadable != nil && !*o.OnError.SkipUnreadable {
		out = append(out, "control_on_error")
	}
	return out
}

func sameBackupOptions(a, b *backupControlOptions) bool {
	left, _ := json.Marshal(a.full())
	right, _ := json.Marshal(b.full())
	return string(left) == string(right)
}

// full answers every option with its default, so that an interface can tell which exist.
func (o *backupControlOptions) full() *backupControlOptions {
	out, yes, zero := backupControlOptions{}, true, 0
	if o != nil {
		out = *o
	}
	if out.Includes == nil {
		out.Includes = []string{}
	}
	if out.OnError == nil {
		out.OnError = &backupControlOnError{RetrySeconds: 30}
	}
	if out.OnError.SkipUnreadable == nil {
		e := *out.OnError
		e.SkipUnreadable = &yes
		out.OnError = &e
	}
	if out.Compression == "" {
		out.Compression = "normal"
	}
	if out.UploadMbit == nil {
		out.UploadMbit = &zero
	}
	if out.Start == nil {
		out.Start = &backupControlStart{}
	}
	if out.Rerun == nil {
		out.Rerun = &backupControlRerunLimit{Minutes: 30}
	}
	return &out
}

func (p *backupControlProfile) fillOptions() { p.Options = p.Options.full() }
