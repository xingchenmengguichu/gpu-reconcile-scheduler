package observability

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const admissionLogMarker = "FAKE_ADMISSION_LOG_MARKER: admission container crashed"

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

func TestSmokeScriptFailsFastWhenServiceExited(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("observability-smoke.sh behavior test requires Linux")
	}

	root := t.TempDir()
	scriptDir := filepath.Join(root, "hack")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatalf("create hack directory: %v", err)
	}
	script, err := os.ReadFile(filepath.Join(repoRoot(t), "hack", "observability-smoke.sh"))
	if err != nil {
		t.Fatalf("read observability-smoke.sh: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "observability-smoke.sh"), script, 0o755); err != nil {
		t.Fatalf("copy observability-smoke.sh: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "deploy", "observability"), 0o755); err != nil {
		t.Fatalf("create observability directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "deploy", "observability", "docker-compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose placeholder: %v", err)
	}

	binDir := filepath.Join(root, "fakebin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("create fakebin directory: %v", err)
	}
	dockerLog := filepath.Join(root, "docker.log")
	curlLog := filepath.Join(root, "curl.log")

	writeExecutable(t, filepath.Join(binDir, "docker"), `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
if [ "${1:-}" = "info" ]; then
  exit 0
fi
shift
case " $* " in
  *" ps --status exited --services "*)
    printf 'admission\n'
    ;;
  *" logs --no-color --tail=80 admission "*)
    printf 'FAKE_ADMISSION_LOG_MARKER: admission container crashed\n'
    ;;
  *" logs "*)
    printf 'FAKE_COMPOSE_LOGS\n'
    ;;
esac
exit 0
`)
	writeExecutable(t, filepath.Join(binDir, "curl"), `#!/bin/sh
set -eu
printf 'called\n' >> "$FAKE_CURL_LOG"
sleep 60
`)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	command := exec.CommandContext(ctx, "bash", "hack/observability-smoke.sh")
	command.Dir = root
	command.Env = append(os.Environ(),
		"REQUIRE_DOCKER=1",
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_DOCKER_LOG="+dockerLog,
		"FAKE_CURL_LOG="+curlLog,
	)
	command.WaitDelay = 2 * time.Second

	started := time.Now()
	output, err := command.CombinedOutput()
	elapsed := time.Since(started)
	if err == nil {
		t.Fatalf("observability-smoke.sh exited 0; output:\n%s", output)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("observability-smoke.sh timed out after %s; output:\n%s", elapsed, output)
	}
	if elapsed >= 5*time.Second {
		t.Errorf("observability-smoke.sh took %s, want fail-fast under 5s", elapsed)
	}

	text := string(output)
	if !strings.Contains(text, "observability-smoke: admission exited before admission was ready") {
		t.Errorf("output is missing fail-fast message:\n%s", text)
	}
	if !strings.Contains(text, admissionLogMarker) {
		t.Errorf("output is missing service logs marker %q:\n%s", admissionLogMarker, text)
	}
	if body, err := os.ReadFile(curlLog); err == nil {
		t.Errorf("curl was called: %s", body)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("read curl log: %v", err)
	}

	dockerCalls, err := os.ReadFile(dockerLog)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	for _, want := range []string{
		"ps --status exited --services",
		"logs --no-color --tail=80 admission",
		"down -v --remove-orphans",
	} {
		if !strings.Contains(string(dockerCalls), want) {
			t.Errorf("docker calls are missing %q:\n%s", want, dockerCalls)
		}
	}
}

// runSmokeScript drives the full smoke script with fake docker, curl, and
// python commands. The fake docker returns alertSinkLog for alert-sink logs.
func runSmokeScript(t *testing.T, alertSinkLog string) (string, error, string) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("observability-smoke.sh behavior test uses POSIX shell fakes")
	}

	root := t.TempDir()
	scriptDir := filepath.Join(root, "hack")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatalf("create hack directory: %v", err)
	}
	script, err := os.ReadFile(filepath.Join(repoRoot(t), "hack", "observability-smoke.sh"))
	if err != nil {
		t.Fatalf("read observability-smoke.sh: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptDir, "observability-smoke.sh"), script, 0o755); err != nil {
		t.Fatalf("copy observability-smoke.sh: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "deploy", "observability"), 0o755); err != nil {
		t.Fatalf("create observability directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "deploy", "observability", "docker-compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("write compose placeholder: %v", err)
	}

	binDir := filepath.Join(root, "fakebin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("create fakebin directory: %v", err)
	}
	dockerLog := filepath.Join(root, "docker.log")
	writeExecutable(t, filepath.Join(binDir, "docker"), `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
if [ "${1:-}" = "info" ]; then
  exit 0
fi
shift
case " $* " in
  *" ps --status exited --services "*)
    ;;
  *" logs --no-color alert-sink "*)
    printf '%s\n' "$FAKE_ALERT_SINK_LOG"
    ;;
esac
exit 0
`)
	writeExecutable(t, filepath.Join(binDir, "curl"), `#!/bin/sh
set -eu
printf 'called\n' >> "$FAKE_CURL_LOG"
exit 0
`)
	writeExecutable(t, filepath.Join(binDir, "python"), `#!/bin/sh
set -eu
if [ "${1:-}" = "-c" ]; then
  exit 0
fi
cat >/dev/null
exit 0
`)
	writeExecutable(t, filepath.Join(binDir, "sleep"), `#!/bin/sh
exit 0
`)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", "hack/observability-smoke.sh")
	command.Dir = root
	command.Env = append(os.Environ(),
		"REQUIRE_DOCKER=1",
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_DOCKER_LOG="+dockerLog,
		"FAKE_CURL_LOG="+filepath.Join(root, "curl.log"),
		"FAKE_ALERT_SINK_LOG="+alertSinkLog,
	)
	command.WaitDelay = 2 * time.Second
	output, runErr := command.CombinedOutput()
	dockerCalls, readErr := os.ReadFile(dockerLog)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatalf("read docker log: %v", readErr)
	}
	return string(output), runErr, string(dockerCalls)
}

func TestSmokeScriptVerifiesExtenderDownAlertReachesSink(t *testing.T) {
	output, err, dockerCalls := runSmokeScript(t, "alert received: ObservabilitySmoke (firing)\nalert received: ExtenderDown (firing)")
	if err != nil {
		t.Fatalf("observability-smoke.sh failed: %v\n%s", err, output)
	}
	for _, want := range []string{
		"observability-smoke: extender stopped; waiting for ExtenderDown to fire",
		"observability-smoke: ExtenderDown fired and reached alert-sink",
		"observability-smoke: passed",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("output is missing %q:\n%s", want, output)
		}
	}
	for _, want := range []string{
		"stop extender",
		"logs --no-color alert-sink",
		"down -v --remove-orphans",
	} {
		if !strings.Contains(dockerCalls, want) {
			t.Errorf("docker calls are missing %q:\n%s", want, dockerCalls)
		}
	}
}

func TestSmokeScriptFailsWhenExtenderDownNotDeliveredAndStillCleansUp(t *testing.T) {
	output, err, dockerCalls := runSmokeScript(t, "alert received: ObservabilitySmoke (firing)")
	if err == nil {
		t.Fatalf("observability-smoke.sh exited 0 without ExtenderDown delivery:\n%s", output)
	}
	if !strings.Contains(output, "Alertmanager did not deliver ExtenderDown to alert-sink") {
		t.Errorf("output is missing ExtenderDown failure message:\n%s", output)
	}
	if !strings.Contains(dockerCalls, "stop extender") {
		t.Errorf("docker calls are missing stop extender:\n%s", dockerCalls)
	}
	if !strings.Contains(dockerCalls, "down -v --remove-orphans") {
		t.Errorf("cleanup did not run after failure:\n%s", dockerCalls)
	}
}
