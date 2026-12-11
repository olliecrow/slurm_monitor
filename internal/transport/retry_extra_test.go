package transport

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestIsNameResolutionFailure(t *testing.T) {
	if IsNameResolutionFailure(nil) {
		t.Fatal("expected false for nil")
	}
	if IsNameResolutionFailure(errors.New("could not resolve hostname")) {
		t.Fatal("expected false for non-RunError")
	}
	if IsNameResolutionFailure(&RunError{Stderr: "Connection timed out"}) {
		t.Fatal("expected false for timeout stderr")
	}
	if !IsNameResolutionFailure(&RunError{Stderr: "ssh: Could not resolve hostname cluster.example.org: Name or service not known"}) {
		t.Fatal("expected true for hostname resolution failure")
	}
}

func TestIsRetryableEdgeCases(t *testing.T) {
	if IsRetryable(nil) {
		t.Fatal("nil must not be retryable")
	}
	if IsRetryable(errStdoutLimitExceeded) {
		t.Fatal("stdout limit exceeded must not be retryable")
	}
	if !IsRetryable(context.DeadlineExceeded) || !IsRetryable(io.EOF) {
		t.Fatal("deadline exceeded and EOF must be retryable")
	}
	if !IsRetryable(&RunError{Timeout: true}) {
		t.Fatal("RunError with Timeout=true must be retryable")
	}
	if !IsRetryable(&RunError{Stderr: "Unable to contact slurm controller (connect failure)", ExitCode: 1}) {
		t.Fatal("transient Slurm controller error must be retryable")
	}
	if IsRetryable(&RunError{Stderr: "sh: command not found", ExitCode: 127}) {
		t.Fatal("missing shell error must not be retryable")
	}
	if IsRetryable(errors.New("plain parser error")) {
		t.Fatal("unknown plain error must not be retryable")
	}
}

func TestLimitedBufferAndTailBuffer(t *testing.T) {
	called := false
	lb := newLimitedBuffer(4, func() { called = true })
	if n, err := lb.Write([]byte("ab")); err != nil || n != 2 {
		t.Fatalf("unexpected write: n=%d err=%v", n, err)
	}
	if _, err := lb.Write([]byte("cde")); !errors.Is(err, errStdoutLimitExceeded) || !called || !lb.Exceeded() {
		t.Fatalf("expected limit exceeded, err=%v called=%t exceeded=%t", err, called, lb.Exceeded())
	}
	// Subsequent writes continue returning errStdoutLimitExceeded.
	if _, err := lb.Write([]byte("x")); !errors.Is(err, errStdoutLimitExceeded) {
		t.Fatalf("expected subsequent write to fail with errStdoutLimitExceeded, got %v", err)
	}

	tb := newTailBuffer(5)
	_, _ = tb.Write([]byte("12"))
	_, _ = tb.Write([]byte("345"))
	if got := tb.String(); got != "12345" {
		t.Fatalf("tailBuffer exact fill got %q", got)
	}
	_, _ = tb.Write([]byte("67"))
	if got := tb.String(); got != "34567" {
		t.Fatalf("tailBuffer wrap got %q", got)
	}
	_, _ = tb.Write([]byte("abcdefgh"))
	if got := tb.String(); got != "defgh" {
		t.Fatalf("tailBuffer large chunk got %q", got)
	}

	// Zero-limit tailBuffer is a safe no-op.
	zeroTB := newTailBuffer(0)
	if n, err := zeroTB.Write([]byte("ignored")); err != nil || n != 7 || zeroTB.String() != "" {
		t.Fatalf("unexpected zero tailBuffer behavior: n=%d err=%v s=%q", n, err, zeroTB.String())
	}
}

func TestSSHTransportMultiplexingStatusAndShellQuote(t *testing.T) {
	ssh := NewSSHTransport(SSHOptions{Target: "cluster.example.org"})
	if status := ssh.MultiplexingStatus(); status == "" {
		t.Fatal("expected non-empty multiplexing status")
	}
	if got := shellQuote("echo 'hi'"); got != `'echo '"'"'hi'"'"''` {
		t.Fatalf("unexpected shellQuote: %q", got)
	}
	if got := shellQuote(""); got != "''" {
		t.Fatalf("unexpected empty shellQuote: %q", got)
	}
	if !strings.Contains(ssh.Describe(), "cluster.example.org") {
		t.Fatalf("unexpected Describe: %q", ssh.Describe())
	}
}
