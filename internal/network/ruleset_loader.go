package network

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	RulesStorageDir       = "/tmp/cheburnet/rulesets"
	TempDownloadDir       = "/tmp"
	DownloadTimeout       = 30 * time.Second
	MaxRawRulesetDownload = 15 << 20 // 15 MiB лимит для сырого списка правил
	TachyonSubnetsBaseURL = "https://raw.githubusercontent.com/Dushnilin/tachyon-lists/main/release/subnets"
)

type CompressedRulesetLoader struct {
	storageDir string
	client     *http.Client
	downloadMu sync.Map
}

func NewCompressedRulesetLoader() *CompressedRulesetLoader {
	_ = os.MkdirAll(RulesStorageDir, 0755)
	return &CompressedRulesetLoader{
		storageDir: RulesStorageDir,
		client: &http.Client{
			Timeout:   DownloadTimeout,
			Transport: NewBypassTransport(DownloadTimeout, EmergencyDirectMarkInt),
		},
	}
}

func HasCIDRSubnets(rulesetName string) bool {
	switch strings.ToLower(strings.TrimSpace(rulesetName)) {
	case "telegram",
		"discord",
		"discord_voice",
		"meta",
		"twitter",
		"zoom_teams",
		"google_meet",
		"netflix",
		"games_all",
		"callofduty",
		"origin",
		"playstation",
		"pubg",
		"roblox",
		"cs2_dota2",
		"cloudflare",
		"cloudfront",
		"fastly",
		"hetzner",
		"ovh",
		"digitalocean",
		"doh_dot_dns",
		"vps_clouds",
		"tor",
		"ru_whitelist",
		"ru_domains",
		"ru_blocked",
		"ru_blocked_all",
		"antifilter",
		"refilter",
		"et_spamhaus_block",
		"hagezi_tif_ip_block",
		"botnet_attackers_ip_block":
		return true
	default:
		return false
	}
}

