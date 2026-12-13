package deploy

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func renderCompose(t *testing.T, extraEnv map[string]string, args ...string) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal("Docker CLI with Compose is required for this configuration test")
	}
	dotenv := filepath.Join(t.TempDir(), "synthetic.env")
	keys := []string{"POSTGRES_ADMIN_PASSWORD", "POSTGRES_PASSWORD", "NATS_PASSWORD", "API_SECRET_KEY", "BOOTSTRAP_ADMIN_PASSWORD", "REDIS_PASSWORD"}
	lines := make([]string, len(keys))
	for i, key := range keys {
		lines[i] = key + "=local-contract-only"
	}
	if err := os.WriteFile(dotenv, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	base := []string{"compose", "--env-file", dotenv, "--project-directory", root, "-f", filepath.Join(root, "compose.yaml")}
	cmd := exec.Command(docker, append(base, args...)...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "COMPOSE_DISABLE_ENV_FILE=1"}
	for key, value := range extraEnv {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Compose configuration rendering failed: %v: %s", err, strings.TrimSpace(string(output)))
	}
	return string(output)
}

func composeConfig(t *testing.T, extraEnv map[string]string, files ...string) map[string]any {
	t.Helper()
	args := []string{"--profile", "jobs", "--profile", "remote-proxy"}
	for _, file := range files {
		args = append(args, "-f", file)
	}
	args = append(args, "config", "--format", "json")
	var config map[string]any
	if err := json.Unmarshal([]byte(renderCompose(t, extraEnv, args...)), &config); err != nil {
		t.Fatal(err)
	}
	return config
}

func object(t *testing.T, value any) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected object, got %T", value)
	}
	return result
}

