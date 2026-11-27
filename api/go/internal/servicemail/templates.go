package servicemail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type MessageTemplate struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Language  string   `json:"language"`
	Body      string   `json:"body"`
	Variables []string `json:"variables"`
}

var TemplateName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,511}$`)
var TemplateLanguage = regexp.MustCompile(`^[a-z]{2,3}(?:_[A-Z]{2})?$`)
var ContentSID = regexp.MustCompile(`^HX[0-9a-fA-F]{32}$`)
var placeholder = regexp.MustCompile(`\{\{([1-9][0-9]?)\}\}`)

func templateVariables(body string) ([]string, bool) {
	seen := map[string]bool{}
	for _, v := range placeholder.FindAllStringSubmatch(body, -1) {
		seen[v[1]] = true
	}
	if strings.Contains(placeholder.ReplaceAllString(body, ""), "{{") {
		return nil, false
	}
	keys := []string{}
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { a, _ := strconv.Atoi(keys[i]); b, _ := strconv.Atoi(keys[j]); return a < b })
	if len(keys) > 20 {
		return nil, false
	}
	for i, k := range keys {
		if k != strconv.Itoa(i+1) {
			return nil, false
		}
	}
	return keys, true
}
func RenderTemplate(t MessageTemplate, values map[string]string) (string, error) {
	if len(values) != len(t.Variables) {
		return "", errors.New("template variables do not match")
	}
	for _, k := range t.Variables {
		v, ok := values[k]
		if !ok || strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > 500 || strings.ContainsAny(v, "\x00\r\n\t") || strings.Contains(v, "{{") {
			return "", errors.New("invalid template variable")
		}
	}
	body := placeholder.ReplaceAllStringFunc(t.Body, func(s string) string { return values[placeholder.FindStringSubmatch(s)[1]] })
	if utf8.RuneCountInString(body) > 4096 {
		return "", errors.New("template too long")
	}
	return body, nil
}
func (t *TwilioWhatsApp) contentGet(ctx context.Context, p string, out any) error {
	if t.Validate() != nil {
		return errors.New("Twilio unavailable")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://content.twilio.com/v1/"+p, nil)
	req.SetBasicAuth(t.SID, t.AuthToken)
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return errors.New("template catalog unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2*1024*1024)).Decode(out) != nil {
		return errors.New("template catalog unavailable")
	}
	return nil
}

type twilioContent struct {
	Approval struct {
		Status string `json:"status"`
	} `json:"approval_requests"`
	SID      string `json:"sid"`
	Account  string `json:"account_sid"`
	Name     string `json:"friendly_name"`
	Language string `json:"language"`
	Types    map[string]struct {
		Body string `json:"body"`
	} `json:"types"`
}

func (t *TwilioWhatsApp) Templates(ctx context.Context) ([]MessageTemplate, bool, error) {
	var data struct {
		Contents []twilioContent `json:"contents"`
		Meta     struct {
			Next string `json:"next_page_url"`
		} `json:"meta"`
	}
	if err := t.contentGet(ctx, "ContentAndApprovals?PageSize=100", &data); err != nil {
		return nil, false, err
	}
	result := []MessageTemplate{}
	for _, v := range data.Contents {
		if v.Approval.Status != "approved" || v.Account != t.SID || !ContentSID.MatchString(v.SID) || len(v.Types) != 1 {
			continue
		}
		text, ok := v.Types["twilio/text"]
		keys, valid := templateVariables(text.Body)
		if !ok || !valid || text.Body == "" || !TemplateLanguage.MatchString(v.Language) {
			continue
		}
		result = append(result, MessageTemplate{v.SID, v.Name, v.Language, text.Body, keys})
	}
	return result, data.Meta.Next != "", nil
}
func (t *TwilioWhatsApp) ApprovedTemplate(ctx context.Context, id string) (MessageTemplate, error) {
	if !ContentSID.MatchString(id) {
		return MessageTemplate{}, errors.New("invalid template")
	}
	var v twilioContent
	if err := t.contentGet(ctx, "Content/"+id, &v); err != nil {
		return MessageTemplate{}, err
	}
	var approval struct {
		SID      string `json:"sid"`
		Account  string `json:"account_sid"`
		WhatsApp struct {
			Status string `json:"status"`
		} `json:"whatsapp"`
	}
	if err := t.contentGet(ctx, "Content/"+id+"/ApprovalRequests", &approval); err != nil {
		return MessageTemplate{}, err
	}
	text, ok := v.Types["twilio/text"]
	keys, valid := templateVariables(text.Body)
	if v.SID != id || v.Account != t.SID || approval.SID != id || approval.Account != t.SID || approval.WhatsApp.Status != "approved" || len(v.Types) != 1 || !ok || !valid || text.Body == "" || !TemplateLanguage.MatchString(v.Language) {
		return MessageTemplate{}, errors.New("only approved text templates are supported")
	}
	return MessageTemplate{id, v.Name, v.Language, text.Body, keys}, nil
}
func (t *TwilioWhatsApp) SendTemplate(ctx context.Context, to string, tpl MessageTemplate, values map[string]string) (string, error) {
	if !WhatsAppNumber.MatchString(to) || !ContentSID.MatchString(tpl.ID) {
		return "", errors.New("invalid template recipient")
	}
	if _, err := RenderTemplate(tpl, values); err != nil {
		return "", err
	}
	data, _ := json.Marshal(values)
	return t.sendForm(ctx, url.Values{"From": {t.From}, "To": {to}, "ContentSid": {tpl.ID}, "ContentVariables": {string(data)}})
}

type metaTemplate struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Language   string `json:"language"`
	Status     string `json:"status"`
	Components []struct {
		Type   string `json:"type"`
		Format string `json:"format"`
		Text   string `json:"text"`
	} `json:"components"`
}

func (w *WhatsApp) Templates(ctx context.Context) ([]MessageTemplate, bool, error) {
	if w.Validate() != nil || !WhatsAppID.MatchString(w.BusinessID) {
		return nil, false, errors.New("WhatsApp Business Account ID is required")
	}
	// Bind the catalog to the configured sender rather than another WABA visible to the token.
	phoneReq, _ := http.NewRequestWithContext(ctx, "GET", "https://graph.facebook.com/"+w.Version+"/"+w.BusinessID+"/phone_numbers?limit=100&fields=id", nil)
	phoneReq.Header.Set("Authorization", "Bearer "+w.Token)
	phoneRes, phoneErr := providerHTTP(w.Client).Do(phoneReq)
	if phoneErr != nil {
		return nil, false, errors.New("WhatsApp sender account unavailable")
	}
	var phones struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	phoneErr = json.NewDecoder(io.LimitReader(phoneRes.Body, 65536)).Decode(&phones)
	phoneRes.Body.Close()
	bound := false
	for _, phone := range phones.Data {
		if phone.ID == w.PhoneID {
			bound = true
		}
	}
	if phoneErr != nil || phoneRes.StatusCode != 200 || !bound {
		return nil, false, errors.New("WhatsApp sender does not belong to template account")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://graph.facebook.com/"+w.Version+"/"+w.BusinessID+"/message_templates?limit=100&fields=id,name,language,status,components", nil)
	req.Header.Set("Authorization", "Bearer "+w.Token)
	res, err := providerHTTP(w.Client).Do(req)
	if err != nil {
		return nil, false, errors.New("template catalog unavailable")
	}
	defer res.Body.Close()
	var data struct {
		Data   []metaTemplate `json:"data"`
		Paging struct {
			Next string `json:"next"`
		} `json:"paging"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2*1024*1024)).Decode(&data) != nil {
		return nil, false, errors.New("template catalog unavailable")
	}
	result := []MessageTemplate{}
	for _, v := range data.Data {
		if v.Status != "APPROVED" || !TemplateName.MatchString(v.Name) || !TemplateLanguage.MatchString(v.Language) {
			continue
		}
		body, valid := "", true
		for _, c := range v.Components {
			if c.Type == "BODY" {
				body = c.Text
			} else if c.Type == "FOOTER" {
				if strings.Contains(c.Text, "{{") {
					valid = false
				}
			} else {
				valid = false
			}
		}
		keys, ok := templateVariables(body)
		if valid && ok && body != "" {
			result = append(result, MessageTemplate{v.Name + ":" + v.Language, v.Name, v.Language, body, keys})
		}
	}
	return result, data.Paging.Next != "", nil
}
func (w *WhatsApp) ApprovedTemplate(ctx context.Context, id string) (MessageTemplate, error) {
	list, _, err := w.Templates(ctx)
	if err != nil {
		return MessageTemplate{}, err
	}
	for _, v := range list {
		if v.ID == id {
			return v, nil
		}
	}
	return MessageTemplate{}, errors.New("approved text template unavailable")
}
func (w *WhatsApp) SendTemplate(ctx context.Context, to string, tpl MessageTemplate, values map[string]string) (string, error) {
	if !WhatsAppID.MatchString(to) || !TemplateName.MatchString(tpl.Name) || !TemplateLanguage.MatchString(tpl.Language) {
		return "", errors.New("invalid template recipient")
	}
	if _, err := RenderTemplate(tpl, values); err != nil {
		return "", err
	}
	components := []any{}
	if len(tpl.Variables) > 0 {
		params := []any{}
		for _, key := range tpl.Variables {
			params = append(params, map[string]string{"type": "text", "text": values[key]})
		}
		components = append(components, map[string]any{"type": "body", "parameters": params})
	}
	return w.sendPayload(ctx, map[string]any{"messaging_product": "whatsapp", "to": to, "type": "template", "template": map[string]any{"name": tpl.Name, "language": map[string]string{"code": tpl.Language}, "components": components}})
}
