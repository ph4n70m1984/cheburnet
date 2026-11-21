package updater

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"cheburnet/internal/network"
)

const (
	XrayBinPath      = "/usr/bin/xray"
	XrayAssetDir     = "/usr/share/xray"
	XrayVersionFile  = "/etc/cheburnet/xray-version"
	XrayGitHubRepo   = "XTLS/Xray-core"
	maxDownloadBytes = 60 * 1024 * 1024 // 60 МБ лимит для защиты RAM /tmp
)

var sha256Regex = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)

type ComponentStatus struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	HasUpdate bool   `json:"has_update"`
	Installed bool   `json:"installed"`
}

type UpdateReport struct {
	CheburNet     ComponentStatus `json:"cheburnet"`
	Xray          ComponentStatus `json:"xray"`
	AutoUpdate    bool            `json:"auto_update"`
	UpdateChannel string          `json:"update_channel"`
	PkgManager    string          `json:"pkg_manager"`
}

type releaseAsset struct {
	Name string
	URL  string
}

type githubReleaseItem struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

type Manager struct {
	mu            sync.Mutex
	githubRepo    string
	currentVer    string
	updateChannel string // "release" или "beta"
	httpClient    *http.Client
	isUpgrading   bool
	pkgManager    string
	targetArch    string
}

func NewManager(repo, currentVer, channel string, mixedPort int, engineAliveChecker func() bool) *Manager {
	if channel == "" {
		channel = "release"
	}
	pkgMgr := detectPackageManager()
	arch := detectTargetArch(pkgMgr)

	transport := network.NewSmartTransport(30*time.Second, mixedPort, engineAliveChecker)

	return &Manager{
		githubRepo:    repo,
		currentVer:    currentVer,
		updateChannel: strings.ToLower(channel),
		httpClient: &http.Client{
			Timeout:   120 * time.Second,
			Transport: transport,
		},
		pkgManager: pkgMgr,
		targetArch: arch,
	}
}

func (m *Manager) SetUpdateChannel(channel string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if channel == "" {
		channel = "release"
	}
	m.updateChannel = strings.ToLower(channel)
}

func (m *Manager) GetUpdateChannel() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateChannel
}

func checkFreeSpaceBytes(path string) (uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "df", "-k", path).Output()
	if err != nil {
		if runtime.GOOS != "linux" {
			return 1024 * 1024 * 1024, nil
		}
		return 0, fmt.Errorf("ошибка вызова df для %s: %w", path, err)
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return 0, fmt.Errorf("неожиданный формат вывода df: %s", string(out))
	}

	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, fmt.Errorf("не удалось распарсить поля df: %s", lines[len(lines)-1])
	}

	availKb, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("ошибка парсинга доступного места: %w", err)
	}

	return availKb * 1024, nil
}

func ensureSpace(path string, requiredBytes uint64, description string) error {
	free, err := checkFreeSpaceBytes(path)
	if err != nil {
		if path != "/tmp" {
			return ensureSpace("/tmp", requiredBytes, description)
		}
		return fmt.Errorf("ошибка проверки хранилища %s (%s): %w", description, path, err)
	}

	if free < requiredBytes {
		freeMB := float64(free) / (1024 * 1024)
		reqMB := float64(requiredBytes) / (1024 * 1024)
		return fmt.Errorf("недостаточно места для %s: доступно %.1f МБ, требуется минимум %.1f МБ", description, freeMB, reqMB)
	}
	return nil
}

func detectPackageManager() string {
	if _, err := exec.LookPath("apk"); err == nil {
		return "apk"
	}
	return "opkg"
}

func detectTargetArch(pkgMgr string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if pkgMgr == "apk" {
		if archBytes, err := os.ReadFile("/etc/apk/arch"); err == nil {
			firstLine := strings.TrimSpace(strings.Split(string(archBytes), "\n")[0])
			if firstLine != "" {
				return firstLine
			}
		}

		out, err := exec.CommandContext(ctx, "apk", "--print-arch").Output()
		if err == nil {
			arch := strings.TrimSpace(string(out))
			if arch != "" {
				if arch == "aarch64" {
					return "aarch64_cortex-a53"
				}
				return arch
			}
		}
	} else {
		out, err := exec.CommandContext(ctx, "opkg", "print-architecture").Output()
		if err == nil {
			var chosenArch string
			lines := strings.Split(string(out), "\n")
			for _, line := range lines {
				parts := strings.Fields(line)
				if len(parts) >= 2 && parts[0] == "arch" {
					if parts[1] != "all" && parts[1] != "noarch" {
						chosenArch = parts[1]
					}
				}
			}
			if chosenArch != "" {
				return chosenArch
			}
		}
	}

	switch runtime.GOARCH {
	case "arm64":
		return "aarch64_cortex-a53"
	case "arm":
		return "arm_cortex-a7_neon-vfpv4"
	case "mipsle":
		return "mipsel_24kc"
	case "mips":
		return "mips_24kc"
	default:
		return runtime.GOARCH
	}
}

