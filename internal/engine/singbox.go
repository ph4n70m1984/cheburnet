package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"cheburnet/internal/config"
	"cheburnet/internal/engine/singbox"
)

const SingBoxPIDFile = "/var/run/cheburnet_singbox.pid"

var ErrEngineBusy = errors.New("engine start/stop lifecycle transition already in progress")

type ConfigBuilder interface {
	Build(cfg *config.CheburConfig, targetPath string) error
}

// HotReloader описывает движок, поддерживающий применение конфигурации без остановки процесса.
type HotReloader interface {
	Reload(ctx context.Context, configPath string) error
}

type SingBoxEngine struct {
	builder12       ConfigBuilder
	builder13       ConfigBuilder
	builder14       ConfigBuilder
	cmd             *exec.Cmd
	cfg             *config.CheburConfig
	logBuf          *RingLogBuffer
	mu              sync.Mutex
	isTransitioning bool
	client          *http.Client
}

func NewSingBoxEngine() *SingBoxEngine {
	return &SingBoxEngine{
		builder12: singbox.NewBuilder(),
		builder13: singbox.NewBuilderV13(),
		builder14: singbox.NewBuilderV14(),
		logBuf:    NewRingLogBuffer(64 * 1024),
		client: &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:      5,
				IdleConnTimeout:   30 * time.Second,
				DisableKeepAlives: false,
			},
			Timeout: 3 * time.Second,
		},
	}
}

func (s *SingBoxEngine) Name() string {
	return "sing-box"
}

func (s *SingBoxEngine) EnsureAssets(ctx context.Context) error {
	return nil
}

func (s *SingBoxEngine) BuildConfig(cfg *config.CheburConfig, targetPath string) error {
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()

	ver := singbox.DetectVersion("/usr/bin/sing-box")
	switch ver.Minor {
	case 12:
		return s.builder12.Build(cfg, targetPath)
	case 13:
		return s.builder13.Build(cfg, targetPath)
	default:
		if ver.Minor >= 14 {
			return s.builder14.Build(cfg, targetPath)
		}
		return s.builder12.Build(cfg, targetPath)
	}
}

func (s *SingBoxEngine) ValidateConfig(ctx context.Context, configPath string) error {
	checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	cmd := exec.CommandContext(checkCtx, "sing-box", "check", "-c", configPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if checkCtx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("sing-box check timed out: configuration validation hung")
		}
		return fmt.Errorf("sing-box check failed: %w (output: %s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SingBoxEngine) isRunningLocked() (int, bool) {
	if s.cmd != nil && s.cmd.Process != nil {
		if s.cmd.ProcessState == nil {
			if err := syscall.Kill(s.cmd.Process.Pid, 0); err == nil {
				return s.cmd.Process.Pid, true
			}
		}
	}

	data, err := os.ReadFile(SingBoxPIDFile)
	if err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
			if err := syscall.Kill(pid, 0); err == nil {
				return pid, true
			}
		}
	}

	return 0, false
}

// AdoptOrStart проверяет, запущен ли уже sing-box с нужным конфигом (например, после seamless self-exec демона).
// Если процесс жив, демон продолжает работу с ним без обрыва соединений; иначе запускает новый процесс.
func (s *SingBoxEngine) AdoptOrStart(ctx context.Context, configPath string) error {
	s.mu.Lock()
	if pid, alive := s.isRunningLocked(); alive {
		if cmdBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
			cmdline := string(cmdBytes)
			if strings.Contains(cmdline, "sing-box") && strings.Contains(cmdline, configPath) {
				s.mu.Unlock()
				log.Printf("[sing-box] Adopted existing sing-box process (pid=%d) without traffic interruption", pid)
				return nil
			}
		}
	}
	s.mu.Unlock()

	return s.Start(ctx, configPath)
}

// RestartProcess валидирует конфигурацию новым бинарником и перезапускает только процесс sing-box.
func (s *SingBoxEngine) RestartProcess(ctx context.Context, configPath string) error {
	if err := s.ValidateConfig(ctx, configPath); err != nil {
		return fmt.Errorf("upgraded sing-box binary failed config validation: %w", err)
	}
	_ = s.Stop()
	time.Sleep(100 * time.Millisecond)
	return s.Start(context.Background(), configPath)
}

