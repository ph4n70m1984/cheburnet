package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"sync"
	"time"

	"cheburnet/internal/config"
	"cheburnet/internal/engine/xray"
)

type XrayEngine struct {
	builder   *xray.Builder
	cmd       *exec.Cmd
	configDir string
	logBuf    *RingLogBuffer
	running   bool
	mu        sync.RWMutex
}

func NewXrayEngine() *XrayEngine {
	return &XrayEngine{
		builder:   xray.NewBuilder(),
		configDir: "/tmp/run/cheburnet",
		logBuf:    NewRingLogBuffer(200),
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

func (e *XrayEngine) EnsureAssets(ctx context.Context) error {
	return nil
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

	cmd := NewIsolatedCmd(ctx, "xray", "run", "-c", configPath)
	if e.logBuf != nil {
		cmd.Stdout = e.logBuf
		cmd.Stderr = e.logBuf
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

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := TerminateCmd(ctx, e.cmd)
	e.running = false
	e.cmd = nil
	return err
}

// CollectMetrics удовлетворяет интерфейсу engine.Engine
func (e *XrayEngine) CollectMetrics(ctx context.Context) (*UnifiedMetrics, error) {
	return &UnifiedMetrics{}, nil
}

// LastLogs удовлетворяет интерфейсу learning.LogReader (возвращает строку)
func (e *XrayEngine) LastLogs() string {
	if e.logBuf == nil {
		return ""
	}
	return e.logBuf.String()
}