func xrayReleaseArchSuffix() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64-v8a"
	case "arm":
		return "arm32-v7a"
	case "amd64":
		return "64"
	case "386":
		return "32"
	case "mips":
		return "mips32"
	case "mipsle":
		return "mips32le"
	case "mips64":
		return "mips64"
	case "mips64le":
		return "mips64le"
	case "riscv64":
		return "riscv64"
	default:
		return "arm64-v8a"
	}
}

type semVerParts struct {
	major      int
	minor      int
	patch      int
	build      int
	isPre      bool
	preRelease int
}

func parseSemVerExtended(v string) semVerParts {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	res := semVerParts{}

	var preStr string
	if idx := strings.Index(v, "-"); idx != -1 {
		preStr = strings.ToLower(v[idx+1:])
		v = v[:idx]
		res.isPre = true
	} else if strings.Contains(strings.ToLower(v), "_p") {
		v = strings.ReplaceAll(v, "_p", ".")
	}

	parts := strings.Split(v, ".")
	if len(parts) > 0 {
		res.major, _ = strconv.Atoi(parts[0])
	}
	if len(parts) > 1 {
		res.minor, _ = strconv.Atoi(parts[1])
	}
	if len(parts) > 2 {
		res.patch, _ = strconv.Atoi(parts[2])
	}
	if len(parts) > 3 {
		res.build, _ = strconv.Atoi(parts[3])
	}

	if res.isPre && preStr != "" {
		re := regexp.MustCompile(`\d+`)
		if num := re.FindString(preStr); num != "" {
			res.preRelease, _ = strconv.Atoi(num)
		}
	}

	return res
}

func isNewerVersion(remote, current string) bool {
	r := parseSemVerExtended(remote)
	c := parseSemVerExtended(current)

	if r.major != c.major {
		return r.major > c.major
	}
	if r.minor != c.minor {
		return r.minor > c.minor
	}
	if r.patch != c.patch {
		return r.patch > c.patch
	}
	if r.build != c.build {
		return r.build > c.build
	}

	if !r.isPre && c.isPre {
		return true
	}
	if r.isPre && !c.isPre {
		return false
	}
	if r.isPre && c.isPre {
		return r.preRelease > c.preRelease
	}

	return false
}

func (m *Manager) CheckUpdates(ctx context.Context, autoUpdate bool) (*UpdateReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	xrayStatus := m.checkXrayStatus(ctx)

	chStatus := ComponentStatus{
		Current:   strings.TrimPrefix(m.currentVer, "v"),
		Installed: true,
	}

	latestTag, _, _, err := m.fetchGitHubReleaseByChannel(ctx)
	if err == nil {
		cleanLatest := strings.TrimPrefix(latestTag, "v")
		chStatus.Latest = cleanLatest
		chStatus.HasUpdate = cleanLatest != "" && isNewerVersion(cleanLatest, chStatus.Current)
	}

	report := &UpdateReport{
		CheburNet:     chStatus,
		Xray:          xrayStatus,
		AutoUpdate:    autoUpdate,
		UpdateChannel: m.updateChannel,
		PkgManager:    m.pkgManager,
	}

	return report, nil
}

func (m *Manager) checkXrayStatus(ctx context.Context) ComponentStatus {
	st := ComponentStatus{}

	binPath := XrayBinPath
	if _, err := os.Stat(binPath); os.IsNotExist(err) {
		if lp, err := exec.LookPath("xray"); err == nil {
			binPath = lp
		} else {
			st.Installed = false
			st.HasUpdate = true
			return st
		}
	}

	st.Installed = true

	if verBytes, err := os.ReadFile(XrayVersionFile); err == nil {
		v := strings.TrimPrefix(strings.TrimSpace(string(verBytes)), "v")
		if v != "" {
			st.Current = v
		}
	}

	if st.Current == "" {
		out, err := exec.CommandContext(ctx, binPath, "version").CombinedOutput()
		if err == nil && len(out) > 0 {
			re := regexp.MustCompile(`Xray\s+([^\s\n]+)`)
			matches := re.FindStringSubmatch(string(out))
			if len(matches) >= 2 {
				st.Current = strings.TrimPrefix(matches[1], "v")
			} else {
				st.Current = "installed"
			}
		} else {
			st.Current = "unknown"
		}
	}

	latestXray, _, err := m.fetchLatestXrayRelease(ctx)
	if err == nil && latestXray != "" {
		cleanLatest := strings.TrimPrefix(latestXray, "v")
		st.Latest = cleanLatest
		if st.Current != "installed" && st.Current != "unknown" {
			st.HasUpdate = isNewerVersion(cleanLatest, st.Current)
		}
	} else {
		st.Latest = st.Current
	}

	return st
}

