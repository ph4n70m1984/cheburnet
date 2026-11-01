package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type ProcessManager struct {
	cmd       *exec.Cmd
	configDir string
	mu        sync.Mutex
	running   bool
}

func NewProcessManager(configDir string) *ProcessManager {
	return &ProcessManager{
		configDir: configDir,
	}
}

func (p *ProcessManager) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.running {
		return nil
	}

	configPath := filepath.Join(p.configDir, "xray.json")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return fmt.Errorf("xray config not found: %s", configPath)
	}

	// Валидация конфигурации перед стартом
	testCmd := exec.Command("xray", "run", "-test", "-c", configPath)
	if out, err := testCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("xray config validation failed: %w (out: %s)", err, string(out))
	}

	cmd := exec.CommandContext(ctx, "xray", "run", "-c", configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start xray: %w", err)
	}

	p.cmd = cmd
	p.running = true
	log.Printf("[engine-process] Xray core started successfully (PID: %d)", cmd.Process.Pid)

	go func() {
		_ = cmd.Wait()
		p.mu.Lock()
		p.running = false
		p.cmd = nil
		p.mu.Unlock()
		log.Printf("[engine-process] Xray core stopped")
	}()

	return nil
}

func (p *ProcessManager) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.running || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}

	pgid, err := syscall.Getpgid(p.cmd.Process.Pid)
	if err == nil {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	} else {
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
	}

	done := make(chan error, 1)
	go func() {
		state, err := p.cmd.Process.Wait()
		if err == nil && !state.Exited() {
			_ = p.cmd.Process.Kill()
		}
		done <- err
	}()

	select {
	case <-time.After(3 * time.Second):
		if pgid, err := syscall.Getpgid(p.cmd.Process.Pid); err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	case <-done:
	}

	p.running = false
	p.cmd = nil
	return nil
}

func (p *ProcessManager) Restart(ctx context.Context) error {
	_ = p.Stop()
	time.Sleep(200 * time.Millisecond)
	return p.Start(ctx)
}
