package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"cheburnet/internal/api"
	"cheburnet/internal/config"
	"cheburnet/internal/diagnostics"
	"cheburnet/internal/engine"
	"cheburnet/internal/engine/adaptive"
	"cheburnet/internal/learning"
	"cheburnet/internal/network"
	"cheburnet/internal/ruleset"
	"cheburnet/internal/service"
	"cheburnet/internal/subscription"
	"cheburnet/internal/telemetry"
	"cheburnet/internal/updater"
	"cheburnet/pkg/uri"
)

var (
	CheburVersion            = "0.0.1-podkop-dev"
	RuntimeConfigPathSingBox = "/tmp/run/cheburnet/sing-box.json"
	DefaultAPIBind           = "0.0.0.0:8088"
	PIDFile                  = "/var/run/cheburnetd.pid"
	PersistentNodesCachePath = "/etc/cheburnet/nodes_cache.json"

	lastKnownActiveNode   string
	lastKnownActiveNodeMu sync.RWMutex
)

func initMemoryLimits() {
	// Жесткий лимит кучи рантайма Go для защиты роутеров со 128 МБ RAM от OOM
	debug.SetMemoryLimit(32 * 1024 * 1024)
	debug.SetGCPercent(50)
}

func initTimezone() {
	if tzBytes, err := os.ReadFile("/etc/TZ"); err == nil {
		tzStr := strings.TrimSpace(string(tzBytes))
		if tzStr != "" {
			_ = os.Setenv("TZ", tzStr)
			if loc, locErr := time.LoadLocation(tzStr); locErr == nil {
				time.Local = loc
			} else {
				time.Local = time.FixedZone(tzStr, 3*3600)
			}
		}
	}
}

func saveNodesCache(nodes []*config.GenericNode) error {
	if len(nodes) == 0 {
		return nil
	}

	if err := os.MkdirAll("/etc/cheburnet", 0755); err != nil {
		return fmt.Errorf("mkdir /etc/cheburnet: %w", err)
	}

	data, err := json.MarshalIndent(nodes, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal nodes cache: %w", err)
	}

	tmpFile := PersistentNodesCachePath + ".tmp"
	if err := os.WriteFile(tmpFile, data, 0644); err != nil {
		return fmt.Errorf("write tmp cache: %w", err)
	}

	if err := os.Rename(tmpFile, PersistentNodesCachePath); err != nil {
		_ = os.Remove(tmpFile)
		return fmt.Errorf("atomic rename cache: %w", err)
	}

	return nil
}

func loadNodesCache() []*config.GenericNode {
	data, err := os.ReadFile(PersistentNodesCachePath)
	if err != nil {
		return nil
	}

	var nodes []*config.GenericNode
	if err := json.Unmarshal(data, &nodes); err != nil {
		log.Printf("[WARN] Failed to unmarshal persistent node cache: %v", err)
		return nil
	}

	log.Printf("[INFO] Loaded %d nodes from persistent storage (%s)", len(nodes), PersistentNodesCachePath)
	return nodes
}

type diagReporterAdapter struct {
	diag *diagnostics.DiagnosticsEngine
}

func (a *diagReporterAdapter) ReportProblem(id, component, severity, message, action string, recoverable bool) {
	if a.diag == nil {
		return
	}

	var sev diagnostics.Severity
	switch strings.ToLower(severity) {
	case "critical":
		sev = diagnostics.SeverityCritical
	case "warning":
		sev = diagnostics.SeverityWarning
	default:
		sev = diagnostics.SeverityError
	}

	a.diag.Report(diagnostics.CheckResult{
		CheckID:   id,
		Component: component,
		Healthy:   false,
		Severity:  sev,
		Message:   message,
		Action:    action,
	})
}

func (a *diagReporterAdapter) ResolveProblem(id string) {
	if a.diag == nil {
		return
	}

	a.diag.Report(diagnostics.CheckResult{
		CheckID: id,
		Healthy: true,
	})
}

type App struct {
	state           *config.StateManager
	uciStorage      *config.UCIStorage
	singboxEng      *engine.SingBoxEngine
	activeEng       engine.Engine
	hub             *telemetry.Hub
	server          *api.Server
	rulesLoader     *network.CompressedRulesetLoader
	rulesCron       *network.RulesetCron
	healthTracker   *engine.HealthTracker
	diagEngine      *diagnostics.DiagnosticsEngine
	rulesMgr        *ruleset.Manager
	updManager      *updater.Manager
	subWorker       *subscription.Worker
	adaptiveWorker  *adaptive.Worker
	adaptiveProber  *adaptive.Prober
	sentinel        *adaptive.CensorshipSentinel
	stateController *adaptive.StateController
	domainLearner   *learning.DomainLearner
	mu              sync.RWMutex
	engineOpMu      sync.Mutex
}

func showHelp() {
	fmt.Printf("Usage: cheburnetd [COMMAND]\n\n" +
		"Service Management:\n" +
		"    start                   Start cheburnet daemon service (foreground)\n" +
		"    stop                    Stop cheburnet background daemon\n" +
		"    restart                 Restart daemon service via procd\n" +
		"    reload                  Reload configuration without dropping routing\n" +
		"    list_update             Update subscriptions and rulesets\n" +
		"    check_updates           Check component and daemon updates\n" +
		"    upgrade [target]        Run upgrade (target: all | cheburnet | podkop-engine)\n\n" +
		"Diagnostics & Network:\n" +
		"    check_proxy             Check proxy connectivity through mixed port\n" +
		"    check_nft               Check NFT rules presence\n" +
		"    check_nft_rules         Check NFT mangle/proxy rule counters\n" +
		"    check_engine            Check podkop-engine process status\n" +
		"    check_dns_available     Check local and upstream DNS availability\n" +
		"    check_logs              Show journal logs filtered by cheburnet\n" +
		"    global_check            Run end-to-end system diagnostic\n\n" +
		"Inspection & Management:\n" +
		"    show_config             Display parsed UCI configuration\n" +
		"    show_engine_config      Show generated JSON config of podkop-engine\n" +
		"    show_version            Show Chebur.NET daemon version\n" +
		"    get_status              Get daemon status (JSON)\n" +
		"    get_system_info         Get device and OS specs (JSON)\n")
}