func (m *Manager) fetchLatestXrayRelease(ctx context.Context) (string, string, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", XrayGitHubRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "CheburNet-Updater")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("github xray api status %d", resp.StatusCode)
	}

	var rel githubReleaseItem
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", "", err
	}

	targetZip := fmt.Sprintf("Xray-linux-%s.zip", xrayReleaseArchSuffix())
	var downloadURL string
	for _, a := range rel.Assets {
		if a.Name == targetZip {
			downloadURL = a.BrowserDownloadURL
			break
		}
	}

	return strings.TrimPrefix(rel.TagName, "v"), downloadURL, nil
}

func (m *Manager) UpgradeXrayCore(ctx context.Context) error {
	const minTmpSpace = 25 * 1024 * 1024
	const minOverlaySpace = 30 * 1024 * 1024

	if err := ensureSpace("/tmp", minTmpSpace, "загрузки Xray-core в /tmp"); err != nil {
		return err
	}

	destCheck := "/overlay"
	if _, err := os.Stat(destCheck); err != nil {
		destCheck = "/"
	}
	if err := ensureSpace(destCheck, minOverlaySpace, "установки Xray-core в системный раздел"); err != nil {
		return fmt.Errorf("отмена обновления xray: %w", err)
	}

	latestTag, downloadURL, err := m.fetchLatestXrayRelease(ctx)
	if err != nil {
		return fmt.Errorf("не удалось получить информацию о релизе Xray-core: %w", err)
	}
	if downloadURL == "" {
		return fmt.Errorf("архив для архитектуры %s не найден в релизе %s", xrayReleaseArchSuffix(), latestTag)
	}

	tmpZip := filepath.Join("/tmp", fmt.Sprintf("xray_%s.zip", latestTag))
	defer os.Remove(tmpZip)

	log.Printf("[INFO] Скачивание Xray-core %s: %s", latestTag, downloadURL)
	if err := m.downloadFile(ctx, downloadURL, tmpZip); err != nil {
		return fmt.Errorf("сбой загрузки Xray-core: %w", err)
	}

	r, err := zip.OpenReader(tmpZip)
	if err != nil {
		return fmt.Errorf("ошибка открытия архива Xray-core: %w", err)
	}
	defer r.Close()

	_ = os.MkdirAll(XrayAssetDir, 0755)
	tmpBin := XrayBinPath + ".new"
	extractedBin := false

	for _, f := range r.File {
		base := filepath.Base(f.Name)
		if base == "xray" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			out, err := os.OpenFile(tmpBin, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
			if err != nil {
				_ = rc.Close()
				return err
			}
			_, copyErr := io.Copy(out, rc)
			_ = out.Close()
			_ = rc.Close()
			if copyErr != nil {
				_ = os.Remove(tmpBin)
				return copyErr
			}
			extractedBin = true
		} else if base == "geoip.dat" {
			rc, err := f.Open()
			if err == nil {
				tmpGeo := filepath.Join(XrayAssetDir, "geoip.dat.tmp")
				if out, oErr := os.OpenFile(tmpGeo, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644); oErr == nil {
					_, cErr := io.Copy(out, rc)
					_ = out.Close()
					if cErr == nil {
						_ = os.Rename(tmpGeo, filepath.Join(XrayAssetDir, "geoip.dat"))
					} else {
						_ = os.Remove(tmpGeo)
					}
				}
				_ = rc.Close()
			}
		}
	}

	if !extractedBin {
		return fmt.Errorf("исполняемый файл xray не найден в архиве")
	}

	if out, vErr := exec.CommandContext(ctx, tmpBin, "version").CombinedOutput(); vErr != nil {
		_ = os.Remove(tmpBin)
		return fmt.Errorf("проверка нового бинарника xray провалилась: %w (%s)", vErr, strings.TrimSpace(string(out)))
	}

	if err := os.Rename(tmpBin, XrayBinPath); err != nil {
		_ = os.Remove(tmpBin)
		return fmt.Errorf("ошибка замены %s: %w", XrayBinPath, err)
	}

	_ = os.MkdirAll(filepath.Dir(XrayVersionFile), 0755)
	_ = os.WriteFile(XrayVersionFile, []byte(latestTag+"\n"), 0644)

	log.Printf("[INFO] Xray-core успешно обновлен до версии %s", latestTag)
	return nil
}