func (l *CompressedRulesetLoader) getFileMutex(key string) *sync.Mutex {
	m, _ := l.downloadMu.LoadOrStore(key, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (l *CompressedRulesetLoader) GetSubnets(rulesetName string) ([]string, error) {
	normName := l.normalizeName(rulesetName)
	if normName == "" {
		return nil, nil
	}

	if !HasCIDRSubnets(normName) {
		return nil, nil
	}

	targetGz := filepath.Join(l.storageDir, fmt.Sprintf("%s.txt.gz", normName))

	mu := l.getFileMutex(normName)
	mu.Lock()
	defer mu.Unlock()

	if stat, err := os.Stat(targetGz); os.IsNotExist(err) || (err == nil && stat.Size() <= 30) {
		if err := l.downloadAndCompressAtomic(normName, targetGz); err != nil {
			log.Printf("[ruleset] WARN: Failed to download subnets for '%s': %v", normName, err)
			return nil, nil
		}
	}

	return l.readCIDRsFromGz(targetGz)
}

func (l *CompressedRulesetLoader) UpdateRuleset(rulesetName string) error {
	normName := l.normalizeName(rulesetName)
	if normName == "" || !HasCIDRSubnets(normName) {
		return nil
	}

	mu := l.getFileMutex(normName)
	mu.Lock()
	defer mu.Unlock()

	targetGz := filepath.Join(l.storageDir, fmt.Sprintf("%s.txt.gz", normName))
	return l.downloadAndCompressAtomic(normName, targetGz)
}

func (l *CompressedRulesetLoader) normalizeName(name string) string {
	clean := strings.ToLower(strings.TrimSpace(name))
	clean = strings.ReplaceAll(clean, "-", "_")
	return clean
}

func (l *CompressedRulesetLoader) downloadAndCompressAtomic(rulesetName, targetGz string) error {
	candidates := []string{
		fmt.Sprintf("%s/ipv4/%s.lst", TachyonSubnetsBaseURL, rulesetName),
		fmt.Sprintf("%s/%s.lst", TachyonSubnetsBaseURL, rulesetName),
	}

	var resp *http.Response
	var lastErr error

	ctx, cancel := context.WithTimeout(context.Background(), DownloadTimeout)
	defer cancel()

	for _, u := range candidates {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if reqErr != nil {
			lastErr = reqErr
			continue
		}
		req.Header.Set("User-Agent", "CheburNET-Daemon")

		r, doErr := l.client.Do(req)
		if doErr == nil && r.StatusCode == http.StatusOK {
			resp = r
			break
		}
		if doErr != nil {
			lastErr = doErr
		} else if r != nil {
			lastErr = fmt.Errorf("HTTP %d from %s", r.StatusCode, u)
			_ = r.Body.Close()
		}
	}

	if resp == nil {
		return fmt.Errorf("subnets for ruleset '%s' not found on remote (last error: %w)", rulesetName, lastErr)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
	}()

	tmpFile, err := os.CreateTemp(TempDownloadDir, fmt.Sprintf("%s-*.txt.gz.tmp", rulesetName))
	if err != nil {
		return fmt.Errorf("create tmp file: %w", err)
	}
	tmpGz := tmpFile.Name()
	defer os.Remove(tmpGz)

	gzWriter, err := gzip.NewWriterLevel(tmpFile, gzip.BestSpeed)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}

	limitedBody := io.LimitReader(resp.Body, MaxRawRulesetDownload+1)
	written, err := io.Copy(gzWriter, limitedBody)
	_ = gzWriter.Close()
	_ = tmpFile.Close()

	if err != nil {
		return fmt.Errorf("gzip stream copy failed: %w", err)
	}
	if written > MaxRawRulesetDownload {
		return fmt.Errorf("ruleset '%s' exceeded max download limit of %d bytes", rulesetName, MaxRawRulesetDownload)
	}

	if err := l.validateGzFile(tmpGz); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	return l.safeCopyToFlash(tmpGz, targetGz)
}

func (l *CompressedRulesetLoader) validateGzFile(filePath string) error {
	count := 0
	err := l.StreamCIDRsFromGz(filePath, func(cidr string) error {
		count++
		if count >= 1 {
			return io.EOF
		}
		return nil
	})
	if err != nil && err != io.EOF {
		return err
	}
	if count == 0 {
		return fmt.Errorf("archive contains 0 valid subnets")
	}
	return nil
}

func (l *CompressedRulesetLoader) StreamCIDRsFromGz(filePath string, onSubnet func(cidr string) error) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("gzip init: %w", err)
	}
	defer gzReader.Close()

	scanner := bufio.NewScanner(gzReader)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, 64*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if _, ipNet, err := net.ParseCIDR(line); err == nil {
			if ipNet.IP.To4() == nil {
				continue
			}
			if err := onSubnet(ipNet.String()); err != nil {
				return err
			}
			continue
		}

		if ip := net.ParseIP(line); ip != nil && ip.To4() != nil {
			if err := onSubnet(ip.To4().String() + "/32"); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (l *CompressedRulesetLoader) readCIDRsFromGz(filePath string) ([]string, error) {
	var subnets []string
	err := l.StreamCIDRsFromGz(filePath, func(cidr string) error {
		subnets = append(subnets, cidr)
		return nil
	})
	return subnets, err
}

func (l *CompressedRulesetLoader) safeCopyToFlash(src, dst string) error {
	dstDir := filepath.Dir(dst)
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return err
	}

	tmpFile, err := os.CreateTemp(dstDir, filepath.Base(dst)+"-*.tmp")
	if err != nil {
		return err
	}
	dstTmp := tmpFile.Name()
	defer os.Remove(dstTmp)

	s, err := os.Open(src)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}
	defer s.Close()

	if _, err := io.Copy(tmpFile, s); err != nil {
		_ = tmpFile.Close()
		return err
	}
	_ = tmpFile.Sync()
	_ = tmpFile.Close()

	if err := os.Rename(dstTmp, dst); err != nil {
		return err
	}

	if d, err := os.Open(dstDir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}

	return nil
}
