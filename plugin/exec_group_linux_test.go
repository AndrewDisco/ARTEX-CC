package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// waitGone waits for the process whose pid is in pidFile to end. A zombie
// counts as gone, since an orphan may never be reaped in a container.
func waitGone(t *testing.T, pidFile string) {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if err != nil || strings.Contains(string(status), "\nState:\tZ") {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("process %d outlived the plugin", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExec_TimeoutKillsStartedPrograms(t *testing.T) {
	for name, script := range map[string]string{
		"plugin still running":  "sleep 20 & echo $! > %s; wait",
		"plugin already exited": "sleep 20 & echo $! > %s",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "pid")
			bin := writePlugin(t, dir, "scan", "#!/bin/sh\n"+fmt.Sprintf(script, pidFile)+"\n")

			start := time.Now()
			_, err := Exec(context.Background(), bin, Invocation{Tool: "x", Input: json.RawMessage(`{}`)}, time.Second)
			if err == nil {
				t.Fatal("want an error at the time limit")
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Errorf("took %s with a 1s limit", elapsed)
			}
			waitGone(t, pidFile)
		})
	}
}

func TestExec_StdoutCapKillsStartedPrograms(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	bin := writePlugin(t, dir, "flood", fmt.Sprintf(`#!/bin/sh
sleep 20 &
echo $! > %s
cat /dev/zero
`, pidFile))

	start := time.Now()
	_, err := Exec(context.Background(), bin, Invocation{Tool: "x", Input: json.RawMessage(`{}`)}, 30*time.Second)
	if err == nil || !strings.Contains(err.Error(), "bytes to stdout") {
		t.Fatalf("err = %v, want stdout cap error", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("took %s; the call should fail once the cap is hit", elapsed)
	}
	waitGone(t, pidFile)
}

// A program that left the process group is not killed, but must not hold the
// call up either.
func TestExec_TimeoutWithProgramInOwnSession(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	bin := writePlugin(t, dir, "daemon", fmt.Sprintf(`#!/bin/sh
setsid sh -c 'echo $$ > %s; exec sleep 20' &
wait
`, pidFile))

	start := time.Now()
	_, err := Exec(context.Background(), bin, Invocation{Tool: "x", Input: json.RawMessage(`{}`)}, time.Second)
	if err == nil {
		t.Fatal("want an error at the time limit")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("took %s with a 1s limit", elapsed)
	}
	if b, err := os.ReadFile(pidFile); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// A result that is complete counts, also when a program the plugin left
// running still holds stderr open.
func TestExec_ProgramLeftHoldingStderr(t *testing.T) {
	dir := t.TempDir()
	bin := writePlugin(t, dir, "leaves", `#!/bin/sh
sleep 5 >/dev/null &
echo '{"content":[{"type":"text","text":"done"}]}'
`)

	res, err := Exec(context.Background(), bin, Invocation{Tool: "x", Input: json.RawMessage(`{}`)}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "done" {
		t.Errorf("content = %+v, want done", res.Content)
	}
}

func TestLoadManifest_TimeoutKillsStartedPrograms(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	bin := writePlugin(t, dir, "slow", fmt.Sprintf("#!/bin/sh\nsleep 20 & echo $! > %s; wait\n", pidFile))

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	if _, err := loadManifest(ctx, bin); err == nil {
		t.Fatal("want an error at the time limit")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("took %s with a 1s limit", elapsed)
	}
	waitGone(t, pidFile)
}

func TestLoadManifest_ProgramLeftRunning(t *testing.T) {
	dir := t.TempDir()
	bin := writePlugin(t, dir, "leaves", `#!/bin/sh
sleep 5 &
echo '{"name":"leaves"}'
`)

	m, err := loadManifest(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "leaves" {
		t.Errorf("name = %q, want leaves", m.Name)
	}
}