func (m *Manager) UpgradeCores(ctx context.Context, pkgs ...string) error {
	return m.UpgradeXrayCore(ctx)
}

func (m *Manager) fetchGitHubReleaseByChannel(ctx context.Context) (tag string, pkgAsset releaseAsset, checksumsURL string, err error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=20", m.githubRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", releaseAsset{}, "", fmt.Errorf("create release request: %w", err)
	}
	req.Header.Set("User-Agent", "CheburNet-Updater")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", releaseAsset{}, "", fmt.Errorf("github api request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", releaseAsset{}, "", fmt.Errorf("github api returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var releases []githubReleaseItem
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return "", releaseAsset{}, "", fmt.Errorf("decode github releases: %w", err)
	}

	if len(releases) == 0 {
		return "", releaseAsset{}, "", fmt.Errorf("в репозитории нет доступных релизов")
	}

	var targetRelease *githubReleaseItem

	for i := range releases {
		rel := &releases[i]
		if rel.Draft {
			continue
		}

		tagNameLower := strings.ToLower(rel.TagName)

		if m.updateChannel == "release" {
			if rel.Prerelease || strings.Contains(tagNameLower, "beta") ||
				strings.Contains(tagNameLower, "rc") || strings.Contains(tagNameLower, "dev") {
				continue
			}
		}

		if targetRelease == nil {
			targetRelease = rel
		} else if isNewerVersion(rel.TagName, targetRelease.TagName) {
			targetRelease = rel
		}
	}

	if targetRelease == nil {
		return "", releaseAsset{}, "", fmt.Errorf("подходящих релизов для канала %s не найдено", m.updateChannel)
	}

	tag = strings.TrimPrefix(targetRelease.TagName, "v")

	targetExt := ".ipk"
	if m.pkgManager == "apk" {
		targetExt = ".apk"
	}

	targetArchLower := strings.ToLower(m.targetArch)
	var bestPkgAsset releaseAsset
	var fallbackPkgAsset releaseAsset

	for _, a := range targetRelease.Assets {
		name := strings.ToLower(a.Name)
		if strings.Contains(name, "sha256") || strings.Contains(name, "checksum") {
			checksumsURL = a.BrowserDownloadURL
		}

		if strings.HasSuffix(name, targetExt) {
			if m.pkgManager == "apk" {
				if strings.Contains(name, "_p") && strings.Contains(name, targetArchLower) {
					bestPkgAsset = releaseAsset{Name: a.Name, URL: a.BrowserDownloadURL}
				} else if strings.Contains(name, targetArchLower) && bestPkgAsset.URL == "" {
					fallbackPkgAsset = releaseAsset{Name: a.Name, URL: a.BrowserDownloadURL}
				} else if strings.Contains(name, runtime.GOARCH) && fallbackPkgAsset.URL == "" && bestPkgAsset.URL == "" {
					fallbackPkgAsset = releaseAsset{Name: a.Name, URL: a.BrowserDownloadURL}
				}
			} else {
				if strings.Contains(name, targetArchLower) {
					bestPkgAsset = releaseAsset{Name: a.Name, URL: a.BrowserDownloadURL}
				} else if strings.Contains(name, runtime.GOARCH) && fallbackPkgAsset.URL == "" {
					fallbackPkgAsset = releaseAsset{Name: a.Name, URL: a.BrowserDownloadURL}
				}
			}
		}
	}

	if bestPkgAsset.URL != "" {
		pkgAsset = bestPkgAsset
	} else {
		pkgAsset = fallbackPkgAsset
	}

	return tag, pkgAsset, checksumsURL, nil
}

