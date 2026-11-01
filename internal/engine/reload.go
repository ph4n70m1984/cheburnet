package engine

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"sync"

	"cheburnet/internal/engine/xray"
)

var reloadMu sync.Mutex

func (e *Engine) Reload(ctx context.Context) error {
	reloadMu.Lock()
	defer reloadMu.Unlock()

	cfg := e.state.Get()
	configDir := "/tmp/run/cheburnet"
	configPath := filepath.Join(configDir, "xray.json")

	builder := xray.NewBuilder()
	if err := builder.Build(cfg, configPath); err != nil {
		return fmt.Errorf("failed to generate xray config: %w", err)
	}

	if err := e.process.Restart(ctx); err != nil {
		return fmt.Errorf("failed to restart xray process: %w", err)
	}

	log.Println("[engine-reload] Xray configuration reloaded and applied successfully")
	return nil
}
