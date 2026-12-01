package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cheburnet/internal/engine/singbox"
)

type EngineType string

const (
	EnginePodkop EngineType = "podkop-engine"
)

type BinaryInfo struct {
	Path            string
	VersionRaw      string
	Major           int
	Minor           int
	Patch           int
	HasXHTTP        bool
	HasAWG          bool
	HasFallbacks    bool
	HasVLESSEncrypt bool
	Tags            []string
	Features        []string
}

// CheckBinary валидирует наличие, исполняемость и возможности бинарника podkop-engine
func CheckBinary(binPath string) (*BinaryInfo, error) {
	fi, err := os.Stat(binPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("бинарник podkop-engine не найден по пути: %s", binPath)
		}
		return nil, fmt.Errorf("ошибка доступа к бинарнику: %w", err)
	}

	if fi.Mode()&0111 == 0 {
		return nil, fmt.Errorf("файл %s не имеет прав на выполнение (chmod +x)", binPath)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("сбой выполнения '%s version': %w (вывод: %s)", binPath, err, strings.TrimSpace(out.String()))
	}

	output := out.String()
	lines := strings.Split(output, "\n")
	firstLine := ""
	if len(lines) > 0 {
		firstLine = strings.TrimSpace(lines[0])
	}

	info := &BinaryInfo{
		Path:            binPath,
		VersionRaw:      firstLine,
		HasXHTTP:        true,
		HasFallbacks:    true,
		HasVLESSEncrypt: true,
		Tags:            make([]string, 0),
		Features:        make([]string, 0),
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Tags:") {
			tagStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "Tags:"))
			for _, t := range strings.Split(tagStr, ",") {
				t = strings.TrimSpace(t)
				if t != "" {
					info.Tags = append(info.Tags, t)
					if t == "with_awg" || t == "with_amneziawg" {
						info.HasAWG = true
					}
				}
			}
		} else if strings.HasPrefix(trimmed, "Features:") {
			featStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "Features:"))
			for _, f := range strings.Split(featStr, ",") {
				f = strings.TrimSpace(f)
				if f != "" {
					info.Features = append(info.Features, f)
				}
			}
		}
	}

	re := regexp.MustCompile(`v?(\d+)\.(\d+)(?:\.(\d+))?`)
	matches := re.FindStringSubmatch(output)
	if len(matches) >= 3 {
		info.Major, _ = strconv.Atoi(matches[1])
		info.Minor, _ = strconv.Atoi(matches[2])
		if len(matches) > 3 && matches[3] != "" {
			info.Patch, _ = strconv.Atoi(matches[3])
		}
	} else {
		return nil, fmt.Errorf("не удалось определить версию podkop-engine из вывода: %q", info.VersionRaw)
	}

	singbox.SetBinaryPath(binPath)
	return info, nil
}

func TestConfig(binPath string, configPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "check", "-c", configPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("валидация конфига провалена: %w (вывод: %s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
