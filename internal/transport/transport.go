package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const (
	maxStdoutBytes = 64 << 20 // 64 MiB
	maxStderrBytes = 64 << 10 // 64 KiB
)

var errStdoutLimitExceeded = errors.New("command stdout exceeded limit")

type RunResult struct {
	Stdout string
}

type Transport interface {
	Run(ctx context.Context, command string) (RunResult, error)
	Describe() string
}

type RunError struct {
	Target   string
	Stderr   string
	ExitCode int
	Timeout  bool
	Err      error
}

func (e *RunError) Error() string {
	base := fmt.Sprintf("command failed on %s", e.Target)
	if e.Timeout {
		base += " (timeout)"
	}
	if e.ExitCode > 0 {
		base += fmt.Sprintf(" [exit=%d]", e.ExitCode)
	}
	if s := LastErrorLine(e.Stderr); s != "" {
		base += ": " + s
	}
	if e.Err != nil && e.ExitCode <= 0 && !e.Timeout {
		base += fmt.Sprintf(": %v", e.Err)
	}
	return CleanText(base)
}

func (e *RunError) Unwrap() error {
	return e.Err
}

var (
	transientSignals = []string{
		"temporary failure in name resolution", "unable to contact slurm controller",
		"zero bytes were transmitted or received", "backup controller in standby mode",
		"controller is in standby mode", "communication connection failure",
		"message send failure", "message receive failure",
		"socket timed out", "resource temporarily unavailable",
	}
	permanentSSHSignals = []string{
		"permission denied",
		"host key verification failed",
		"remote host identification has changed",
		"too many authentication failures",
		"bad owner or permissions",
		"unable to negotiate",
		"controlpath too long",
		"too long for unix domain socket",
		"no such identity file",
		"can't open user config file",
		"bad configuration option",
		"extra arguments at end of line",
		"could not resolve hostname",
	}
	permanentShellSignals = []string{
		"sh: not found",
		"sh: command not found",
	}
	proxyBannerDisconnectSignals = []string{
		"kex_exchange_identification",
		"banner exchange",
		"connection closed by unknown port 65535",
	}
	retrySignals = []string{
		"connection reset",
		"broken pipe",
		"connection timed out",
		"operation timed out",
		"timed out",
		"network is unreachable",
		"temporary failure",
		"connection closed",
		"no route to host",
		"connection refused",
	}
)

func containsAny(s string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(s, signal) {
			return true
		}
	}
	return false
}

func hasPrecedingPermanentSSHFailure(stderr string) bool {
	lines := strings.Split(stderr, "\n")
	skippedLast := false
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.ToLower(strings.TrimSpace(CleanText(lines[i])))
		if line == "" {
			continue
		}
		if !skippedLast {
			skippedLast = true
			continue
		}
		if containsAny(line, transientSignals) {
			return false
		}
		if containsAny(line, permanentSSHSignals) {
			return true
		}
	}
	return false
}

func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errStdoutLimitExceeded) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) {
		return true
	}

	var runErr *RunError
	if errors.As(err, &runErr) {
		if runErr.Timeout {
			return true
		}

		stderr := strings.ToLower(LastErrorLine(runErr.Stderr))
		if containsAny(stderr, transientSignals) {
			return true
		}
		if containsAny(stderr, permanentSSHSignals) || containsAny(stderr, permanentShellSignals) {
			return false
		}
		if runErr.ExitCode == 255 && containsAny(stderr, proxyBannerDisconnectSignals) && hasPrecedingPermanentSSHFailure(runErr.Stderr) {
			return false
		}
		if containsAny(stderr, retrySignals) {
			return true
		}
		if runErr.ExitCode == 255 {
			return true
		}
	}

	return false
}

func run(ctx context.Context, target, name string, args ...string) (RunResult, error) {
	return runPrepared(ctx, target, nil, name, args...)
}

func runPrepared(ctx context.Context, target string, prepare func(*exec.Cmd), name string, args ...string) (RunResult, error) {
	return runPreparedWithLimits(ctx, target, prepare, maxStdoutBytes, maxStderrBytes, name, args...)
}

func runPreparedWithLimits(ctx context.Context, target string, prepare func(*exec.Cmd), maxStdout, maxStderr int, name string, args ...string) (RunResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	if prepare != nil {
		prepare(cmd)
	}
	outBuf := newLimitedBuffer(maxStdout, cancel)
	errBuf := newTailBuffer(maxStderr)
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf

	err := cmd.Run()
	if outBuf.Exceeded() {
		return RunResult{}, &RunError{
			Target: target,
			Stderr: errBuf.String(),
			Err:    fmt.Errorf("%w (%d bytes)", errStdoutLimitExceeded, maxStdout),
		}
	}

	result := RunResult{
		Stdout: outBuf.String(),
	}
	if err == nil || (errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() && ctx.Err() == nil) {
		return result, nil
	}

	runErr := &RunError{
		Target: target,
		Stderr: errBuf.String(),
		Err:    err,
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		runErr.ExitCode = exitErr.ExitCode()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		runErr.Timeout = true
	}

	return result, runErr
}

type limitedBuffer struct {
	limit    int
	buf      bytes.Buffer
	exceeded atomic.Bool
	onExceed func()
}

func newLimitedBuffer(limit int, onExceed func()) *limitedBuffer {
	return &limitedBuffer{limit: limit, onExceed: onExceed}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.exceeded.Load() {
		return 0, errStdoutLimitExceeded
	}
	if b.limit >= 0 && b.buf.Len()+len(p) > b.limit {
		b.exceeded.Store(true)
		if b.onExceed != nil {
			b.onExceed()
		}
		return 0, errStdoutLimitExceeded
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Exceeded() bool {
	return b.exceeded.Load()
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

type tailBuffer struct {
	limit int
	buf   []byte
	pos   int
	full  bool
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{limit: limit}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.limit <= 0 || n == 0 {
		return n, nil
	}
	if n >= b.limit {
		if len(b.buf) < b.limit {
			b.buf = make([]byte, b.limit)
		}
		copy(b.buf, p[n-b.limit:])
		b.pos = 0
		b.full = true
		return n, nil
	}
	if !b.full {
		if len(b.buf)+n <= b.limit {
			b.buf = append(b.buf, p...)
			if len(b.buf) == b.limit {
				b.full = true
				b.pos = 0
			}
			return n, nil
		}
		ring := make([]byte, b.limit)
		keep := b.limit - n
		copy(ring, b.buf[len(b.buf)-keep:])
		copy(ring[keep:], p)
		b.buf = ring
		b.pos = 0
		b.full = true
		return n, nil
	}
	first := copy(b.buf[b.pos:], p)
	if first < n {
		copy(b.buf, p[first:])
		b.pos = n - first
	} else {
		b.pos += first
		if b.pos == b.limit {
			b.pos = 0
		}
	}
	return n, nil
}

func (b *tailBuffer) String() string {
	if !b.full || b.pos == 0 {
		return string(b.buf)
	}
	out := make([]byte, b.limit)
	first := copy(out, b.buf[b.pos:])
	copy(out[first:], b.buf[:b.pos])
	return string(out)
}

func IsNameResolutionFailure(err error) bool {
	var runErr *RunError
	return errors.As(err, &runErr) && strings.Contains(strings.ToLower(LastErrorLine(runErr.Stderr)), "could not resolve hostname")
}

// CleanText removes remote terminal sequences and control characters before display.
func CleanText(s string) string {
	if isPrintableASCII(s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b >= 0x7f {
			return false
		}
	}
	return true
}

func LastErrorLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(CleanText(lines[i])); line != "" {
			return line
		}
	}
	return ""
}
