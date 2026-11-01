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

	"cheburnet/internal/config"
	"cheburnet/internal/engine/xray"
)

type XrayEngine struct {
	builder   *xray.Builder
	cmd       *exec.Cmd
	configDir string
	running   bool
	mu        sync.RWMutex
}

func NewXrayEngine() *XrayEngine {
	return &XrayEngine{
		builder:   xray.NewBuilder(),
		configDir: "/tmp/run/cheburnet",
	}
}

func (e *XrayEngine) Name() string {
	return "xray"
}

func (e *XrayEngine) IsRunning() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.running
}

func (e *XrayEngine) BuildConfig(cfg *config.CheburConfig, outputPath string) error {
	return e.builder.Build(cfg, outputPath)
}

func (e *XrayEngine) ValidateConfig(ctx context.Context, configPath string) error {
	cmd := exec.CommandContext(ctx, "xray", "run", "-test", "-c", configPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("xray test failed: %w (output: %s)", err, string(out))
	}
	return nil
}

func (e *XrayEngine) Start(ctx context.Context, configPath string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.running {
		return nil
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return fmt.Errorf("config not found: %s", configPath)
	}

	testCmd := exec.CommandContext(ctx, "xray", "run", "-test", "-c", configPath)
	if out, err := testCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("xray test failed: %w (out: %s)", err, string(out))
	}

	cmd := exec.CommandContext(ctx, "xray", "run", "-c", configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start xray failed: %w", err)
	}

	e.cmd = cmd
	e.running = true
	log.Printf("[xray-engine] Xray started (PID: %d)", cmd.Process.Pid)

	go func() {
		_ = cmd.Wait()
		e.mu.Lock()
		e.running = false
		e.cmd = nil
		e.mu.Unlock()
		log.Printf("[xray-engine] Xray process exited")
	}()

	return nil
}

func (e *XrayEngine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if !e.running || e.cmd == nil || e.cmd.Process == nil {
		return nil
	}

	pgid, err := syscall.Getpgid(e.cmd.Process.Pid)
	if err == nil {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	} else {
		_ = e.cmd.Process.Signal(syscall.SIGTERM)
	}

	done := make(chan error, 1)
	go func() {
		state, err := e.cmd.Process.Wait()
		if err == nil && !state.Exited() {
			_ = e.cmd.Process.Kill()
		}
		done <- err
	}()

	select {
	case <-time.After(3 * time.Second):
		if pgid, err := syscall.Getpgid(e.cmd.Process.Pid); err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	case <-done:
	}

	e.running = false
	e.cmd = nil
	return nil
}

func (e *XrayEngine) Restart(ctx context.Context) error {
	configPath := filepath.Join(e.configDir, "xray.json")
	_ = e.Stop()
	time.Sleep(200 * time.Millisecond)
	return e.Start(ctx, configPath)
}
