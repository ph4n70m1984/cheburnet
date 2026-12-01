package singbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"cheburnet/internal/config"
)

type Capabilities struct {
	BinaryPath      string
	Major           int
	Minor           int
	Patch           int
	HasXHTTP        bool
	HasAWG          bool
	HasFallbacks    bool
	HasVLESSEncrypt bool
	Tags            map[string]bool
	Features        map[string]bool
}

var (
	capsMu       sync.RWMutex
	activeBinary string
	cachedCaps   = make(map[string]*Capabilities)
)

func SetBinaryPath(binPath string) {
	capsMu.Lock()
	defer capsMu.Unlock()
	activeBinary = binPath
}

func resolveSingBoxBin(binPath string) string {
	if binPath != "" {
		if resolved, err := exec.LookPath(binPath); err == nil {
			return resolved
		}
		if _, err := os.Stat(binPath); err == nil {
			return binPath
		}
	}

	capsMu.RLock()
	currentActive := activeBinary
	capsMu.RUnlock()

	if currentActive != "" {
		return currentActive
	}

	candidates := []string{
		"/usr/bin/sing-box",
		"/usr/bin/podkop-engine",
		"sing-box",
		"podkop-engine",
	}

	for _, candidate := range candidates {
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved
		}
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/usr/bin/sing-box"
}

func ResetCapabilitiesCache() {
	capsMu.Lock()
	defer capsMu.Unlock()
	cachedCaps = make(map[string]*Capabilities)
}

func InspectBinary(binPath string) *Capabilities {
	resolved := resolveSingBoxBin(binPath)

	capsMu.RLock()
	if c, ok := cachedCaps[resolved]; ok {
		capsMu.RUnlock()
		return c
	}
	capsMu.RUnlock()

	capsMu.Lock()
	defer capsMu.Unlock()

	if c, ok := cachedCaps[resolved]; ok {
		return c
	}

	caps := &Capabilities{
		BinaryPath: resolved,
		Tags:       make(map[string]bool),
		Features:   make(map[string]bool),
		HasXHTTP:   true, // podkop-engine поддерживает XHTTP нативно
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, resolved, "version")
	outBytes, _ := cmd.CombinedOutput()
	output := string(outBytes)
	lowerOutput := strings.ToLower(output)

	re := regexp.MustCompile(`version\s+v?(\d+)\.(\d+)(?:\.(\d+))?`)
	if matches := re.FindStringSubmatch(output); len(matches) >= 3 {
		caps.Major, _ = strconv.Atoi(matches[1])
		caps.Minor, _ = strconv.Atoi(matches[2])
		if len(matches) > 3 && matches[3] != "" {
			caps.Patch, _ = strconv.Atoi(matches[3])
		}
	}

	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Tags:") {
			tagStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "Tags:"))
			for _, t := range strings.Split(tagStr, ",") {
				t = strings.TrimSpace(t)
				if t != "" {
					caps.Tags[t] = true
				}
			}
		} else if strings.HasPrefix(trimmed, "Features:") {
			featStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "Features:"))
			for _, f := range strings.Split(featStr, ",") {
				f = strings.TrimSpace(f)
				if f != "" {
					caps.Features[f] = true
				}
			}
		}
	}

	if caps.Tags["with_awg"] || caps.Tags["with_amneziawg"] {
		caps.HasAWG = true
	}
	if caps.Features["urltest.fallbacks"] || strings.Contains(lowerOutput, "urltest.fallbacks") {
		caps.HasFallbacks = true
	}
	if caps.Features["vless-encryption"] || strings.Contains(lowerOutput, "vless-encryption") {
		caps.HasVLESSEncrypt = true
	}

	cachedCaps[resolved] = caps
	return caps
}

func SupportsXHTTP(binPath string) bool {
	return InspectBinary(binPath).HasXHTTP
}

func SupportsFallbacks(binPath string) bool {
	return InspectBinary(binPath).HasFallbacks
}

func SupportsVLESSEncryption(binPath string) bool {
	return InspectBinary(binPath).HasVLESSEncrypt
}

func buildXHTTPTransport(node *config.GenericNode, binPath string) (map[string]interface{}, error) {
	if !SupportsXHTTP(binPath) {
		return nil, fmt.Errorf("skipped: transport '%s' is not supported by podkop-engine", node.Network)
	}

	tagLower := strings.ToLower(node.Tag)
	addrLower := strings.ToLower(node.Address)
	hostLower := strings.ToLower(node.Host)
	sniLower := strings.ToLower(node.SNI)

	isBridge := strings.Contains(tagLower, "bridge") ||
		strings.Contains(addrLower, "bridge") ||
		strings.Contains(hostLower, "bridge") ||
		strings.Contains(sniLower, "bridge")

	mode := strings.TrimSpace(node.XHTTPMode)
	if mode == "" || mode == "auto" {
		if isBridge {
			mode = "packet-up"
		} else {
			mode = "auto"
		}
	}

	path := strings.TrimSpace(node.Path)
	if path == "" {
		path = "/"
	}

	padding := strings.TrimSpace(node.XHTTPPadding)
	if padding == "" || padding == "0" || padding == "false" || padding == "none" {
		if isBridge {
			padding = "500-2000"
		} else {
			padding = "100-1000"
		}
	}

	headers := make(map[string]string)
	for k, v := range node.XHTTPHeaders {
		headers[k] = v
	}

	transport := map[string]interface{}{
		"type":            "xhttp",
		"mode":            mode,
		"path":            path,
		"headers":         headers,
		"x_padding_bytes": padding,
		"no_grpc_header":  node.XHTTPNoGRPC,
		"xmux": map[string]interface{}{
			"max_concurrency":     "16-32",
			"h_max_request_times": "600-900",
		},
	}

	if isBridge || mode == "packet-up" {
		transport["sc_max_each_post_bytes"] = 1000000
		transport["sc_min_posts_interval_ms"] = 30
	}

	if host := strings.TrimSpace(node.Host); host != "" {
		transport["host"] = host
	} else if node.SNI != "" {
		transport["host"] = strings.TrimSpace(node.SNI)
	}

	return transport, nil
}
