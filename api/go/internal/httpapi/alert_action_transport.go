package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var alertActionMarker = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_.]*)\s*\}\}`)

// Agent-controlled values (hostname, logged-in user, ...) must not change the
// structure of the request: each encoder confines a value to its position.
var alertActionEncoders = map[string]func(string) string{
	// Percent-encodes every reserved character, valid in path and query alike.
	"pattern": func(value string) string { return strings.ReplaceAll(url.QueryEscape(value), "+", "%20") },
	// rest_headers is a JSON object; header values never carry CR/LF.
	"rest_headers": func(value string) string {
		return alertJSONEscape(strings.NewReplacer("\r", "", "\n", "").Replace(value))
	},
}

// alertJSONEscape escapes value for use inside a JSON string literal.
func alertJSONEscape(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded[1 : len(encoded)-1])
}

// alertActionEncoder returns the substitution encoder for a REST action field.
// A JSON body (object or array) gets JSON-escaped values; any other body is sent
// as one JSON string, where a value cannot add fields.
func alertActionEncoder(field, template string) func(string) string {
	if field == "rest_body" {
		if trimmed := strings.TrimSpace(template); strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			return alertJSONEscape
		}
		return nil
	}
	return alertActionEncoders[field]
}

func expandAlertActionText(text string, resolve ScriptValueResolver, encode func(string) string) (string, error) {
	var failure error
	result := alertActionMarker.ReplaceAllStringFunc(text, func(marker string) string {
		expression := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(marker, "{{"), "}}"))
		value, err := resolve(expression)
		if err != nil {
			failure = err
			return marker
		}
		if encode != nil {
			return encode(checkResultText(value))
		}
		return checkResultText(value)
	})
	return result, failure
}

func runAlertREST(ctx context.Context, action map[string]any) (taskRunnerOutput, error) {
	var out taskRunnerOutput
	target, err := url.Parse(checkResultText(action["pattern"]))
	if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Host == "" || target.User != nil {
		return out, errors.New("invalid REST action URL")
	}
	method := strings.ToUpper(checkResultText(action["rest_method"]))
	switch method {
	case "GET", "POST", "PUT", "DELETE", "PATCH":
	default:
		return out, errors.New("invalid REST action method")
	}
	headers := map[string]string{}
	rawHeaders := strings.TrimSpace(checkResultText(action["rest_headers"]))
	if rawHeaders != "" && json.Unmarshal([]byte(rawHeaders), &headers) != nil {
		return out, errors.New("invalid REST action headers")
	}
	var body []byte
	if method != "GET" && method != "DELETE" {
		raw := checkResultText(action["rest_body"])
		var value any
		if json.Unmarshal([]byte(raw), &value) != nil {
			value = raw
		}
		body, err = json.Marshal(value)
		if err != nil {
			return out, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	// Redirects must not forward administrator-configured credentials to a new URL.
	client := publicHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	start := time.Now()
	response, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return out, err
	}
	out.Stdout = strings.ReplaceAll(string(data), "\x00", "")
	out.Retcode = int64(response.StatusCode)
	out.ExecutionTime = time.Since(start).Seconds()
	return out, nil
}

type actionOutput struct{ bytes.Buffer }

func (w *actionOutput) Write(p []byte) (int, error) {
	count := len(p)
	if remaining := (1 << 20) - w.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = w.Buffer.Write(p)
	}
	return count, nil
}

func runAlertServerScript(ctx context.Context, c *alertActionClaim) (taskRunnerOutput, error) {
	out := taskRunnerOutput{}
	if !c.ServerEnabled {
		return taskRunnerOutput{Retcode: 1, Stderr: "Error: this feature is disabled"}, nil
	}
	script, err := os.CreateTemp("", "qdt-alert-*")
	if err != nil {
		return out, err
	}
	defer os.Remove(script.Name())
	if _, err = script.WriteString(strings.ReplaceAll(c.Code, "\r\n", "\n")); err != nil {
		script.Close()
		return out, err
	}
	if err = script.Close(); err != nil {
		return out, err
	}
	if err = os.Chmod(script.Name(), 0500); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
	defer cancel()
	// Execute the administrator's shebang directly; never evaluate arguments as shell text.
	cmd := exec.CommandContext(ctx, script.Name(), c.Args...)
	cmd.WaitDelay = time.Second
	cmd.Env = os.Environ()
	for _, value := range c.Env {
		key, _, valid := strings.Cut(value, "=")
		if !valid || key == "" || strings.ContainsRune(value, 0) {
			return out, errors.New("invalid script environment")
		}
		cmd.Env = append(cmd.Env, value)
	}
	var stdout, stderr actionOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err = cmd.Run()
	out.ExecutionTime = time.Since(start).Seconds()
	out.Stdout = strings.ReplaceAll(stdout.String(), "\x00", "")
	out.Stderr = strings.ReplaceAll(stderr.String(), "\x00", "")
	if ctx.Err() != nil {
		out.Retcode = 98
		out.Stderr = "Error: script execution timed out or was cancelled."
		return out, nil
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			out.Retcode = int64(exit.ExitCode())
		} else {
			out.Retcode = 99
			out.Stderr = "Error: server script could not be executed."
		}
	}
	return out, nil
}