// Reload применяет обновлённый файл конфигурации без остановки процесса sing-box:
// сначала через Clash API PUT /configs?force=true, при его недоступности — через SIGHUP.
func (s *SingBoxEngine) Reload(ctx context.Context, configPath string) error {
	s.mu.Lock()
	if s.isTransitioning {
		s.mu.Unlock()
		return ErrEngineBusy
	}
	pid, alive := s.isRunningLocked()
	var secret string
	if s.cfg != nil {
		secret = strings.TrimSpace(s.cfg.ClashAPISecret)
	}
	s.mu.Unlock()

	if !alive {
		return fmt.Errorf("sing-box process is not running")
	}

	// 1. Основной способ для sing-box 1.12+: горячая перезагрузка через Clash API
	payload, err := json.Marshal(map[string]string{
		"path": configPath,
	})
	if err == nil {
		reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()

		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPut, "http://127.0.0.1:9090/configs?force=true", bytes.NewReader(payload))
		if reqErr == nil {
			req.Header.Set("Content-Type", "application/json")
			if secret != "" {
				req.Header.Set("Authorization", "Bearer "+secret)
			}

			resp, doErr := s.client.Do(req)
			if doErr == nil {
				bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
				_ = resp.Body.Close()

				if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
					log.Printf("[sing-box] Hot-reloaded config via Clash API (pid=%d, path=%s)", pid, configPath)
					return nil
				}
				log.Printf("[sing-box] Clash API reload returned status %d (%s), trying SIGHUP...",
					resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
			}
		}
	}

	// 2. Резервный способ: сигнал SIGHUP живому процессу sing-box
	if sigErr := syscall.Kill(pid, syscall.SIGHUP); sigErr != nil {
		return fmt.Errorf("SIGHUP reload failed for pid %d: %w", pid, sigErr)
	}

	log.Printf("[sing-box] Sent SIGHUP hot-reload signal to pid %d", pid)
	return nil
}

func killPIDSafely(pid int, expectedConfig string) {
	if pid <= 1 {
		return
	}

	cmdlineBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return
	}

	cmdline := string(cmdlineBytes)
	if !strings.Contains(cmdline, "sing-box") || !strings.Contains(cmdline, expectedConfig) {
		return
	}

	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)

	for i := 0; i < 15; i++ {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}

	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func (s *SingBoxEngine) cleanupStalePID(configPath string) {
	data, err := os.ReadFile(SingBoxPIDFile)
	if err != nil {
		return
	}

	pidStr := strings.TrimSpace(string(data))
	if pid, err := strconv.Atoi(pidStr); err == nil && pid > 1 {
		killPIDSafely(pid, configPath)
	}
	_ = os.Remove(SingBoxPIDFile)
}

func (s *SingBoxEngine) Start(ctx context.Context, configPath string) error {
	s.mu.Lock()
	if s.isTransitioning {
		s.mu.Unlock()
		return ErrEngineBusy
	}
	s.isTransitioning = true
	defer func() {
		s.mu.Lock()
		s.isTransitioning = false
		s.mu.Unlock()
	}()

	if s.cmd != nil {
		_ = s.stopLocked()
	}

	s.cleanupStalePID(configPath)
	s.mu.Unlock()

	if err := s.EnsureAssets(ctx); err != nil {
		return fmt.Errorf("sing-box assets check failed: %w", err)
	}

	newCmd := NewIsolatedCmd(ctx, "sing-box", "run", "-c", configPath)
	newCmd.Stdout = s.logBuf
	newCmd.Stderr = s.logBuf

	if err := newCmd.Start(); err != nil {
		return fmt.Errorf("failed to start sing-box: %w", err)
	}

	s.mu.Lock()
	s.cmd = newCmd
	if newCmd.Process != nil {
		_ = os.WriteFile(SingBoxPIDFile, []byte(strconv.Itoa(newCmd.Process.Pid)), 0644)
	}
	s.mu.Unlock()

	return nil
}

func (s *SingBoxEngine) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopLocked()
}

func (s *SingBoxEngine) stopLocked() error {
	targetCmd := s.cmd
	s.cmd = nil

	if targetCmd != nil && targetCmd.Process != nil {
		_ = os.Remove(SingBoxPIDFile)
		stopCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		return TerminateCmd(stopCtx, targetCmd)
	}

	// Если процесс был унаследован после self-exec (s.cmd == nil), останавливаем его по PID-файлу
	if data, err := os.ReadFile(SingBoxPIDFile); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
			killPIDSafely(pid, "/tmp/run/cheburnet/sing-box.json")
		}
	}
	_ = os.Remove(SingBoxPIDFile)
	return nil
}

func (s *SingBoxEngine) LastLogs() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logBuf != nil {
		return s.logBuf.String()
	}
	return ""
}

func (s *SingBoxEngine) CollectMetrics(ctx context.Context) (*UnifiedMetrics, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:9090/proxies", nil)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.cfg != nil && strings.TrimSpace(s.cfg.ClashAPISecret) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(s.cfg.ClashAPISecret))
	}
	s.mu.Unlock()

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		Proxies map[string]struct {
			History []struct {
				Delay int64 `json:"delay"`
			} `json:"history"`
		} `json:"proxies"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	metrics := &UnifiedMetrics{
		NodeLatencies: make(map[string]int64),
	}
	for tag, p := range result.Proxies {
		if len(p.History) > 0 {
			metrics.NodeLatencies[tag] = p.History[len(p.History)-1].Delay
		}
	}
	return metrics, nil
}