func (m *Manager) fetchExpectedSHA256(ctx context.Context, checksumsURL, filename string) (string, error) {
	if strings.TrimSpace(checksumsURL) == "" {
		return "", fmt.Errorf("манифест контрольных сумм sha256 отсутствует в релизе")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", fmt.Errorf("create checksums request: %w", err)
	}
	req.Header.Set("User-Agent", "CheburNet-Updater")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to download checksums: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to download checksums: status code %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		parts := strings.Fields(line)
		if len(parts) >= 2 {
			hashCandidate := strings.ToLower(parts[0])
			baseName := filepath.Base(strings.TrimPrefix(parts[1], "*"))
			if baseName == filename {
				if !sha256Regex.MatchString(hashCandidate) {
					return "", fmt.Errorf("некорректный формат sha256 хеша (%s) для %s", hashCandidate, filename)
				}
				return hashCandidate, nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan checksums file: %w", err)
	}

	return "", fmt.Errorf("контрольная сумма для файла %s не найдена в манифесте", filename)
}

func (m *Manager) verifyFileSHA256(filePath, expectedHash string) error {
	expectedHash = strings.TrimSpace(strings.ToLower(expectedHash))
	if !sha256Regex.MatchString(expectedHash) {
		return fmt.Errorf("проверка отменена: не передан валидный 64-символьный SHA256")
	}

	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("не удалось открыть скачанный файл для проверки: %w", err)
	}
	defer file.Close()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return fmt.Errorf("ошибка вычисления хеша: %w", err)
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualHash, expectedHash) {
		return fmt.Errorf("несовпадение sha256: ожидался %s, получен %s", expectedHash, actualHash)
	}

	log.Printf("[INFO] Контрольная сумма SHA256 проверена успешно (%s)", actualHash)
	return nil
}

func (m *Manager) UpgradePackage(ctx context.Context) error {
	const minPkgTmpSpace = 15 * 1024 * 1024
	const minOverlaySpace = 10 * 1024 * 1024

	if err := ensureSpace("/tmp", minPkgTmpSpace, "загрузки обновления в /tmp"); err != nil {
		return err
	}

	destCheck := "/overlay"
	if _, err := os.Stat(destCheck); err != nil {
		destCheck = "/"
	}
	if err := ensureSpace(destCheck, minOverlaySpace, "установки в системный раздел"); err != nil {
		return err
	}

	tag, pkgAsset, checksumsURL, err := m.fetchGitHubReleaseByChannel(ctx)
	if err != nil {
		return fmt.Errorf("сбой поиска релиза: %w", err)
	}

	if pkgAsset.URL == "" {
		return fmt.Errorf("в релизе %s не найден установочный пакет (.ipk/.apk) для архитектуры %s", tag, m.targetArch)
	}

	const uciCfgPath = "/etc/config/cheburnet"
	backupCfgPath := "/tmp/cheburnet_uci_preserved.bak"

	savedConfig := false
	if cfgData, readErr := os.ReadFile(uciCfgPath); readErr == nil && len(cfgData) > 0 {
		if writeErr := os.WriteFile(backupCfgPath, cfgData, 0644); writeErr == nil {
			savedConfig = true
			defer os.Remove(backupCfgPath)
		}
	}

	restoreConfigIfNeeded := func() {
		if !savedConfig {
			return
		}
		backupData, readErr := os.ReadFile(backupCfgPath)
		if readErr != nil || len(backupData) == 0 {
			return
		}
		currData, currErr := os.ReadFile(uciCfgPath)
		if currErr != nil || len(currData) != len(backupData) {
			_ = os.WriteFile(uciCfgPath, backupData, 0644)
			log.Println("[INFO] Пользовательская конфигурация /etc/config/cheburnet восстановлена")
		}
	}

	log.Printf("[INFO] Загрузка %s пакета: %s (канал: %s)", m.pkgManager, pkgAsset.URL, m.updateChannel)
	tmpFile := filepath.Join("/tmp", pkgAsset.Name)
	defer os.Remove(tmpFile)

	if err := m.downloadFile(ctx, pkgAsset.URL, tmpFile); err != nil {
		return fmt.Errorf("ошибка скачивания пакета: %w", err)
	}

	expectedHash, err := m.fetchExpectedSHA256(ctx, checksumsURL, pkgAsset.Name)
	if err != nil {
		return fmt.Errorf("проверка целостности заблокирована: %w", err)
	}
	if err := m.verifyFileSHA256(tmpFile, expectedHash); err != nil {
		return fmt.Errorf("ошибка проверки безопасности: %w", err)
	}

	var cmd *exec.Cmd
	if m.pkgManager == "apk" {
		cmd = exec.CommandContext(ctx, "apk", "add", "--allow-untrusted", "--force-overwrite", tmpFile)
	} else {
		cmd = exec.CommandContext(ctx, "opkg", "--tmp-dir", "/tmp", "install", "--force-reinstall", tmpFile)
	}

	out, err := cmd.CombinedOutput()
	restoreConfigIfNeeded()

	if err != nil {
		return fmt.Errorf("установка через %s завершилась сбоем: %s", m.pkgManager, string(out))
	}

	log.Printf("[INFO] Пакет Chebur.NET успешно обновлен через %s", m.pkgManager)
	m.currentVer = tag
	return nil
}