func setupBootstrapResolver(cfg *config.CheburConfig) {
	endpoints := []string{"77.88.8.8:53", "8.8.8.8:53", "1.1.1.1:53"}

	if cfg != nil && strings.TrimSpace(cfg.BootstrapDNS) != "" {
		b := strings.TrimSpace(cfg.BootstrapDNS)
		if !strings.Contains(b, ":") {
			b += ":53"
		}
		endpoints = append([]string{b}, endpoints...)
	}

	directDialer := network.NewBypassDialer(3*time.Second, network.EmergencyDirectMarkInt)

	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, networkProto, address string) (net.Conn, error) {
			var lastErr error
			for _, ep := range endpoints {
				conn, err := directDialer.DialContext(ctx, "udp", ep)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
}

func isMixedProxyAlive(mixedPort int) bool {
	if mixedPort <= 0 {
		mixedPort = 4534
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	d := net.Dialer{}
	conn, err := d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", mixedPort))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func main() {
	initMemoryLimits()
	initTimezone()

	if len(os.Args) < 2 {
		showHelp()
		os.Exit(0)
	}

	cmd := os.Args[1]

	switch cmd {
	case "start":
		runDaemon()

	case "stop":
		stopDaemon()

	case "restart":
		_ = service.RestartAsync()

	case "reload":
		data, err := os.ReadFile(PIDFile)
		if err != nil {
			fmt.Printf("Chebur.NET is not running (cannot read %s): %v\n", PIDFile, err)
			os.Exit(1)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 1 {
			fmt.Printf("Invalid PID found in %s\n", PIDFile)
			os.Exit(1)
		}
		if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
			fmt.Printf("Failed to send SIGHUP to pid %d: %v\n", pid, err)
			os.Exit(1)
		}
		fmt.Println("Reload signal sent successfully.")

	case "list_update":
		callAPI(http.MethodPost, "/api/v1/subscriptions/update", nil)

	case "check_updates":
		callAPI(http.MethodGet, "/api/v1/updates/check", nil)

	case "upgrade":
		target := "all"
		if len(os.Args) >= 3 {
			target = os.Args[2]
		}
		body := fmt.Sprintf(`{"target":"%s"}`, target)
		callAPI(http.MethodPost, "/api/v1/updates/upgrade", strings.NewReader(body))

	case "check_proxy":
		cliCheckProxy()

	case "check_nft", "check_nft_rules":
		cliCheckNFT()

	case "check_engine":
		cliCheckEngine()

	case "check_dns_available":
		cliCheckDNS()

	case "check_logs":
		out, _ := exec.Command("logread", "-e", "cheburnet").CombinedOutput()
		fmt.Println(string(out))

	case "show_config":
		out, _ := exec.Command("uci", "show", "cheburnet").CombinedOutput()
		fmt.Println(string(out))

	case "show_engine_config":
		cliShowEngineConfig()

	case "show_version":
		fmt.Println("Chebur.NET version:", CheburVersion)

	case "get_status":
		callAPI(http.MethodGet, "/api/v1/status", nil)

	case "get_system_info":
		cliGetSystemInfo()

	case "global_check":
		cliGlobalCheck()

	case "-h", "--help", "help":
		showHelp()

	default:
		fmt.Printf("Unknown command: %s\n\n", cmd)
		showHelp()
		os.Exit(1)
	}
}

func collectAllRuleSets(cfg *config.CheburConfig) []string {
	unique := make(map[string]struct{})

	addClean := func(raw string) {
		clean := strings.TrimSpace(raw)
		clean = strings.Trim(clean, "'\"`")
		clean = strings.ToLower(clean)
		if clean != "" {
			unique[clean] = struct{}{}
		}
	}

	for _, rs := range cfg.RuleSets {
		addClean(rs)
	}
	for _, rp := range cfg.RoutePolicies {
		if rp.Enabled {
			for _, rs := range rp.RuleSets {
				addClean(rs)
			}
		}
	}

	result := make([]string, 0, len(unique))
	for tag := range unique {
		result = append(result, tag)
	}
	return result
}

func loadSubnetsFromCompressedStorage(loader *network.CompressedRulesetLoader, ruleSets []string) []string {
	var subnets []string
	for _, rs := range ruleSets {
		list, err := loader.GetSubnets(rs)
		if err == nil && len(list) > 0 {
			subnets = append(subnets, list...)
		}
	}
	return subnets
}

func extractFullProxyIPs(policies []config.ClientPolicy) []string {
	var ips []string
	leasesMap := loadDHCPLeasesMap()

	for _, p := range policies {
		if !p.Enabled || p.Mode != config.ClientModeFullProxy || p.Target == "" {
			continue
		}
		target := strings.TrimSpace(p.Target)

		if strings.Contains(target, ":") && !strings.Contains(target, ".") {
			if ip, exists := leasesMap[strings.ToLower(target)]; exists {
				target = ip
			}
		}

		cleanIP := strings.Split(target, "/")[0]
		if net.ParseIP(cleanIP) != nil {
			ips = append(ips, cleanIP)
		}
	}
	return ips
}

func loadDHCPLeasesMap() map[string]string {
	leases := make(map[string]string)
	file, err := os.Open("/tmp/dhcp.leases")
	if err != nil {
		return leases
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 3 {
			mac := strings.ToLower(fields[1])
			ip := fields[2]
			leases[mac] = ip
		}
	}
	return leases
}

func getRealActiveNode(clashSecret, fallback string) string {
	lastKnownActiveNodeMu.RLock()
	cached := lastKnownActiveNode
	lastKnownActiveNodeMu.RUnlock()

	if cached == "" {
		cached = fallback
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:9090/proxies/"+config.MainSelectorTag, nil)
	if err != nil {
		return cached
	}

	if secret := strings.TrimSpace(clashSecret); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return cached
	}
	defer resp.Body.Close()

	var result struct {
		Now string `json:"now"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err == nil && result.Now != "" {
		lastKnownActiveNodeMu.Lock()
		lastKnownActiveNode = result.Now
		lastKnownActiveNodeMu.Unlock()
		return result.Now
	}

	return cached
}

func acquirePIDLock(pidPath string) (*os.File, error) {
	file, err := os.OpenFile(pidPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to open PID file: %w", err)
	}

	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("another daemon instance is already running (PID locked): %w", err)
	}

	if err := file.Truncate(0); err != nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
		return nil, fmt.Errorf("failed to truncate PID file: %w", err)
	}

	if _, err := file.Seek(0, 0); err != nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
		return nil, fmt.Errorf("failed to seek PID file: %w", err)
	}

	if _, err := file.WriteString(fmt.Sprintf("%d\n", os.Getpid())); err != nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
		return nil, fmt.Errorf("failed to write PID: %w", err)
	}

	_ = file.Sync()
	return file, nil
}

// seamlessSelfExec выполняет бесшовную замену бинарника cheburnetd поверх текущего PID
// через syscall.Exec без сброса nftables, маршрутов и без остановки процесса podkop-engine.
func (a *App) seamlessSelfExec(pidLockFile *os.File) {
	log.Println("[updater] Initiating seamless self-exec of /usr/bin/cheburnetd (keeping podkop-engine and nftables active)...")

	if a.server != nil {
		_ = a.server.Shutdown()
	}

	if pidLockFile != nil {
		_ = syscall.Flock(int(pidLockFile.Fd()), syscall.LOCK_UN)
		_ = pidLockFile.Close()
	}

	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CHEBUR_SEAMLESS_EXEC=") {
			env = append(env, e)
		}
	}
	env = append(env, "CHEBUR_SEAMLESS_EXEC=1")

	argv := []string{"cheburnetd", "start"}
	if err := syscall.Exec("/usr/bin/cheburnetd", argv, env); err != nil {
		log.Printf("[updater] ERROR: syscall.Exec failed (%v), falling back to procd restart...", err)
		_ = service.RestartAsync()
	}
}

func (a *App) handleSubscriptionAutoUpdate(ctx context.Context, targetSub config.SubscriptionConfig) {
	cleanName := strings.TrimSpace(targetSub.Name)
	cleanName = strings.ReplaceAll(cleanName, "\n", "")
	cleanName = strings.ReplaceAll(cleanName, "\r", "")

	logHost := "unknown-host"
	if u, err := url.Parse(targetSub.URL); err == nil && u.Host != "" {
		logHost = u.Host
	}

	log.Printf("[subscription-loop] Triggered auto-update for: %s (host: %s)", cleanName, logHost)

	normalizedSub := targetSub
	normalizedSub.Name = cleanName

	freshNodes, err := a.subWorker.FetchNodes(ctx, normalizedSub)
	if err != nil {
		log.Printf("[subscription-loop] ERROR: Failed to auto-update %s: %v (keeping current nodes)", cleanName, err)
		return
	}

	if len(freshNodes) == 0 {
		log.Printf("[subscription-loop] WARN: Subscription %s returned 0 nodes, keeping existing pool intact", cleanName)
		return
	}

	a.engineOpMu.Lock()
	defer a.engineOpMu.Unlock()

	candidate := a.state.Clone()

	prefix := ""
	if cleanName != "" {
		prefix = fmt.Sprintf("[%s]", cleanName)
	}

	var updatedNodes []*config.GenericNode
	for _, n := range candidate.Nodes {
		if n == nil {
			continue
		}
		if prefix != "" && strings.HasPrefix(n.Tag, prefix) {
			continue
		}
		updatedNodes = append(updatedNodes, n)
	}

	updatedNodes = append(updatedNodes, freshNodes...)
	candidate.Nodes = updatedNodes

	a.mu.RLock()
	eng := a.activeEng
	a.mu.RUnlock()

	if eng == nil {
		log.Printf("[subscription-loop] ERROR: No active engine available to apply updates")
		return
	}

	reloadCtx, cancelReload := context.WithTimeout(ctx, 60*time.Second)
	defer cancelReload()

	if err := engine.SafeReload(reloadCtx, eng, candidate, RuntimeConfigPathSingBox); err != nil {
		log.Printf("[subscription-loop] ERROR: Engine rejected updated nodes for %s: %v (state kept intact)", cleanName, err)
		return
	}

	if _, err := a.state.Commit(candidate, false); err != nil {
		log.Printf("[subscription-loop] WARN: Commit state returned unexpected error: %v", err)
	}

	if err := saveNodesCache(candidate.Nodes); err != nil {
		log.Printf("[subscription-loop] WARN: Failed to persist nodes cache: %v", err)
	} else {
		log.Printf("[subscription-loop] Cached %d active nodes to %s", len(candidate.Nodes), PersistentNodesCachePath)
	}

	if a.stateController != nil {
		a.stateController.UpdatePool(candidate)
		a.stateController.Reassert(ctx)
	}

	if a.adaptiveWorker != nil {
		a.adaptiveWorker.Trigger()
	}

	log.Printf("[subscription-loop] SUCCESS: Updated %s. Active pool: %d nodes", cleanName, len(candidate.Nodes))
}

func runDaemon() {
	isSeamlessExec := os.Getenv("CHEBUR_SEAMLESS_EXEC") == "1"
	_ = os.Unsetenv("CHEBUR_SEAMLESS_EXEC")

	pidLockFile, err := acquirePIDLock(PIDFile)
	if err != nil {
		log.Fatalf("[FATAL] Startup aborted: %v", err)
	}

	shouldCleanupOnExit := true
	defer func() {
		if !shouldCleanupOnExit {
			return
		}
		_ = syscall.Flock(int(pidLockFile.Fd()), syscall.LOCK_UN)
		_ = pidLockFile.Close()
		_ = os.Remove(PIDFile)
	}()

	if !isSeamlessExec {
		network.CleanupRouting()
		_ = network.FlushNFTRules()
		network.RestoreDnsmasq()
	} else {
		log.Printf("[INFO] Seamless exec startup detected (version: %s): preserving active routing, nftables, and podkop-engine process", CheburVersion)
	}

	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC RECOVER] %v", r)
		}
		if !shouldCleanupOnExit {
			return
		}
		network.CleanupRouting()
		_ = network.FlushNFTRules()
		network.RestoreDnsmasq()
	}()

	ipv6Mgr := network.NewIPv6Manager()
	if err := ipv6Mgr.EnsureIPv6Disabled(); err != nil {
		log.Printf("[WARN] Failed to configure IPv6 state: %v", err)
	}

	uciStorage := config.NewUCIStorage()
	initialConfig, err := uciStorage.Load()
	if err != nil {
		log.Fatalf("[FATAL] Load config failed: %v", err)
	}

	setupBootstrapResolver(initialConfig)

	initialConfig.Engine = "podkop-engine"
	if initialConfig.RulesetUpdateInterval == "" {
		initialConfig.RulesetUpdateInterval = "72h"
	}
	if initialConfig.UpdateChannel == "" {
		initialConfig.UpdateChannel = "release"
	}

	state := config.NewStateManager(initialConfig, uciStorage)

	mixedProxyAliveChecker := func() bool {
		cfg := state.Get()
		port := cfg.MixedPort
		if port <= 0 {
			port = initialConfig.MixedPort
		}
		return isMixedProxyAlive(port)
	}

	subWorker := subscription.NewWorker(initialConfig.AutoHWID, initialConfig.CustomHWID, initialConfig.MixedPort, mixedProxyAliveChecker)
	diskCachedNodes := loadNodesCache()

	if isSeamlessExec && len(diskCachedNodes) > 0 {
		// При бесшовном перезапуске мгновенно восстанавливаем пул узлов из локального кэша без задержек сети
		initialConfig.Nodes = diskCachedNodes
	} else {
		switch initialConfig.SourceMode {
		case "manual":
			for _, raw := range initialConfig.ManualNodes {
				raw = strings.TrimSpace(raw)
				if raw == "" {
					continue
				}
				node, err := uri.ParseNodeURI(raw, initialConfig.AutoHWID, initialConfig.CustomHWID)
				if err != nil {
					log.Printf("[ERROR] Failed to parse manual node '%s': %v", raw, err)
					continue
				}
				log.Printf("[INFO] Loaded manual node: %s (%s)", node.Tag, node.Protocol)
				initialConfig.Nodes = append(initialConfig.Nodes, node)
			}

		default:
			for _, sub := range initialConfig.Subscriptions {
				sub.URL = strings.TrimSpace(sub.URL)
				if sub.URL == "" || !sub.Enabled {
					continue
				}

				cleanName := strings.TrimSpace(sub.Name)
				prefix := ""
				if cleanName != "" {
					prefix = fmt.Sprintf("[%s]", cleanName)
				}

				log.Printf("[INFO] Fetching subscription [%s]: %s", sub.UserAgent, sub.URL)
				nodes, err := subWorker.FetchNodes(context.Background(), sub)
				if err != nil || len(nodes) == 0 {
					log.Printf("[WARN] Failed to fetch subscription '%s' (%v). Looking up persistent disk cache...", sub.Name, err)

					var recovered []*config.GenericNode
					for _, cn := range diskCachedNodes {
						if cn != nil && prefix != "" && strings.HasPrefix(cn.Tag, prefix) {
							recovered = append(recovered, cn)
						}
					}

					if len(recovered) > 0 {
						log.Printf("[INFO] Recovered %d cached nodes for '%s' from %s", len(recovered), sub.Name, PersistentNodesCachePath)
						initialConfig.Nodes = append(initialConfig.Nodes, recovered...)
					} else {
						log.Printf("[ERROR] No cached nodes found for '%s'", sub.Name)
					}
					continue
				}

				log.Printf("[INFO] Successfully fetched %d nodes from %s", len(nodes), sub.URL)
				initialConfig.Nodes = append(initialConfig.Nodes, nodes...)
			}

			if len(initialConfig.Nodes) == 0 && len(diskCachedNodes) > 0 {
				log.Printf("[CRITICAL] All subscriptions failed to download. Restoring full disk cache (%d nodes)!", len(diskCachedNodes))
				initialConfig.Nodes = diskCachedNodes
			}
		}

		if len(initialConfig.Nodes) > 0 {
			_ = saveNodesCache(initialConfig.Nodes)
		}
	}

	log.Printf("[INFO] Total active nodes initialized: %d (source mode: %s)", len(initialConfig.Nodes), initialConfig.SourceMode)

	state.Update(func(c *config.CheburConfig) {
		c.Nodes = initialConfig.Nodes
	})

	rulesLoader := network.NewCompressedRulesetLoader()
	allRuleSets := collectAllRuleSets(initialConfig)

	allSubnets := append([]string(nil), initialConfig.CustomSubnets...)
	for _, rp := range initialConfig.RoutePolicies {
		if rp.Enabled && len(rp.Subnets) > 0 {
			allSubnets = append(allSubnets, rp.Subnets...)
		}
	}
	if len(allRuleSets) > 0 {
		log.Printf("[INFO] Loading cached subnets for all rulesets: %v", allRuleSets)
		fetched := loadSubnetsFromCompressedStorage(rulesLoader, allRuleSets)
		allSubnets = append(allSubnets, fetched...)
		log.Printf("[INFO] Total subnets loaded for direct routing: %d", len(allSubnets))
	}

	sbEngine := engine.NewSingBoxEngine()
	hub := telemetry.NewHub()
	healthTracker := engine.NewHealthTracker()
	diagEngine := diagnostics.NewEngine(initialConfig.TProxyPort)
	hub.SetDiagnosticsEngine(diagEngine)

	updManager := updater.NewManager("ph4n70m1984/cheburnet", CheburVersion, initialConfig.UpdateChannel, initialConfig.MixedPort, mixedProxyAliveChecker)
	rulesMgr := ruleset.NewManager(&diagReporterAdapter{diag: diagEngine}, initialConfig.MixedPort)

	if len(initialConfig.CustomSRSRulesets) > 0 {
		log.Printf("[INFO] Syncing %d custom SRS rulesets...", len(initialConfig.CustomSRSRulesets))
		rulesMgr.SyncAll(initialConfig.CustomSRSRulesets)
	}

	if len(allRuleSets) > 0 {
		log.Printf("[INFO] Pre-caching %d system SRS files to /tmp/cheburnet/rulesets...", len(allRuleSets))
		for _, rs := range allRuleSets {
			path, srsErr := rulesMgr.FetchSystemRuleSet(rs)
			if srsErr != nil {
				log.Printf("[WARN] Pre-cache failed for %s: %v", rs, srsErr)
			} else {
				log.Printf("[INFO] Pre-cached SRS ready: %s -> %s", rs, path)
			}
		}
	}

	prober := adaptive.NewProber("http://127.0.0.1:9090", initialConfig.ClashAPISecret)
	if prober != nil {
		prober.SetSecret(initialConfig.ClashAPISecret)
	}

	stateController := adaptive.NewStateController(state, prober)
	adaptiveWorker := adaptive.NewWorker(state, prober, stateController)
	sentinel := adaptive.NewCensorshipSentinel(state, stateController, initialConfig.MixedPort)
	domainLearner := learning.NewDomainLearner(state, initialConfig.ClashAPISecret, initialConfig.AutoLearnDomains, sbEngine)

	app := &App{
		state:           state,
		uciStorage:      uciStorage,
		singboxEng:      sbEngine,
		activeEng:       sbEngine,
		hub:             hub,
		rulesLoader:     rulesLoader,
		healthTracker:   healthTracker,
		diagEngine:      diagEngine,
		rulesMgr:        rulesMgr,
		updManager:      updManager,
		subWorker:       subWorker,
		adaptiveWorker:  adaptiveWorker,
		adaptiveProber:  prober,
		sentinel:        sentinel,
		stateController: stateController,
		domainLearner:   domainLearner,
	}

	var proxyIfaces []string
	if len(initialConfig.ProxyIfaces) > 0 {
		proxyIfaces = initialConfig.ProxyIfaces
	} else {
		sourceIface := initialConfig.SourceIface
		if sourceIface == "" || sourceIface == "lan" {
			sourceIface = "br-lan"
		}
		proxyIfaces = []string{sourceIface}
	}

	isGlobal := initialConfig.RoutingMode == "global"
	fullProxyIPs := extractFullProxyIPs(initialConfig.ClientPolicies)

	log.Printf("[INFO] Aligning nftables and routing (ifaces: %v, global: %v, full_proxy clients: %v)...", proxyIfaces, isGlobal, fullProxyIPs)
	if err := network.ApplyNFTRules(proxyIfaces, allSubnets, fullProxyIPs, initialConfig.TProxyPort, isGlobal); err != nil {
		log.Fatalf("[FATAL] nftables setup error: %v", err)
	}
	if err := network.SetupRouting(); err != nil {
		log.Fatalf("[FATAL] routing setup error: %v", err)
	}
	_ = network.ConfigureDnsmasq(initialConfig.DNSPort)

	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	defer daemonCancel()

	if isSeamlessExec {
		if err := app.adoptOrStartActiveEngine(daemonCtx); err != nil {
			log.Fatalf("[FATAL] Engine podkop-engine failed to adopt/start: %v", err)
		}
	} else {
		if err := app.startActiveEngine(daemonCtx); err != nil {
			log.Fatalf("[FATAL] Engine podkop-engine failed to start: %v", err)
		}
	}

	app.rulesCron = network.NewRulesetCron(
		rulesLoader,
		allRuleSets,
		initialConfig.RulesetUpdateInterval,
		func() error {
			return app.reloadActiveEngine(daemonCtx)
		},
	)
	app.rulesCron.Start(daemonCtx)
	diagEngine.StartBackgroundLoop(daemonCtx)

	subWorker.StartSubscriptionLoops(daemonCtx, initialConfig.Subscriptions, func(targetSub config.SubscriptionConfig) {
		app.handleSubscriptionAutoUpdate(daemonCtx, targetSub)
	})

	updManager.StartAutoUpdateLoop(
		daemonCtx,
		func() bool {
			cfg := app.state.Get()
			return cfg.AutoUpdate
		},
		func(upgradedTarget string) {
			if upgradedTarget == "podkop-engine" || upgradedTarget == "sing-box" {
				log.Println("[INFO] Restarting podkop-engine process after core auto-upgrade (without reboot)...")
				if err := app.singboxEng.RestartProcess(daemonCtx, RuntimeConfigPathSingBox); err != nil {
					log.Printf("[ERROR] Failed to restart podkop-engine after auto-upgrade: %v", err)
				}
				return
			}
			log.Println("[INFO] Triggering seamless self-exec (SIGUSR2) after Chebur.NET auto-upgrade...")
			_ = syscall.Kill(os.Getpid(), syscall.SIGUSR2)
		},
	)

	go adaptiveWorker.Start(daemonCtx)
	go sentinel.Start(daemonCtx)
	go domainLearner.StartLoop(daemonCtx)

	go hub.Run(daemonCtx, app.getCurrentEngine, func() string {
		cfg := app.state.Get()
		fallback := ""
		if len(cfg.Nodes) > 0 {
			fallback = cfg.Nodes[0].Tag
		}
		return getRealActiveNode(cfg.ClashAPISecret, fallback)
	})

	srv := api.NewServer(
		state,
		hub,
		subWorker,
		updManager,
		app.getCurrentEngine,
		app.rulesCron,
		diagEngine,
		func(action string) error {
			switch action {
			case "reload_config":
				return app.reloadActiveEngine(daemonCtx)
			case "restart_engine":
				return app.restartActiveEngine(daemonCtx)
			case "reload_firewall":
				return exec.Command("fw4", "reload").Run()
			case "fix_routing":
				if err := network.SetupRouting(); err != nil {
					return fmt.Errorf("setup routing: %w", err)
				}
				cfg := app.state.Get()
				isGlobalMode := cfg.RoutingMode == "global"
				var ifaces []string
				if len(cfg.ProxyIfaces) > 0 {
					ifaces = cfg.ProxyIfaces
				} else {
					sIface := cfg.SourceIface
					if sIface == "" || sIface == "lan" {
						sIface = "br-lan"
					}
					ifaces = []string{sIface}
				}
				activeSets := collectAllRuleSets(&cfg)
				subnets := append([]string(nil), cfg.CustomSubnets...)
				for _, rp := range cfg.RoutePolicies {
					if rp.Enabled && len(rp.Subnets) > 0 {
						subnets = append(subnets, rp.Subnets...)
					}
				}
				if len(activeSets) > 0 && app.rulesLoader != nil {
					fetched := loadSubnetsFromCompressedStorage(app.rulesLoader, activeSets)
					subnets = append(subnets, fetched...)
				}
				fpIPs := extractFullProxyIPs(cfg.ClientPolicies)
				return network.ApplyNFTRules(ifaces, subnets, fpIPs, cfg.TProxyPort, isGlobalMode)
			default:
				return fmt.Errorf("action %s is not supported", action)
			}
		},
	)
	srv.SetAdaptiveWorker(adaptiveWorker)
	srv.SetAdaptiveProber(prober)
	srv.SetDomainLearner(domainLearner)
	app.server = srv

	go func() {
		if err := srv.Listen(DefaultAPIBind); err != nil {
			log.Printf("[INFO] API Server stopped: %v", err)
		}
	}()

	go app.supervisorLoop(daemonCtx)

	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR2)

	for sig := range sigChan {
		if sig == syscall.SIGHUP {
			go func() {
				log.Println("[INFO] Received SIGHUP: executing synchronized soft reload...")
				if err := app.reloadActiveEngine(daemonCtx); err != nil {
					log.Printf("[ERROR] SIGHUP soft reload failed: %v", err)
				} else {
					log.Println("[INFO] SIGHUP soft reload completed successfully.")
				}
			}()
			continue
		}

		if sig == syscall.SIGUSR2 {
			shouldCleanupOnExit = false
			daemonCancel()
			time.Sleep(100 * time.Millisecond)
			app.seamlessSelfExec(pidLockFile)
			return
		}

		break
	}

	log.Println("[INFO] Shutting down Chebur.NET...")
	daemonCancel()
	time.Sleep(100 * time.Millisecond)

	_ = srv.Shutdown()
	app.stopActiveEngine()

	network.CleanupRouting()
	_ = network.FlushNFTRules()
	network.RestoreDnsmasq()
	log.Println("[INFO] Stopped.")
}

func stopDaemon() {
	data, err := os.ReadFile(PIDFile)
	if err != nil {
		_ = exec.Command("killall", "cheburnetd").Run()
		return
	}
	pidStr := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(pidStr)
	if err == nil && pid > 1 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
		for i := 0; i < 20; i++ {
			if err := syscall.Kill(pid, 0); err != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = os.Remove(PIDFile)
}

func (a *App) getCurrentEngine() engine.Engine {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeEng
}

func (a *App) reloadActiveEngine(ctx context.Context) error {
	a.engineOpMu.Lock()
	defer a.engineOpMu.Unlock()
	return a.reloadActiveEngineLocked(ctx)
}

func subscriptionsEqual(a, b []config.SubscriptionConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].URL != b[i].URL ||
			a[i].Name != b[i].Name ||
			a[i].Enabled != b[i].Enabled ||
			a[i].FilterMode != b[i].FilterMode ||
			a[i].UserAgent != b[i].UserAgent ||
			a[i].HWID != b[i].HWID ||
			len(a[i].ExcludeRegex) != len(b[i].ExcludeRegex) {
			return false
		}
		for j := range a[i].ExcludeRegex {
			if a[i].ExcludeRegex[j] != b[i].ExcludeRegex[j] {
				return false
			}
		}
	}
	return true
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *App) reloadActiveEngineLocked(ctx context.Context) error {
	previousConfig := a.state.Get()

	diskCfg, err := a.uciStorage.Load()
	if err != nil {
		return fmt.Errorf("failed to load uci config on reload: %w", err)
	}

	candidate := *diskCfg

	// Проверяем изменения подписок, ручных нод, фильтров RegExp или параметров HWID
	subsChanged := !subscriptionsEqual(candidate.Subscriptions, previousConfig.Subscriptions) ||
		!stringSlicesEqual(candidate.ManualNodes, previousConfig.ManualNodes) ||
		candidate.SourceMode != previousConfig.SourceMode ||
		candidate.AutoHWID != previousConfig.AutoHWID ||
		candidate.CustomHWID != previousConfig.CustomHWID

	if subsChanged && a.subWorker != nil {
		var refreshed []*config.GenericNode
		if strings.EqualFold(candidate.SourceMode, "manual") {
			for _, raw := range candidate.ManualNodes {
				if node, parseErr := uri.ParseNodeURI(raw, candidate.AutoHWID, candidate.CustomHWID); parseErr == nil {
					refreshed = append(refreshed, node)
				}
			}
		} else {
			for _, raw := range candidate.ManualNodes {
				if node, parseErr := uri.ParseNodeURI(raw, candidate.AutoHWID, candidate.CustomHWID); parseErr == nil {
					refreshed = append(refreshed, node)
				}
			}
			for _, sub := range candidate.Subscriptions {
				if strings.TrimSpace(sub.URL) == "" || !sub.Enabled {
					continue
				}
				if nodes, fetchErr := a.subWorker.FetchNodes(ctx, sub); fetchErr == nil && len(nodes) > 0 {
					refreshed = append(refreshed, nodes...)
				} else {
					prefix := fmt.Sprintf("[%s]", strings.TrimSpace(sub.Name))
					for _, oldNode := range previousConfig.Nodes {
						if sub.Name != "" && strings.HasPrefix(oldNode.Tag, prefix) {
							refreshed = append(refreshed, oldNode)
						}
					}
				}
			}
		}
		if len(refreshed) > 0 {
			candidate.Nodes = refreshed
		}
	}

	if len(candidate.Nodes) == 0 {
		candidate.Nodes = previousConfig.Nodes
	}
	if len(candidate.Nodes) == 0 {
		candidate.Nodes = loadNodesCache()
	}

	setupBootstrapResolver(&candidate)

	if a.updManager != nil && candidate.UpdateChannel != "" {
		a.updManager.SetUpdateChannel(candidate.UpdateChannel)
	}

	if a.rulesMgr != nil && len(candidate.CustomSRSRulesets) > 0 {
		log.Printf("[INFO] Reload: Syncing %d custom SRS rulesets...", len(candidate.CustomSRSRulesets))
		a.rulesMgr.SyncAll(candidate.CustomSRSRulesets)
	}

	targetPath := RuntimeConfigPathSingBox
	allRuleSets := collectAllRuleSets(&candidate)

	if a.rulesMgr != nil && len(allRuleSets) > 0 {
		for _, rs := range allRuleSets {
			_, _ = a.rulesMgr.FetchSystemRuleSet(rs)
		}
	}

	if a.rulesCron != nil {
		a.rulesCron.UpdateRulesets(allRuleSets)
	}

	a.mu.RLock()
	eng := a.activeEng
	a.mu.RUnlock()

	if eng == nil {
		return fmt.Errorf("no active engine")
	}

	if err := engine.SafeReload(ctx, eng, &candidate, targetPath); err != nil {
		log.Printf("[ERROR] SafeReload candidate aborted: podkop-engine rejected candidate config: %v (nftables kept untouched)", err)
		return fmt.Errorf("candidate engine reload rejected: %w", err)
	}

	prepareNFTParams := func(cfg *config.CheburConfig) (ifaces []string, subnets []string, fullProxyIPs []string, tproxyPort int, isGlobal bool) {
		isGlobal = cfg.RoutingMode == "global"
		if len(cfg.ProxyIfaces) > 0 {
			ifaces = cfg.ProxyIfaces
		} else {
			iface := cfg.SourceIface
			if iface == "" || iface == "lan" {
				iface = "br-lan"
			}
			ifaces = []string{iface}
		}
		subnets = append([]string(nil), cfg.CustomSubnets...)
		for _, rp := range cfg.RoutePolicies {
			if rp.Enabled && len(rp.Subnets) > 0 {
				subnets = append(subnets, rp.Subnets...)
			}
		}
		rs := collectAllRuleSets(cfg)
		if len(rs) > 0 && a.rulesLoader != nil {
			fetched := loadSubnetsFromCompressedStorage(a.rulesLoader, rs)
			subnets = append(subnets, fetched...)
		}
		fullProxyIPs = extractFullProxyIPs(cfg.ClientPolicies)
		tproxyPort = cfg.TProxyPort
		return
	}

	ifaces, subnets, fullProxyIPs, tproxyPort, isGlobal := prepareNFTParams(&candidate)
	if err := network.ApplyNFTRules(ifaces, subnets, fullProxyIPs, tproxyPort, isGlobal); err != nil {
		log.Printf("[CRITICAL] ApplyNFTRules failed for candidate: %v. Initiating ROLLBACK to previous stable configuration...", err)

		rollbackCtx, cancelRollback := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelRollback()

		rollbackErr := engine.SafeReload(rollbackCtx, eng, &previousConfig, targetPath)
		if rollbackErr != nil {
			log.Printf("[EMERGENCY] Rollback engine reload FAILED: %v (engine in indeterminate state!)", rollbackErr)
		} else {
			log.Printf("[INFO] Rollback engine SafeReload to previous configuration SUCCESS.")
		}

		prevIfaces, prevSubnets, prevFullProxy, prevPort, prevGlobal := prepareNFTParams(&previousConfig)
		if prevNFTErr := network.ApplyNFTRules(prevIfaces, prevSubnets, prevFullProxy, prevPort, prevGlobal); prevNFTErr != nil {
			log.Printf("[EMERGENCY] Rollback ApplyNFTRules to previous state FAILED: %v", prevNFTErr)
		} else {
			log.Printf("[INFO] Rollback ApplyNFTRules restored previous firewall state successfully.")
		}

		return fmt.Errorf("nftables setup failed: %w (rollback executed)", err)
	}

	if candidate.DNSPort != previousConfig.DNSPort {
		_ = network.ConfigureDnsmasq(candidate.DNSPort)
	}

	if _, err := a.state.Commit(&candidate, false); err != nil {
		log.Printf("[WARN] State committed to memory, but persistence returned: %v", err)
	}

	if len(candidate.Nodes) > 0 {
		_ = saveNodesCache(candidate.Nodes)
	}

	if a.subWorker != nil && len(candidate.Subscriptions) > 0 {
		a.subWorker.StartSubscriptionLoops(ctx, candidate.Subscriptions, func(targetSub config.SubscriptionConfig) {
			a.handleSubscriptionAutoUpdate(ctx, targetSub)
		})
	}

	if a.stateController != nil {
		a.stateController.UpdatePool(&candidate)
		a.stateController.Reassert(ctx)
	}

	if a.adaptiveWorker != nil {
		a.adaptiveWorker.Trigger()
	}

	log.Printf("[INFO] Reload synchronized: podkop-engine core and nftables are aligned (ifaces: %v, global: %v, tproxy_port: %d)", ifaces, isGlobal, candidate.TProxyPort)
	return nil
}

func (a *App) restartActiveEngine(ctx context.Context) error {
	a.engineOpMu.Lock()
	defer a.engineOpMu.Unlock()

	a.mu.RLock()
	eng := a.activeEng
	a.mu.RUnlock()

	if eng == nil {
		return fmt.Errorf("no active engine")
	}

	targetPath := RuntimeConfigPathSingBox
	_ = eng.Stop()
	return eng.Start(ctx, targetPath)
}

func (a *App) adoptOrStartActiveEngine(ctx context.Context) error {
	a.engineOpMu.Lock()
	defer a.engineOpMu.Unlock()

	a.mu.RLock()
	cfg := a.state.Get()
	a.mu.RUnlock()

	targetPath := RuntimeConfigPathSingBox

	if err := a.singboxEng.EnsureAssets(ctx); err != nil {
		return fmt.Errorf("ensure assets for podkop-engine failed: %w", err)
	}

	if _, statErr := os.Stat(targetPath); statErr != nil {
		if err := a.singboxEng.BuildConfig(&cfg, targetPath); err != nil {
			return fmt.Errorf("build podkop-engine config failed: %w", err)
		}
	}

	if err := a.singboxEng.ValidateConfig(ctx, targetPath); err != nil {
		return fmt.Errorf("podkop-engine validate config failed: %w", err)
	}

	return a.singboxEng.AdoptOrStart(ctx, targetPath)
}

func (a *App) startActiveEngine(ctx context.Context) error {
	a.engineOpMu.Lock()
	defer a.engineOpMu.Unlock()

	a.mu.RLock()
	eng := a.activeEng
	cfg := a.state.Get()
	a.mu.RUnlock()

	if eng == nil {
		return fmt.Errorf("no active engine")
	}

	targetPath := RuntimeConfigPathSingBox

	if err := a.singboxEng.EnsureAssets(ctx); err != nil {
		return fmt.Errorf("ensure assets for podkop-engine failed: %w", err)
	}

	if err := eng.BuildConfig(&cfg, targetPath); err != nil {
		return fmt.Errorf("build %s config failed: %w", eng.Name(), err)
	}

	if err := a.singboxEng.ValidateConfig(ctx, targetPath); err != nil {
		return fmt.Errorf("podkop-engine validate config failed: %w", err)
	}

	return eng.Start(ctx, targetPath)
}

func (a *App) stopActiveEngine() {
	a.engineOpMu.Lock()
	defer a.engineOpMu.Unlock()

	a.mu.RLock()
	eng := a.activeEng
	a.mu.RUnlock()

	if eng != nil {
		_ = eng.Stop()
	}
}

func (a *App) supervisorLoop(ctx context.Context) {
	backoffDelays := []time.Duration{
		0 * time.Second,
		3 * time.Second,
		10 * time.Second,
		20 * time.Second,
		30 * time.Second,
	}
	const faultCooldown = 3 * time.Minute
	const l1Interval = 5 * time.Second
	const l2Interval = 15 * time.Second

	l1Failures := 0
	generalConsecutiveFails := 0
	restartAttempts := 0
	isInFaultState := false
	lastGeneralProbeTime := time.Now()

	l1Ticker := time.NewTicker(l1Interval)
	l2Ticker := time.NewTicker(l2Interval)
	defer l1Ticker.Stop()
	defer l2Ticker.Stop()

	triggerRestart := func(reason string) {
		if restartAttempts >= len(backoffDelays) {
			if !isInFaultState {
				isInFaultState = true
				log.Printf("[supervisor] CRITICAL: Engine reached max restart attempts (%d). Entering ENGINE_FAULT state! Cooldown: %v",
					restartAttempts, faultCooldown)
			}
			time.Sleep(faultCooldown)
			restartAttempts = 0
			return
		}

		delay := backoffDelays[restartAttempts]
		restartAttempts++

		log.Printf("[supervisor] Restarting engine due to [%s] (attempt %d/%d, delay: %v)...",
			reason, restartAttempts, len(backoffDelays), delay)

		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}

		a.engineOpMu.Lock()
		a.mu.RLock()
		currentEng := a.activeEng
		a.mu.RUnlock()

		if currentEng != nil {
			targetPath := RuntimeConfigPathSingBox

			_ = currentEng.Stop()
			if startErr := currentEng.Start(ctx, targetPath); startErr != nil {
				log.Printf("[supervisor] ERROR: Engine %s restart failed: %v", currentEng.Name(), startErr)
				if a.healthTracker != nil {
					a.healthTracker.UpdateEngine(false, 0, false, true, true, true)
				}
			} else {
				log.Printf("[supervisor] INFO: Engine %s successfully restarted", currentEng.Name())
				if a.healthTracker != nil {
					a.healthTracker.UpdateEngine(true, 0, true, true, true, false)
				}
			}
		}
		a.engineOpMu.Unlock()
	}

	for {
		select {
		case <-ctx.Done():
			return

		case <-l1Ticker.C:
			a.mu.RLock()
			eng := a.activeEng
			cfg := a.state.Get()
			a.mu.RUnlock()

			if eng == nil || len(cfg.Nodes) == 0 {
				continue
			}

			healthCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			err := engine.VerifyEngineAlive(healthCtx, &cfg)
			cancel()

			isAlive := (err == nil)
			if a.healthTracker != nil {
				a.healthTracker.UpdateEngine(isAlive, 0, isAlive, true, false, !isAlive)
				a.healthTracker.UpdateDNS(isAlive, isAlive, true, 20)
				if a.diagEngine != nil {
					a.diagEngine.ProcessSnapshot(a.healthTracker.Snapshot())
				}
			}

			if err != nil {
				l1Failures++
				log.Printf("[supervisor] L1 Warning: Engine %s local check failed (%d/3): %v", eng.Name(), l1Failures, err)
				if l1Failures >= 3 {
					l1Failures = 0
					if a.healthTracker != nil {
						a.healthTracker.UpdateEngine(false, 0, false, true, false, true)
						if a.diagEngine != nil {
							a.diagEngine.ProcessSnapshot(a.healthTracker.Snapshot())
						}
					}
					triggerRestart("L1_PROCESS_DEAD")
				}
			} else {
				if l1Failures > 0 {
					log.Printf("[supervisor] L1 INFO: Engine %s local health recovered", eng.Name())
					l1Failures = 0
				}
				if restartAttempts > 0 {
					restartAttempts = 0
					isInFaultState = false
				}
			}

		case <-l2Ticker.C:
			a.mu.RLock()
			eng := a.activeEng
			cfg := a.state.Get()
			a.mu.RUnlock()

			if eng == nil || len(cfg.Nodes) == 0 || l1Failures > 0 {
				continue
			}

			trafficCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			startTraffic := time.Now()
			err := engine.VerifyTraffic(trafficCtx, &cfg)
			cancel()

			if err != nil {
				time.Sleep(800 * time.Millisecond)
				retestCtx, retestCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
				err = engine.VerifyTraffic(retestCtx, &cfg)
				retestCancel()
			}

			e2eOk := (err == nil)
			latency := time.Since(startTraffic).Milliseconds()
			if a.healthTracker != nil {
				a.healthTracker.UpdateNetwork(e2eOk, true, latency, len(cfg.Nodes), len(cfg.Nodes))
				if a.diagEngine != nil {
					a.diagEngine.ProcessSnapshot(a.healthTracker.Snapshot())
				}
			}

			currentGrp, _ := a.stateController.GetActiveGroupNodes()

			if err != nil {
				activeTag := getRealActiveNode(cfg.ClashAPISecret, "")
				log.Printf("[supervisor] Proxy traffic confirmed DEAD on node '%s' (%v). Invalidate & instant switch...", activeTag, err)

				if a.adaptiveProber != nil && activeTag != "" {
					a.adaptiveProber.InvalidateNode(activeTag)
				}

				if currentGrp == "general" {
					generalConsecutiveFails++
					log.Printf("[supervisor] Fail %d/2 in 'general'. Triggering next candidate...", generalConsecutiveFails)

					if generalConsecutiveFails >= 2 && a.stateController != nil {
						log.Printf("[supervisor] Failover: Group 'general' failed twice, switching to 'lte' pool immediately")
						_ = a.stateController.SwitchGroup(ctx, "lte", "general_pool_failed")
						generalConsecutiveFails = 0
						lastGeneralProbeTime = time.Now()
					}
				}

				if a.adaptiveWorker != nil {
					a.adaptiveWorker.Trigger()
				}
			} else {
				if currentGrp == "general" {
					generalConsecutiveFails = 0
				}
				if restartAttempts > 0 && l1Failures == 0 {
					restartAttempts = 0
					isInFaultState = false
				}

				if currentGrp == "lte" && time.Since(lastGeneralProbeTime) > 150*time.Second {
					lastGeneralProbeTime = time.Now()
					if a.stateController != nil {
						ok, winnerNodeTag := a.stateController.CheckGroupHealth(ctx, "general")
						if ok && winnerNodeTag != "" {
							log.Printf("[supervisor] Recovery: Functional node confirmed in 'general' pool ('%s'), returning [lte -> general]", winnerNodeTag)
							if switchErr := a.stateController.SwitchGroup(ctx, "general", "general_recovered", winnerNodeTag); switchErr == nil {
								if a.adaptiveWorker != nil {
									a.adaptiveWorker.Trigger()
								}
							}
						}
					}
				}
			}
		}
	}
}

func callAPI(method, endpoint string, body io.Reader) {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest(method, "http://127.0.0.1:8088"+endpoint, body)
	if err != nil {
		fmt.Printf("Error creating request: %v\n", err)
		return
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	uciStorage := config.NewUCIStorage()
	if cfg, err := uciStorage.Load(); err == nil && cfg != nil {
		token := strings.TrimSpace(cfg.APIToken)
		if token == "" {
			token = strings.TrimSpace(cfg.ClashAPISecret)
		}
		if token != "" {
			req.Header.Set("X-API-Token", token)
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("Daemon API is not responding (is cheburnetd running?): %v\n", err)
		return
	}
	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	fmt.Println(string(out))
}

func cliCheckProxy() {
	fmt.Println("Testing connectivity via Chebur.NET mixed inbound (127.0.0.1:4534)...")
	proxyURL, _ := url.Parse("http://127.0.0.1:4534")
	client := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
		Timeout: 7 * time.Second,
	}

	resp, err := client.Get("https://api.ipify.org")
	if err != nil {
		resp, err = client.Get("https://icanhazip.com")
		if err != nil {
			fmt.Printf("Proxy check FAILED: %v\n", err)
			return
		}
	}
	defer resp.Body.Close()

	ip, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		fmt.Printf("Proxy check error (HTTP %d)\n", resp.StatusCode)
		return
	}

	fmt.Printf("Proxy check OK! Outgoing IP: %s\n", strings.TrimSpace(string(ip)))
}

func cliCheckNFT() {
	out, err := exec.Command("nft", "list", "table", "inet", network.TableName).CombinedOutput()
	if err != nil {
		fmt.Printf("NFT Table %s NOT FOUND or error: %v\n", network.TableName, err)
		return
	}
	fmt.Println(string(out))
}

func cliCheckEngine() {
	sbRunning := exec.Command("pgrep", "-f", "sing-box").Run() == nil
	res := map[string]interface{}{
		"podkop_engine_running": sbRunning,
	}
	data, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(data))
}

func testDNSQuery(ctx context.Context, serverAddr string, isDoH bool) (bool, int64, string) {
	start := time.Now()

	if isDoH {
		targetURL := serverAddr
		if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
			targetURL = fmt.Sprintf("https://%s/dns-query", serverAddr)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL+"?name=google.com&type=A", nil)
		if err != nil {
			return false, 0, err.Error()
		}
		req.Header.Set("Accept", "application/dns-json")

		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return false, 0, err.Error()
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			return true, time.Since(start).Milliseconds(), ""
		}
		return false, 0, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}

	dialTarget := serverAddr
	if !strings.Contains(dialTarget, ":") {
		dialTarget += ":53"
	}

	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, networkProto, address string) (net.Conn, error) {
			d := net.Dialer{Timeout: 2 * time.Second}
			return d.DialContext(ctx, "udp", dialTarget)
		},
	}

	ips, err := r.LookupHost(ctx, "google.com")
	if err != nil || len(ips) == 0 {
		errStr := "no addresses found"
		if err != nil {
			errStr = err.Error()
		}
		return false, 0, errStr
	}

	return true, time.Since(start).Milliseconds(), ""
}

func cliCheckDNS() {
	uciStorage := config.NewUCIStorage()
	cfg, err := uciStorage.Load()

	dnsInbound := "127.0.0.42:53"
	upstreamServer := "8.8.8.8:53"
	protocol := "udp"
	isDoH := false

	if err == nil {
		protocol = cfg.DNSProtocol
		if cfg.DNSPort > 0 {
			dnsInbound = fmt.Sprintf("127.0.0.42:%d", cfg.DNSPort)
		}

		if protocol == "doh" || strings.HasPrefix(cfg.DNSServer, "https://") {
			isDoH = true
			if cfg.DNSServer != "" {
				upstreamServer = cfg.DNSServer
			} else {
				upstreamServer = "https://1.1.1.1/dns-query"
			}
		} else {
			server := cfg.DNSServer
			if server == "" {
				server = "8.8.8.8"
			}
			if !strings.Contains(server, ":") {
				server += ":53"
			}
			upstreamServer = server
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	localOk, localRTT, localErr := testDNSQuery(ctx, dnsInbound, false)
	upstreamOk, upstreamRTT, upstreamErr := testDNSQuery(ctx, upstreamServer, isDoH)

	res := map[string]interface{}{
		"local_inbound": map[string]interface{}{
			"target":  dnsInbound,
			"success": localOk,
			"rtt_ms":  localRTT,
			"error":   localErr,
		},
		"upstream_dns": map[string]interface{}{
			"target":   upstreamServer,
			"protocol": protocol,
			"success":  upstreamOk,
			"rtt_ms":   upstreamRTT,
			"error":    upstreamErr,
		},
	}

	data, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(data))
}

func cliShowEngineConfig() {
	targetPaths := []string{
		RuntimeConfigPathSingBox,
		"/var/etc/cheburnet/sing-box.json",
	}

	var raw []byte
	var resolvedPath string
	var err error

	for _, p := range targetPaths {
		if _, statErr := os.Stat(p); statErr == nil {
			raw, err = os.ReadFile(p)
			if err == nil && len(raw) > 0 {
				resolvedPath = p
				break
			}
		}
	}

	if len(raw) == 0 {
		fmt.Println("No generated runtime config found in /tmp/run/cheburnet/ or /var/etc/cheburnet/")
		return
	}

	var prettyJSON bytes.Buffer
	if err := json.Indent(&prettyJSON, raw, "", "  "); err == nil {
		fmt.Printf("--- Active podkop-engine config (%s) ---\n%s\n", resolvedPath, prettyJSON.String())
	} else {
		fmt.Printf("--- Active podkop-engine config (%s) ---\n%s\n", resolvedPath, string(raw))
	}
}

func cliGetSystemInfo() {
	model, _ := os.ReadFile("/tmp/sysinfo/model")
	osRel, _ := os.ReadFile("/etc/os-release")

	res := map[string]string{
		"model":       strings.TrimSpace(string(model)),
		"version":     CheburVersion,
		"openwrt_rel": strings.TrimSpace(string(osRel)),
	}
	data, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(data))
}

func cliGlobalCheck() {
	fmt.Println("=== 1. System Info ===")
	cliGetSystemInfo()
	fmt.Println("\n=== 2. Engine Process Status ===")
	cliCheckEngine()
	fmt.Println("\n=== 3. DNS Availability ===")
	cliCheckDNS()
	fmt.Println("\n=== 4. NFT Rules Status ===")
	cliCheckNFT()
	fmt.Println("\n=== 5. Proxy Outbound Test ===")
	cliCheckProxy()
}
