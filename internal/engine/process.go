package engine

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RingLogBuffer — потокобезопасный кольцевой буфер строк логов ядра
type RingLogBuffer struct {
	lines []string
	size  int
	head  int
	full  bool
	mu    sync.RWMutex
}

func NewRingLogBuffer(size int) *RingLogBuffer {
	if size <= 0 {
		size = 200
	}
	return &RingLogBuffer{
		lines: make([]string, size),
		size:  size,
	}
}

func (r *RingLogBuffer) Write(p []byte) (n int, err error) {
	r.Add(string(p))
	return len(p), nil
}

func (r *RingLogBuffer) Add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines[r.head] = line
	r.head = (r.head + 1) % r.size
	if r.head == 0 {
		r.full = true
	}
}

func (r *RingLogBuffer) Lines() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.full {
		out := make([]string, r.head)
		copy(out, r.lines[:r.head])
		return out
	}
	out := make([]string, r.size)
	n := copy(out, r.lines[r.head:])
	copy(out[n:], r.lines[:r.head])
	return out
}

func (r *RingLogBuffer) String() string {
	return strings.Join(r.Lines(), "\n")
}

func (r *RingLogBuffer) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.head = 0
	r.full = false
}

// NewIsolatedCmd создает подпроцесс в собственной группе процессов (PGID)
func NewIsolatedCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	return cmd
}

// TerminateCmd мягко завершает команду через SIGTERM группе процессов с fallback на SIGKILL
func TerminateCmd(ctx context.Context, cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}

	pid := cmd.Process.Pid
	pgid, err := syscall.Getpgid(pid)
	if err == nil {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	} else {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}

	done := make(chan error, 1)
	go func() {
		state, waitErr := cmd.Process.Wait()
		if waitErr == nil && !state.Exited() {
			_ = cmd.Process.Kill()
		}
		done <- waitErr
	}()

	select {
	case <-ctx.Done():
		if pgid, err := syscall.Getpgid(pid); err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		} else {
			_ = cmd.Process.Kill()
		}
		return ctx.Err()
	case <-time.After(3 * time.Second):
		if pgid, err := syscall.Getpgid(pid); err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		} else {
			_ = cmd.Process.Kill()
		}
		return fmt.Errorf("process %d killed after timeout", pid)
	case err := <-done:
		return err
	}
}