func (m *Manager) downloadFile(ctx context.Context, url, targetPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create download request: %w", err)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("network request failed for %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		trimmed := strings.TrimSpace(string(errBody))
		if trimmed != "" {
			return fmt.Errorf("download error (status: %d): %s", resp.StatusCode, trimmed)
		}
		return fmt.Errorf("download error (status: %d)", resp.StatusCode)
	}

	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return fmt.Errorf("open target file %s: %w", targetPath, err)
	}
	defer out.Close()

	limitedReader := io.LimitReader(resp.Body, maxDownloadBytes+1)
	written, err := io.Copy(out, limitedReader)
	if err != nil {
		return fmt.Errorf("write payload to %s: %w", targetPath, err)
	}
	if written > maxDownloadBytes {
		_ = os.Remove(targetPath)
		return fmt.Errorf("размер файла превысил лимит %d МБ", maxDownloadBytes/(1024*1024))
	}

	return nil
}

func (m *Manager) PerformUpgrade(ctx context.Context, target string) error {
	m.mu.Lock()
	if m.isUpgrading {
		m.mu.Unlock()
		return fmt.Errorf("процесс обновления уже выполняется")
	}
	m.isUpgrading = true
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.isUpgrading = false
		m.mu.Unlock()
	}()

	switch target {
	case "xray", "cores":
		return m.UpgradeXrayCore(ctx)
	case "cheburnet":
		return m.UpgradePackage(ctx)
	case "all":
		report, err := m.CheckUpdates(ctx, false)
		if err != nil {
			return fmt.Errorf("ошибка проверки статуса перед обновлением: %w", err)
		}

		if report.Xray.HasUpdate {
			if err := m.UpgradeXrayCore(ctx); err != nil {
				return fmt.Errorf("ошибка обновления ядра Xray-core: %w", err)
			}
		} else {
			log.Printf("[INFO] Xray-core уже актуален (%s), пропускаем", report.Xray.Current)
		}

		if report.CheburNet.HasUpdate {
			if err := m.UpgradePackage(ctx); err != nil {
				return fmt.Errorf("ошибка обновления cheburnet: %w", err)
			}
		} else {
			log.Printf("[INFO] Chebur.NET уже актуален (%s) в канале %s, пропускаем", report.CheburNet.Current, m.updateChannel)
		}

		return nil
	default:
		return fmt.Errorf("неизвестная цель обновления: %s", target)
	}
}

func (m *Manager) StartAutoUpdateLoop(ctx context.Context, isAutoUpdateEnabled func() bool, onUpdateSuccess func()) {
	initialDelay := 5 * time.Minute
	checkInterval := 6 * time.Hour

	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(initialDelay):
		}

		ticker := time.NewTicker(checkInterval)
		defer ticker.Stop()

		checkAndUpgrade := func() {
			if !isAutoUpdateEnabled() {
				return
			}

			checkCtx, checkCancel := context.WithTimeout(ctx, 45*time.Second)
			report, err := m.CheckUpdates(checkCtx, true)
			checkCancel()

			if err != nil {
				log.Printf("[updater] Сбой фоновой проверки обновлений: %v", err)
				return
			}

			needUpgrade := report.CheburNet.HasUpdate || report.Xray.HasUpdate
			if !needUpgrade {
				return
			}

			log.Printf("[updater] Найдено обновление (Канал: %s): CheburNet=%v, Xray=%v",
				m.updateChannel, report.CheburNet.HasUpdate, report.Xray.HasUpdate)

			upgCtx, upgCancel := context.WithTimeout(ctx, 5*time.Minute)
			defer upgCancel()

			if err := m.PerformUpgrade(upgCtx, "all"); err != nil {
				log.Printf("[updater] Ошибка автообновления: %v", err)
				return
			}

			log.Println("[updater] Автообновление успешно завершено.")
			if onUpdateSuccess != nil {
				onUpdateSuccess()
			}
		}

		checkAndUpgrade()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkAndUpgrade()
			}
		}
	}()
}
