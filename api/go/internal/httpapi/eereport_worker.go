package httpapi

// Report templates run in a short-lived child process: gonja has no CPU,
// memory or recursion limits, and a recursive include or macro ends in a
// fatal stack overflow that would otherwise take down the whole API.
// The child gets no environment (no DSN or keys), only the template, its
// data and the report templates it may include.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/nikolalohinski/gonja/v2/loaders"
	"gorm.io/gorm"
)

const eeRenderWorkerEnv = "QDT_EE_RENDER_WORKER"

// Any binary importing this package can serve as the render worker.
func init() {
	if os.Getenv(eeRenderWorkerEnv) == "1" {
		os.Exit(eeRenderWorker(os.Stdin, os.Stdout))
	}
}

type eeRenderJob struct {
	Source    string            `json:"source"`
	Data      map[string]any    `json:"data"`
	Templates map[string]string `json:"templates"`
}

type eeRenderResult struct {
	HTML  string `json:"html"`
	Error string `json:"error,omitempty"`
}

var eeRenderTimeout = 30 * time.Second

// eeRender renders in the worker process.
func eeRender(db *gorm.DB, source string, data map[string]any) (string, error) {
	templates := map[string]string{}
	for _, table := range []struct{ name, column string }{{"reporting_reporttemplate", "template_md"}, {"reporting_reporthtmltemplate", "html"}} {
		var rows []struct{ Name, Body string }
		if err := db.Table(table.name).Select("name, " + table.column + " AS body").Scan(&rows).Error; err != nil {
			return "", err
		}
		for _, row := range rows {
			templates[row.Name] = row.Body // base templates win, as in db_template_loader
		}
	}
	job, err := json.Marshal(eeRenderJob{Source: source, Data: eeWire(data).(map[string]any), Templates: templates})
	if err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), eeRenderTimeout)
	defer cancel()
	cmd := osexec.CommandContext(ctx, exe) // init() turns it into the worker before main or test flags run
	cmd.Env = []string{eeRenderWorkerEnv + "=1"}
	if zoneinfo := os.Getenv("ZONEINFO"); zoneinfo != "" {
		cmd.Env = append(cmd.Env, "ZONEINFO="+zoneinfo)
	}
	cmd.Stdin = strings.NewReader(string(job))
	var stdout strings.Builder
	cmd.Stdout = &stdout
	runErr := cmd.Run()
	var result eeRenderResult
	if json.Unmarshal([]byte(stdout.String()), &result) != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("report rendering exceeded %s", eeRenderTimeout)
		}
		return "", fmt.Errorf("report rendering failed or exceeded its limits (%v)", runErr)
	}
	if result.Error != "" {
		return "", errors.New(result.Error)
	}
	return result.HTML, nil
}

func eeRenderWorker(in io.Reader, out io.Writer) int {
	runtime.GOMAXPROCS(1)
	debug.SetMemoryLimit(512 << 20)
	debug.SetMaxStack(64 << 20)
	eeLimitWorkerMemory()
	var job eeRenderJob
	decoder := json.NewDecoder(io.LimitReader(in, 256<<20))
	decoder.UseNumber()
	result := eeRenderResult{}
	if err := decoder.Decode(&job); err != nil {
		result.Error = "invalid render job"
	} else if html, err := eeRenderTemplate(job.Source, eeUnwire(job.Data).(map[string]any), job.Templates); err != nil {
		result.Error = err.Error()
	} else {
		result.HTML = html
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return 1
	}
	return 0
}

// eeCountingLoader bounds include/extends/import loads per render.
type eeCountingLoader struct {
	inner loaders.Loader
	reads *int
}

func (l eeCountingLoader) Read(name string) (io.Reader, error) {
	if *l.reads++; *l.reads > 64 {
		return nil, errors.New("too many template includes (recursive include?)")
	}
	return l.inner.Read(name)
}

func (l eeCountingLoader) Resolve(name string) (string, error) { return l.inner.Resolve(name) }
func (l eeCountingLoader) Inherit(from string) (loaders.Loader, error) {
	inner, err := l.inner.Inherit(from)
	if err != nil {
		return nil, err
	}
	return eeCountingLoader{inner, l.reads}, nil
}

// eeWire encodes template data for the worker; datetimes keep their type.
func eeWire(value any) any {
	switch v := value.(type) {
	case eeDatetime:
		return map[string]any{"__qdt_datetime__": v.t.Format(time.RFC3339Nano), "naive": v.naive}
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = eeWire(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = eeWire(item)
		}
		return out
	}
	return value
}

func eeUnwire(value any) any {
	switch v := value.(type) {
	case json.Number:
		return eeFromJSON(v)
	case map[string]any:
		if s, ok := v["__qdt_datetime__"].(string); ok && len(v) == 2 {
			t, _ := time.Parse(time.RFC3339Nano, s)
			naive, _ := v["naive"].(bool)
			return eeDatetime{t: t, naive: naive}
		}
		for k, item := range v {
			v[k] = eeUnwire(item)
		}
	case []any:
		for i, item := range v {
			v[i] = eeUnwire(item)
		}
	}
	return value
}