func TestComposeJobsContract(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	services := object(t, composeConfig(t, nil)["services"])
	jobs, api := object(t, services["jobs"]), object(t, services["api"])
	defaults := strings.Fields(renderCompose(t, nil, "config", "--services"))
	if slices.Contains(defaults, "jobs") || !slices.Contains(defaults, "api") {
		t.Fatalf("jobs profile leaked into default services: %v", defaults)
	}
	for key, want := range map[string]any{
		"profiles": []any{"jobs"}, "entrypoint": []any{"/app/qdt-rmm-jobs"},
		"command": []any{"--job", "prune-snmp-readings", "--dry-run"}, "restart": "no",
	} {
		if fmt.Sprint(jobs[key]) != fmt.Sprint(want) {
			t.Fatalf("jobs %s: got %v want %v", key, jobs[key], want)
		}
	}
	if object(t, object(t, jobs["depends_on"])["api"])["condition"] != "service_healthy" || jobs["ports"] != nil {
		t.Fatal("jobs dependency or port exposure changed")
	}
	for name, raw := range services {
		depends, _ := object(t, raw)["depends_on"].(map[string]any)
		if name != "jobs" && depends["jobs"] != nil {
			t.Fatalf("%s depends on opt-in jobs service", name)
		}
	}
	if jobs["image"] != api["image"] || fmt.Sprint(jobs["build"]) != fmt.Sprint(api["build"]) {
		t.Fatal("jobs no longer shares the API image")
	}
	jobEnv, apiEnv := object(t, jobs["environment"]), object(t, api["environment"])
	for _, key := range []string{"DATABASE_URL", "NATS_URL", "NATS_USER", "NATS_PASSWORD"} {
		if jobEnv[key] != apiEnv[key] {
			t.Fatalf("jobs %s differs from API", key)
		}
	}
	for _, env := range []map[string]any{apiEnv, jobEnv} {
		for _, key := range []string{"QDT_EMAIL_DELIVERIES_ENABLED", "QDT_MATRIX_DELIVERIES_ENABLED"} {
			if env[key] != "false" {
				t.Fatalf("%s enabled in Compose contract", key)
			}
		}
	}

	mounts := object(t, services["db"])["volumes"].([]any)
	actual := []string{}
	for _, raw := range mounts {
		volume := object(t, raw)
		if strings.HasPrefix(volume["target"].(string), "/docker-entrypoint-initdb.d/") {
			if volume["type"] != "bind" || volume["read_only"] != true {
				t.Fatalf("unsafe migration mount: %v", volume)
			}
			actual = append(actual, volume["source"].(string)+"|"+volume["target"].(string))
		}
	}
	migrations, err := filepath.Glob(filepath.Join(root, "api/go/migrations/*.sql"))
	if err != nil || len(migrations) == 0 {
		t.Fatal("no migrations found", err)
	}
	expectedSources := append([]string{filepath.Join(root, "docker/qdt-rmm/000-role.sh")}, migrations...)
	expectedSources = append(expectedSources, filepath.Join(root, "docker/qdt-rmm/999-grants.sql"))
	expected := make([]string, len(expectedSources))
	for i, source := range expectedSources {
		expected[i] = source + "|/docker-entrypoint-initdb.d/" + filepath.Base(source)
	}
	if fmt.Sprint(actual) != fmt.Sprint(expected) {
		t.Fatalf("database init mounts differ:\n got %v\nwant %v", actual, expected)
	}

	dockerfile, err := os.ReadFile(filepath.Join(root, "api/go/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	content := strings.ReplaceAll(string(dockerfile), "\\\n", " ")
	runtime := content[strings.LastIndex(content, "FROM "):]
	for _, pattern := range []string{`go build[^\n]*-o\s+/out/qdt-rmm-jobs\s+\./cmd/scheduled-jobs(?:\s|$)`, `COPY\s+--from=build\s+/out/\s+/app/`, `CMD\s+\["/app/qdt-rmm-api"\]`, `USER\s+qdt-rmm`} {
		if !regexp.MustCompile(pattern).MatchString(map[bool]string{true: content, false: runtime}[strings.HasPrefix(pattern, "go build")]) {
			t.Fatalf("Dockerfile contract missing %s", pattern)
		}
	}
}

func TestComposeGuacdIsIsolatedAndOptIn(t *testing.T) {
	config := composeConfig(t, nil)
	services := object(t, config["services"])
	guacd, api := object(t, services["guacd"]), object(t, services["api"])
	image, _ := guacd["image"].(string)
	if !regexp.MustCompile(`^guacamole/guacd:1\.6\.0@sha256:[0-9a-f]{64}$`).MatchString(image) {
		t.Fatalf("guacd image is not version and digest pinned: %q", image)
	}
	if guacd["ports"] != nil || guacd["expose"] != nil {
		t.Fatal("guacd port is exposed")
	}
	if guacd["read_only"] != true || fmt.Sprint(guacd["cap_drop"]) != "[ALL]" || guacd["pids_limit"] == nil || guacd["mem_limit"] == nil || guacd["cpus"] == nil {
		t.Fatalf("guacd sandbox is incomplete: %v", guacd)
	}
	if !slices.Contains(guacd["security_opt"].([]any), "no-new-privileges:true") {
		t.Fatal("guacd may gain privileges")
	}
	if fmt.Sprint(guacd["profiles"]) != "[remote-proxy]" {
		t.Fatal("guacd is not opt-in")
	}
	networks := object(t, config["networks"])
	remote := object(t, networks["remote-proxy"])
	if remote["internal"] != true {
		t.Fatal("remote proxy network is not internal")
	}
	for name, raw := range services {
		member := object(t, raw)["networks"]
		_, usesRemote := object(t, member)["remote-proxy"]
		if usesRemote != (name == "api" || name == "guacd") {
			t.Fatalf("unexpected remote-proxy network membership for %s", name)
		}
	}
	apiEnv := object(t, api["environment"])
	if apiEnv["QDT_REMOTE_PROXY_ENABLED"] != "false" || apiEnv["GUACD_ADDR"] != "guacd:4822" {
		t.Fatalf("unsafe remote proxy defaults: %v", apiEnv)
	}
}

func TestComposeBackendNetworkAndRedisAuth(t *testing.T) {
	config := composeConfig(t, nil)
	backend := object(t, object(t, config["networks"])["backend"])
	if backend["internal"] != true {
		t.Fatal("backend network is not internal")
	}
	services := object(t, config["services"])
	for name, raw := range services {
		networks := object(t, object(t, raw)["networks"])
		_, onBackend := networks["backend"]
		_, onDefault := networks["default"]
		if onBackend != map[string]bool{"db": true, "redis": true, "bootstrap": true, "api": true, "jobs": true}[name] {
			t.Fatalf("unexpected backend network membership for %s", name)
		}
		if (name == "db" || name == "redis") && len(networks) != 1 {
			t.Fatalf("%s must only be reachable on the backend network: %v", name, networks)
		}
		if name == "web" && !onDefault {
			t.Fatal("web lost the frontend network")
		}
	}
	redis := object(t, services["redis"])
	if object(t, redis["environment"])["REDISCLI_AUTH"] != "local-contract-only" || !strings.Contains(fmt.Sprint(redis["command"]), "requirepass $$REDISCLI_AUTH") {
		t.Fatalf("redis does not require the configured password: %v", redis["command"])
	}
	if fmt.Sprint(object(t, redis["healthcheck"])["test"]) != "[CMD-SHELL redis-cli ping | grep -qx PONG]" {
		t.Fatal("redis healthcheck does not authenticate")
	}
	apiEnv := object(t, object(t, services["api"])["environment"])
	for key, database := range map[string]string{"REDIS_URL": "0", "DJANGO_CACHE_REDIS_URL": "10"} {
		if apiEnv[key] != "redis://:local-contract-only@redis:6379/"+database {
			t.Fatalf("%s does not carry the Redis password", key)
		}
	}
}

func TestComposeAndroidCredentialsStayInAPI(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	config := composeConfig(t, map[string]string{"QDT_ANDROID_CREDENTIALS_SOURCE": "/tmp/qdt-mdm-synthetic.json"}, filepath.Join(root, "docker/qdt-rmm/compose.mdm.yaml"))
	for name, raw := range object(t, config["services"]) {
		service := object(t, raw)
		env, _ := service["environment"].(map[string]any)
		target := env["QDT_ANDROID_CREDENTIALS_FILE"]
		if name != "api" {
			if target != nil {
				t.Fatalf("credentials exposed to %s", name)
			}
			continue
		}
		found := false
		for _, rawVolume := range service["volumes"].([]any) {
			volume := object(t, rawVolume)
			if volume["target"] == target {
				bind := object(t, volume["bind"])
				found = volume["source"] == "/tmp/qdt-mdm-synthetic.json" && volume["read_only"] == true && bind["create_host_path"] == false
			}
		}
		if !found {
			t.Fatal("API credential mount is missing or unsafe")
		}
	}
}
