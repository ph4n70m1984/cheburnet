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
)

var (
	CheburVersion            = "0.1.0-xray"
	RuntimeConfigPathXray    = "/tmp/run/cheburnet/xray.json"
	DefaultAPIBind           = "0.0.0.0:8088"
	PIDFile                  = "/var/run/cheburnetd.pid"
	PersistentNodesCachePath = "/etc/cheburnet/nodes_cache.json"

	lastKnownActiveNode   string
	lastKnownActiveNodeMu sync.RWMutex
)

func initMemoryLimits() {
	debug.SetMemoryLimit(48 * 1024 * 1024)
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
	xrayEng         *engine.XrayEngine
	activeEng       engine.Engine
	hub             *telemetry.Hub
	server          *api.Server
	clashMock       *api.ClashMockServer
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
		"    upgrade [target]        Run upgrade (target: all | cheburnet | xray)\n\n" +
		"Diagnostics & Network:\n" +
		"    check_proxy             Check proxy connectivity through mixed port\n" +
		"    check_nft               Check NFT rules presence\n" +
		"    check_nft_rules         Check NFT mangle/proxy rule counters\n" +
		"    check_engine            Check proxy engine (xray) process status\n" +
		"    check_dns_available     Check local and upstream DNS availability\n" +
		"    check_logs              Show journal logs filtered by cheburnet\n" +
		"    global_check            Run end-to-end system diagnostic\n\n" +
		"Inspection & Management:\n" +
		"    show_config             Display parsed UCI configuration\n" +
		"    show_engine_config      Show generated JSON config of xray\n" +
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
		mixedPort = 2080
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
			fmt.Printf("Chebur.NET is not running: %v\n", err)
			os.Exit(1)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 1 {
			fmt.Printf("Invalid PID found in %s\n", PIDFile)
			os.Exit(1)
		}
		if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
			fmt.Printf("Failed to send SIGHUP: %v\n", err)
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
		clean := strings.ToLower(strings.Trim(strings.TrimSpace(raw), "'\"`"))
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
		return nil, fmt.Errorf("another daemon instance is running: %w", err)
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

func (a *App) handleSubscriptionAutoUpdate(ctx context.Context, targetSub config.SubscriptionConfig) {
	cleanName := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(targetSub.Name), "\n", ""), "\r", "")
	log.Printf("[subscription-loop] Triggered auto-update for: %s", cleanName)

	normalizedSub := targetSub
	normalizedSub.Name = cleanName

	freshNodes, err := a.subWorker.FetchNodes(ctx, normalizedSub)
	if err != nil || len(freshNodes) == 0 {
		log.Printf("[subscription-loop] Auto-update failed for %s: %v (pool kept)", cleanName, err)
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
		return
	}

	reloadCtx, cancelReload := context.WithTimeout(ctx, 60*time.Second)
	defer cancelReload()

	if err := engine.SafeReload(reloadCtx, eng, candidate, RuntimeConfigPathXray); err != nil {
		log.Printf("[subscription-loop] ERROR: Engine reload failed for %s: %v", cleanName, err)
		return
	}

	_, _ = a.state.Commit(candidate, false)
	_ = saveNodesCache(candidate.Nodes)

	if a.clashMock != nil {
		go a.clashMock.TriggerProbe(ctx)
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
	pidLockFile, err := acquirePIDLock(PIDFile)
	if err != nil {
		log.Fatalf("[FATAL] Startup aborted: %v", err)
	}
	defer func() {
		_ = syscall.Flock(int(pidLockFile.Fd()), syscall.LOCK_UN)
		_ = pidLockFile.Close()
		_ = os.Remove(PIDFile)
	}()

	network.CleanupRouting()
	_ = network.FlushNFTRules()
	network.RestoreDnsmasq()

	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC RECOVER] %v", r)
		}
		network.CleanupRouting()
		_ = network.FlushNFTRules()
		network.RestoreDnsmasq()
	}()

	ipv6Mgr := network.NewIPv6Manager()
	_ = ipv6Mgr.EnsureIPv6Disabled()

	uciStorage := config.NewUCIStorage()
	initialConfig, err := uciStorage.Load()
	if err != nil {
		log.Fatalf("[FATAL] Load config failed: %v", err)
	}

	setupBootstrapResolver(initialConfig)
	initialConfig.Engine = "xray"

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

	if len(initialConfig.Nodes) == 0 && len(diskCachedNodes) > 0 {
		initialConfig.Nodes = diskCachedNodes
	}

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
		fetched := loadSubnetsFromCompressedStorage(rulesLoader, allRuleSets)
		allSubnets = append(allSubnets, fetched...)
	}

	xrayEngine := engine.NewXrayEngine()
	hub := telemetry.NewHub()
	healthTracker := engine.NewHealthTracker()
	diagEngine := diagnostics.NewEngine(initialConfig.TProxyPort)
	hub.SetDiagnosticsEngine(diagEngine)

	updManager := updater.NewManager("ph4n70m1984/cheburnet", CheburVersion, initialConfig.UpdateChannel, initialConfig.MixedPort, mixedProxyAliveChecker)
	rulesMgr := ruleset.NewManager(&diagReporterAdapter{diag: diagEngine}, initialConfig.MixedPort)

	prober := adaptive.NewProber("http://127.0.0.1:9090", initialConfig.ClashAPISecret)
	stateController := adaptive.NewStateController(state, prober)
	adaptiveWorker := adaptive.NewWorker(state, prober, stateController)
	sentinel := adaptive.NewCensorshipSentinel(state, stateController, initialConfig.MixedPort)
	domainLearner := learning.NewDomainLearner(state, initialConfig.ClashAPISecret, initialConfig.AutoLearnDomains, xrayEngine)

	clashMock := api.NewClashMockServer(state)

	app := &App{
		state:           state,
		uciStorage:      uciStorage,
		xrayEng:         xrayEngine,
		activeEng:       xrayEngine,
		hub:             hub,
		clashMock:       clashMock,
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

	if err := network.ApplyNFTRules(proxyIfaces, allSubnets, fullProxyIPs, initialConfig.TProxyPort, isGlobal); err != nil {
		log.Fatalf("[FATAL] nftables setup error: %v", err)
	}
	if err := network.SetupRouting(); err != nil {
		log.Fatalf("[FATAL] routing setup error: %v", err)
	}
	_ = network.ConfigureDnsmasq(initialConfig.DNSPort)

	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	defer daemonCancel()

	if err := app.startActiveEngine(daemonCtx); err != nil {
		log.Fatalf("[FATAL] Engine xray failed to start: %v", err)
	}

	// Слушаем на 0.0.0.0:9090, чтобы запросы /proxies из браузера (LuCI) принимались по LAN IP роутера
	go func() {
		if err := clashMock.Start("0.0.0.0:9090"); err != nil {
			log.Printf("[INFO] Clash mock server terminated: %v", err)
		}
	}()
	// Запускаем фоновый сквозной HTTP GET пробинг узлов и расчёт активного сервера
	go clashMock.StartBackgroundProbeLoop(daemonCtx)

	app.rulesCron = network.NewRulesetCron(
		rulesLoader,
		allRuleSets,
		initialConfig.RulesetUpdateInterval,
		func() error {
			_ = engine.UpdateCustomGeosite(daemonCtx)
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
		func() {
			_ = service.RestartAsync()
		},
	)

	go adaptiveWorker.Start(daemonCtx)
	go sentinel.Start(daemonCtx)
	go domainLearner.StartLoop(daemonCtx)

	srv := api.NewServer(
		state,
		hub,
		subWorker,
		updManager,
		app.getCurrentEngine,
		func(name string) error {
			return fmt.Errorf("engine switching is disabled: xray is the dedicated core")
		},
		app.rulesCron,
		diagEngine,
		func(action string) error {
			switch action {
			case "restart_engine":
				return app.restartActiveEngine(daemonCtx)
			case "reload_firewall":
				return exec.Command("fw4", "reload").Run()
			default:
				return fmt.Errorf("action %s is not supported", action)
			}
		},
	)
	app.server = srv

	go func() {
		if err := srv.Listen(DefaultAPIBind); err != nil {
			log.Printf("[INFO] API Server stopped: %v", err)
		}
	}()

	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	for sig := range sigChan {
		if sig == syscall.SIGHUP {
			go func() {
				if !app.engineOpMu.TryLock() {
					return
				}
				defer app.engineOpMu.Unlock()
				_ = app.reloadActiveEngineLocked(daemonCtx)
			}()
			continue
		}
		break
	}

	daemonCancel()
	_ = srv.Shutdown()
	app.stopActiveEngine()
	network.CleanupRouting()
	_ = network.FlushNFTRules()
	network.RestoreDnsmasq()
	log.Println("[INFO] Chebur.NET stopped.")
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

func (a *App) reloadActiveEngineLocked(ctx context.Context) error {
	diskCfg, err := a.uciStorage.Load()
	if err != nil {
		return err
	}
	candidate := *diskCfg
	prevCfg := a.state.Get()
	candidate.Nodes = prevCfg.Nodes
	if len(candidate.Nodes) == 0 {
		candidate.Nodes = loadNodesCache()
	}

	a.mu.RLock()
	eng := a.activeEng
	a.mu.RUnlock()

	if eng == nil {
		return fmt.Errorf("no active engine")
	}

	if err := engine.SafeReload(ctx, eng, &candidate, RuntimeConfigPathXray); err != nil {
		log.Printf("[ERROR] SafeReload candidate aborted: %s rejected candidate config: %v", eng.Name(), err)
		return fmt.Errorf("candidate engine reload rejected: %w", err)
	}

	_, _ = a.state.Commit(&candidate, false)
	if a.clashMock != nil {
		go a.clashMock.TriggerProbe(ctx)
	}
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

	targetPath := RuntimeConfigPathXray
	_ = eng.Stop()
	time.Sleep(100 * time.Millisecond)
	err := eng.Start(ctx, targetPath)
	if err == nil && a.clashMock != nil {
		go a.clashMock.TriggerProbe(ctx)
	}
	return err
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

	targetPath := RuntimeConfigPathXray
	if err := eng.BuildConfig(&cfg, targetPath); err != nil {
		return fmt.Errorf("build xray config failed: %w", err)
	}
	if err := eng.ValidateConfig(ctx, targetPath); err != nil {
		return fmt.Errorf("validate xray config failed: %w", err)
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
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("Daemon API is not responding: %v\n", err)
		return
	}
	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	fmt.Println(string(out))
}

func cliCheckProxy() {
	proxyURL, _ := url.Parse("http://127.0.0.1:2080")
	client := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
		Timeout: 7 * time.Second,
	}

	resp, err := client.Get("https://api.ipify.org")
	if err != nil {
		fmt.Printf("Proxy check FAILED: %v\n", err)
		return
	}
	defer resp.Body.Close()
	ip, _ := io.ReadAll(resp.Body)
	fmt.Printf("Proxy check OK! Outgoing IP: %s\n", strings.TrimSpace(string(ip)))
}

func cliCheckNFT() {
	out, err := exec.Command("nft", "list", "table", "inet", network.TableName).CombinedOutput()
	if err != nil {
		fmt.Printf("NFT Table %s NOT FOUND: %v\n", network.TableName, err)
		return
	}
	fmt.Println(string(out))
}

func cliCheckEngine() {
	xrayRunning := exec.Command("pgrep", "-f", "xray").Run() == nil
	res := map[string]interface{}{
		"xray_running": xrayRunning,
	}
	data, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(data))
}

func cliCheckDNS() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "udp", "127.0.0.42:53")
	if err != nil {
		fmt.Printf("DNS Inbound Check FAILED: %v\n", err)
		return
	}
	_ = conn.Close()
	fmt.Println("DNS Inbound 127.0.0.42:53 is REACHABLE")
}

func cliShowEngineConfig() {
	raw, err := os.ReadFile(RuntimeConfigPathXray)
	if err != nil {
		fmt.Println("No generated runtime config found in", RuntimeConfigPathXray)
		return
	}
	var prettyJSON bytes.Buffer
	if err := json.Indent(&prettyJSON, raw, "", "  "); err == nil {
		fmt.Printf("--- Active xray config (%s) ---\n%s\n", RuntimeConfigPathXray, prettyJSON.String())
	} else {
		fmt.Printf("--- Active xray config (%s) ---\n%s\n", RuntimeConfigPathXray, string(raw))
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
