package transport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTimeoutBoundsInheritedPipes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := NewLocalTransport().Run(ctx, "sleep 5; true")
	var runErr *RunError
	if !errors.As(err, &runErr) || !runErr.Timeout {
		t.Fatalf("expected timeout, got %v", err)
	}
	if strings.Contains(runErr.Error(), "[exit=-1]") {
		t.Fatalf("timeout error should not print [exit=-1]: %q", runErr.Error())
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
}

func TestLocalTimeoutKillsProcessGroup(t *testing.T) {
	marker := fmt.Sprintf("sleep 47.%d", time.Now().UnixNano())
	t.Cleanup(func() { stopProcesses(marker) })

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := NewLocalTransport().Run(ctx, marker+"; true")
	elapsed := time.Since(start)

	var runErr *RunError
	if !errors.As(err, &runErr) || !runErr.Timeout {
		t.Fatalf("expected timeout, got %v", err)
	}
	if strings.Contains(runErr.Error(), "[exit=-1]") {
		t.Fatalf("timeout error should not print [exit=-1]: %q", runErr.Error())
	}
	if elapsed > time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
	if survivors := processIDs(marker); len(survivors) > 0 {
		t.Fatalf("grandchild still running: %v", survivors)
	}
}

func TestSuccessfulCommandIgnoresPipeDelay(t *testing.T) {
	marker := fmt.Sprintf("sleep 48.%d", time.Now().UnixNano())
	t.Cleanup(func() { stopProcesses(marker) })

	start := time.Now()
	result, err := NewLocalTransport().Run(context.Background(), "echo ok; "+marker+" &")
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if !strings.Contains(result.Stdout, "ok") {
		t.Fatalf("stdout %q", result.Stdout)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("pipe cleanup took %v", elapsed)
	}
}

func processIDs(marker string) []int {
	out, err := exec.Command("ps", "-eo", "pid=,args=").Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, marker) {
			continue
		}
		pidText, _, _ := strings.Cut(line, " ")
		pid, err := strconv.Atoi(pidText)
		if err != nil || pid <= 0 || pid == os.Getpid() {
			continue
		}
		pids = append(pids, pid)
	}
	return pids
}

func stopProcesses(marker string) {
	for _, pid := range processIDs(marker) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func TestTailBufferPreservesLatestBytes(t *testing.T) {
	tb := newTailBuffer(8)
	writes := []string{"ab", "cdef", "gh", "ij", "klm", "nopqrstuv", "wx"}
	var all strings.Builder
	for _, chunk := range writes {
		n, err := tb.Write([]byte(chunk))
		if err != nil || n != len(chunk) {
			t.Fatalf("unexpected write result (%d, %v)", n, err)
		}
		all.WriteString(chunk)
		want := all.String()
		if len(want) > 8 {
			want = want[len(want)-8:]
		}
		if got := tb.String(); got != want {
			t.Fatalf("after %q: want %q, got %q", chunk, want, got)
		}
	}
}

func TestRunPreparedBoundsStderrTail(t *testing.T) {
	cmd := "i=0; while [ $i -lt 1200 ]; do printf '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\\n' >&2; i=$((i+1)); done; printf 'FINAL_STDERR_MARKER\\n' >&2; exit 1"
	_, err := NewLocalTransport().Run(context.Background(), cmd)
	var runErr *RunError
	if !errors.As(err, &runErr) {
		t.Fatalf("expected RunError, got %v", err)
	}
	if len(runErr.Stderr) != maxStderrBytes {
		t.Fatalf("expected stderr capped at %d bytes, got %d", maxStderrBytes, len(runErr.Stderr))
	}
	if got := LastErrorLine(runErr.Stderr); got != "FINAL_STDERR_MARKER" {
		t.Fatalf("expected tail line preserved, got %q", got)
	}
}

func TestRunPreparedBoundsStdoutCeiling(t *testing.T) {
	// Exact limit must succeed.
	res, err := runPreparedWithLimits(context.Background(), "local", killLocalProcessGroup, 16, maxStderrBytes, "sh", "-lc", "printf '0123456789abcdef'")
	if err != nil {
		t.Fatalf("expected exact stdout limit to succeed, got %v", err)
	}
	if res.Stdout != "0123456789abcdef" {
		t.Fatalf("unexpected stdout: %q", res.Stdout)
	}

	// Exceeding the limit must terminate promptly without pipe deadlock and be non-retryable.
	start := time.Now()
	res, err = runPreparedWithLimits(context.Background(), "local", killLocalProcessGroup, 1024, maxStderrBytes, "sh", "-lc", "while true; do printf '0123456789abcdef0123456789abcdef\\n'; done")
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stdout limit cancellation took too long: %v", elapsed)
	}
	var runErr *RunError
	if !errors.As(err, &runErr) {
		t.Fatalf("expected RunError, got %v", err)
	}
	if runErr.Timeout {
		t.Fatalf("expected non-timeout stdout limit error, got %v", runErr)
	}
	if !errors.Is(err, errStdoutLimitExceeded) {
		t.Fatalf("expected errStdoutLimitExceeded, got %v", err)
	}
	if IsRetryable(err) {
		t.Fatalf("stdout limit error must not be retryable: %v", err)
	}
	if res.Stdout != "" {
		t.Fatalf("expected empty stdout on overflow, got %d bytes", len(res.Stdout))
	}
}
