package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"cheburnet/internal/config"
)

var reloadMu sync.Mutex

// SafeReload атомарно генерирует и проверяет валидность конфига перед перезапуском ядра
func SafeReload(ctx context.Context, eng Engine, cfg *config.CheburConfig, targetPath string) error {
	reloadMu.Lock()
	defer reloadMu.Unlock()

	if eng == nil {
		return fmt.Errorf("no active engine")
	}

	tmpPath := targetPath + ".tmp"
	if err := eng.BuildConfig(cfg, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to build %s candidate config: %w", eng.Name(), err)
	}

	if err := eng.ValidateConfig(ctx, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%s candidate validation failed: %w", eng.Name(), err)
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to replace %s config: %w", eng.Name(), err)
	}

	_ = eng.Stop()
	time.Sleep(100 * time.Millisecond)

	if err := eng.Start(ctx, targetPath); err != nil {
		return fmt.Errorf("failed to start %s engine: %w", eng.Name(), err)
	}

	log.Printf("[engine-reload] %s engine reloaded successfully", eng.Name())
	return nil
}
