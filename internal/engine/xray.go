package engine

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cheburnet/internal/config"
	"cheburnet/internal/engine/xray"
	"cheburnet/internal/network"
)

const (
	ItdogGeositeURL = "https://github.com/itdoginfo/allow-domains/releases/latest/download/geosite.dat"
	XrayAssetDir    = "/usr/share/xray"
	XrayGeositePath = "/usr/share/xray/geosite.dat"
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

// EnsureAssets проверяет наличие кастомного geosite.dat от itdoginfo/allow-domains и скачивает его при необходимости
func (e *XrayEngine) EnsureAssets(ctx context.Context) error {
	if err := os.MkdirAll(XrayAssetDir, 0755); err != nil {
		return fmt.Errorf("mkdir %s: %w", XrayAssetDir, err)
	}

	markerPath := filepath.Join(XrayAssetDir, ".itdog_geosite")
	if info, err := os.Stat(XrayGeositePath); err == nil && info.Size() > 50*1024 {
		if _, mErr := os.Stat(markerPath); mErr == nil {
			return nil
		}
	}

	return UpdateCustomGeosite(ctx)
}

// UpdateCustomGeosite принудительно обновляет /usr/share/xray/geosite.dat из itdoginfo/allow-domains
func UpdateCustomGeosite(ctx context.Context) error {
	if err := os.MkdirAll(XrayAssetDir, 0755); err != nil {
		return err
	}

	log.Printf("[xray-engine] Скачивание актуального geosite.dat из itdoginfo/allow-domains...")
	client := network.NewBypassClient(45*time.Second, network.EmergencyDirectMarkInt)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ItdogGeositeURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "CheburNET/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download geosite.dat: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download geosite.dat bad status: %d", resp.StatusCode)
	}

	tmpPath := XrayGeositePath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}

	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, 32*1024*1024))
	_ = f.Close()
	if copyErr != nil || written < 10*1024 {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("invalid geosite.dat payload (size=%d): %w", written, copyErr)
	}

	if err := os.Rename(tmpPath, XrayGeositePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	_ = os.WriteFile(filepath.Join(XrayAssetDir, ".itdog_geosite"), []byte(time.Now().Format(time.RFC3339)), 0644)
	log.Printf("[xray-engine] geosite.dat успешно обновлён (%d байт)", written)
	return nil
}

func (e *XrayEngine) BuildConfig(cfg *config.CheburConfig, outputPath string) error {
	return e.builder.Build(cfg, outputPath)
}

func (e *XrayEngine) ValidateConfig(ctx context.Context, configPath string) error {
	if err := e.EnsureAssets(ctx); err != nil {
		log.Printf("[WARN] [xray-engine] EnsureAssets: %v", err)
	}

	targetPath := configPath
	// Xray 26.x требует строгое расширение .json для confloader/external (отклоняет .json.tmp от SafeReload)
	if !strings.HasSuffix(strings.ToLower(configPath), ".json") {
		data, err := os.ReadFile(configPath)
		if err != nil {
			return fmt.Errorf("read candidate config: %w", err)
		}
		tmpFile, err := os.CreateTemp("", "xray_validate_*.json")
		if err != nil {
			return fmt.Errorf("create temp json config: %w", err)
		}
		targetPath = tmpFile.Name()
		defer os.Remove(targetPath)

		if _, err := tmpFile.Write(data); err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("write temp json config: %w", err)
		}
		_ = tmpFile.Close()
	}

	cmd := exec.CommandContext(ctx, "xray", "run", "-test", "-format", "json", "-c", targetPath)
	cmd.Env = append(os.Environ(), "XRAY_LOCATION_ASSET="+XrayAssetDir)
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

	_ = e.EnsureAssets(ctx)

	testCmd := exec.CommandContext(ctx, "xray", "run", "-test", "-format", "json", "-c", configPath)
	testCmd.Env = append(os.Environ(), "XRAY_LOCATION_ASSET="+XrayAssetDir)
	if out, err := testCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("xray test failed: %w (out: %s)", err, string(out))
	}

	cmd := NewIsolatedCmd(ctx, "xray", "run", "-format", "json", "-c", configPath)
	cmd.Env = append(os.Environ(), "XRAY_LOCATION_ASSET="+XrayAssetDir)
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

func (e *XrayEngine) CollectMetrics(ctx context.Context) (*UnifiedMetrics, error) {
	return &UnifiedMetrics{}, nil
}

func (e *XrayEngine) LastLogs() string {
	if e.logBuf == nil {
		return ""
	}
	return e.logBuf.String()
}
