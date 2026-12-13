package servicemail

import (
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Sender verification results stored with inbound mail.
const (
	VerifyPass    = "pass"
	VerifyFail    = "fail"
	VerifyUnknown = "unknown"
)

// SenderVerification checks the From domain against the Authentication-Results
// header stamped by our own receiving server (authservID). Headers carrying any
// other authserv-id are ignored, since a sender can add them freely. Only the
// topmost header with our id counts: the receiving server prepends its own and
// must remove copies with its id (RFC 8601 section 5).
//
// Verified means dmarc=pass, or dkim=pass with a signing domain that shares the
// organizational domain (public suffix list) with the From domain.
//
// exchange marks a Microsoft 365 mailbox: Exchange Online stamps the header
// without an authserv-id, so there the topmost id-less header is ours, and
// X-MS-Exchange-Organization-AuthAs: Internal (stripped by Exchange from
// external mail) counts as verified.
func (m Message) SenderVerification(authservID string, exchange bool) string {
	authservID = strings.TrimSpace(authservID)
	if authservID == "" {
		return VerifyUnknown
	}
	from := mailDomain(m.From.EmailAddress.Address)
	for _, h := range m.Headers {
		if exchange && strings.EqualFold(h.Name, "X-MS-Exchange-Organization-AuthAs") && strings.EqualFold(strings.TrimSpace(h.Value), "Internal") && from != "" {
			return VerifyPass
		}
	}
	for _, h := range m.Headers {
		if !strings.EqualFold(h.Name, "Authentication-Results") {
			continue
		}
		id, results := parseAuthResults(h.Value)
		if !strings.EqualFold(id, authservID) && !(exchange && id == "") {
			continue
		}
		if from == "" {
			return VerifyFail
		}
		for _, r := range results {
			if r.result != "pass" {
				continue
			}
			switch r.method {
			case "dmarc":
				if d := r.props["header.from"]; d == "" || alignedDomain(d, from) {
					return VerifyPass
				}
			case "dkim":
				d := r.props["header.d"]
				if d == "" {
					d = mailDomain(r.props["header.i"])
				}
				if d != "" && alignedDomain(d, from) {
					return VerifyPass
				}
			}
		}
		return VerifyFail
	}
	return VerifyUnknown
}

type authResult struct {
	method, result string
	props          map[string]string
}

// parseAuthResults returns the authserv-id ("" when the header starts with a
// result, as Exchange Online writes it) and the method results.
func parseAuthResults(value string) (string, []authResult) {
	var plain strings.Builder
	depth, quoted := 0, false
	for _, r := range value {
		switch {
		case r == '"' && depth == 0:
			quoted = !quoted
		case r == '(' && !quoted:
			depth++
			continue
		case r == ')' && !quoted && depth > 0:
			depth--
			continue
		}
		if depth == 0 && r != '"' {
			plain.WriteRune(r)
		}
	}
	parts := strings.Split(plain.String(), ";")
	id := ""
	if first := strings.Fields(parts[0]); len(first) > 0 && !strings.Contains(first[0], "=") {
		id = first[0]
		parts = parts[1:]
	}
	var out []authResult
	for _, part := range parts {
		fields := strings.Fields(strings.ToLower(part))
		if len(fields) == 0 {
			continue
		}
		method, result, ok := strings.Cut(fields[0], "=")
		if !ok {
			continue
		}
		method, _, _ = strings.Cut(method, "/")
		r := authResult{method: method, result: result, props: map[string]string{}}
		for _, f := range fields[1:] {
			if k, v, ok := strings.Cut(f, "="); ok {
				r.props[k] = v
			}
		}
		out = append(out, r)
	}
	return id, out
}

func mailDomain(address string) string {
	at := strings.LastIndex(address, "@")
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address[at+1:])), ".")
}

func alignedDomain(a, b string) bool {
	a, b = strings.TrimSuffix(strings.ToLower(a), "."), strings.TrimSuffix(strings.ToLower(b), ".")
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	orgA, errA := publicsuffix.EffectiveTLDPlusOne(a)
	orgB, errB := publicsuffix.EffectiveTLDPlusOne(b)
	return errA == nil && errB == nil && orgA == orgB
}
