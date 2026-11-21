package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"cheburnet/internal/config"
	"cheburnet/internal/network"

	"golang.org/x/net/proxy"
)

const (
	defaultProbeURL = "http://cp.cloudflare.com/generate_204"
)

type ClashMockServer struct {
	state          *config.StateManager
	mu             sync.RWMutex
	activeOutbound string
	bestAutoNode   string
	delays         map[string]int // -1 = проверен и оффлайн, >0 = RTT в мс, отсутствует = ещё не проверялся
	probeLock      sync.Mutex
}

func NewClashMockServer(state *config.StateManager) *ClashMockServer {
	return &ClashMockServer{
		state:          state,
		activeOutbound: "auto",
		delays:         make(map[string]int),
	}
}

func (s *ClashMockServer) Start(addr string) error {
	mux := http.NewServeMux()

	mux.HandleFunc("/proxies", s.handleProxiesRoute)
	mux.HandleFunc("/proxies/", s.handleProxiesRoute)
	mux.HandleFunc("/traffic", s.handleTraffic)

	corsHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})

	server := &http.Server{
		Addr:         addr,
		Handler:      corsHandler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}

	return server.ListenAndServe()
}

// TriggerProbe запускает внеочередную пакетную проверку всех узлов
func (s *ClashMockServer) TriggerProbe(ctx context.Context) {
	s.probeAllNodesBatch(ctx)
}

// StartBackgroundProbeLoop запускает один мульти-портовый инстанс Xray и за 2-3 секунды
// проверяет все узлы реальным сквозным HTTP GET запросом.
func (s *ClashMockServer) StartBackgroundProbeLoop(ctx context.Context) {
	log.Printf("[clash-mock] Фоновый HTTP GET пробер запущен")
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}

	s.probeAllNodesBatch(ctx)

	ticker := time.NewTicker(90 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.probeAllNodesBatch(ctx)
		}
	}
}

type batchProbeTarget struct {
	node *config.GenericNode
	port int
	tag  string
}

func (s *ClashMockServer) probeAllNodesBatch(ctx context.Context) {
	if !s.probeLock.TryLock() {
		return
	}
	defer s.probeLock.Unlock()

	cfg := s.state.Get()
	if len(cfg.Nodes) == 0 {
		return
	}

	probeURL := strings.TrimSpace(cfg.URLTestURL)
	if probeURL == "" {
		probeURL = defaultProbeURL
	}

	var inbounds []map[string]interface{}
	var outbounds []map[string]interface{}
	var rules []map[string]interface{}
	var targets []batchProbeTarget
	var listeners []net.Listener

	for i, node := range cfg.Nodes {
		if node == nil {
			continue
		}
		if !isValidNodeForXray(node) {
			s.mu.Lock()
			s.delays[node.Tag] = -1
			s.mu.Unlock()
			continue
		}

		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := l.Addr().(*net.TCPAddr).Port
		listeners = append(listeners, l)

		inTag := fmt.Sprintf("in-%d", i)
		outTag := fmt.Sprintf("out-%d", i)

		ob, err := buildSingleProbeOutbound(node, outTag)
		if err != nil {
			continue
		}

		inbounds = append(inbounds, map[string]interface{}{
			"tag":      inTag,
			"listen":   "127.0.0.1",
			"port":     port,
			"protocol": "socks",
			"settings": map[string]interface{}{
				"udp":  true,
				"auth": "noauth",
			},
		})
		outbounds = append(outbounds, ob)
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"inboundTag":  []string{inTag},
			"outboundTag": outTag,
		})
		targets = append(targets, batchProbeTarget{
			node: node,
			port: port,
			tag:  node.Tag,
		})
	}

	for _, l := range listeners {
		_ = l.Close()
	}

	if len(targets) == 0 {
		return
	}

	batchCfg := map[string]interface{}{
		"log":       map[string]interface{}{"loglevel": "error"},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"routing": map[string]interface{}{
			"domainStrategy": "AsIs",
			"rules":          rules,
		},
	}

	cfgBytes, err := json.Marshal(batchCfg)
	if err != nil {
		return
	}

	randBytes := make([]byte, 4)
	_, _ = rand.Read(randBytes)
	tmpDir := "/tmp/run/cheburnet"
	_ = os.MkdirAll(tmpDir, 0755)
	tmpCfgPath := filepath.Join(tmpDir, fmt.Sprintf("batch_probe_%s.json", hex.EncodeToString(randBytes)))

	if err := os.WriteFile(tmpCfgPath, cfgBytes, 0600); err != nil {
		return
	}
	defer os.Remove(tmpCfgPath)

	batchCtx, cancelBatch := context.WithTimeout(ctx, 15*time.Second)
	defer cancelBatch()

	var stderrBuf strings.Builder
	cmd := exec.CommandContext(batchCtx, "xray", "run", "-c", tmpCfgPath)
	cmd.Env = append(os.Environ(), "XRAY_LOCATION_ASSET=/usr/share/xray")
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		log.Printf("[clash-mock] Ошибка старта batch-xray: %v", err)
		return
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	firstAddr := fmt.Sprintf("127.0.0.1:%d", targets[0].port)
	ready := false
	for i := 0; i < 100; i++ {
		if batchCtx.Err() != nil {
			return
		}
		if c, dErr := net.DialTimeout("tcp", firstAddr, 25*time.Millisecond); dErr == nil {
			_ = c.Close()
			ready = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		log.Printf("[clash-mock] Таймаут ожидания SOCKS портов batch-xray (stderr: %s)", strings.TrimSpace(stderrBuf.String()))
		return
	}

	sem := make(chan struct{}, 10)
	var wg sync.WaitGroup

	for _, t := range targets {
		wg.Add(1)
		go func(target batchProbeTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-batchCtx.Done():
				return
			}

			socksAddr := fmt.Sprintf("127.0.0.1:%d", target.port)
			delay, err := doHTTPGetViaSocks(batchCtx, socksAddr, probeURL, 3500*time.Millisecond)

			s.mu.Lock()
			if err == nil {
				ms := int(delay.Milliseconds())
				if ms <= 0 {
					ms = 1
				}
				s.delays[target.tag] = ms
			} else {
				s.delays[target.tag] = -1
			}
			s.recalculateBestAutoLocked(cfg.Nodes)
			s.mu.Unlock()
		}(t)
	}

	wg.Wait()

	s.mu.RLock()
	best := s.bestAutoNode
	bestMs := s.delays[best]
	onlineCount := 0
	for _, d := range s.delays {
		if d > 0 {
			onlineCount++
		}
	}
	s.mu.RUnlock()

	log.Printf("[clash-mock] HTTP GET пробинг завершён: онлайн %d/%d узлов. Лучший: %s (%d ms)", onlineCount, len(targets), best, bestMs)
}

func doHTTPGetViaSocks(ctx context.Context, socksAddr, targetURL string, timeout time.Duration) (time.Duration, error) {
	socksDialer, err := proxy.SOCKS5("tcp", socksAddr, nil, proxy.Direct)
	if err != nil {
		return 0, err
	}

	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(dCtx context.Context, networkName, addr string) (net.Conn, error) {
			return socksDialer.Dial(networkName, addr)
		},
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "CheburNET-Probe/1.0")

	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("http status %d", resp.StatusCode)
	}

	return elapsed, nil
}

func (s *ClashMockServer) recalculateBestAutoLocked(nodes []*config.GenericNode) {
	var bestTag string
	bestMs := 0

	for _, n := range nodes {
		if n == nil {
			continue
		}
		if d, ok := s.delays[n.Tag]; ok && d > 0 {
			if bestTag == "" || d < bestMs {
				bestTag = n.Tag
				bestMs = d
			}
		}
	}

	if bestTag != "" {
		s.bestAutoNode = bestTag
		s.delays["auto"] = bestMs
	}
}

func (s *ClashMockServer) SetNodeDelay(tag string, delayMs int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays[tag] = delayMs
}

func (s *ClashMockServer) handleProxiesRoute(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/proxies")
	path = strings.TrimPrefix(path, "/")

	if path == "" {
		if r.Method == http.MethodGet {
			s.handleProxiesList(w, r)
			return
		}
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if strings.HasSuffix(path, "/delay") {
		if r.Method == http.MethodGet {
			tagEscaped := strings.TrimSuffix(path, "/delay")
			tag, err := url.PathUnescape(tagEscaped)
			if err != nil {
				tag = tagEscaped
			}
			s.handleProxyDelay(w, r, tag)
			return
		}
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if r.Method == http.MethodGet {
		s.handleSelectorInfo(w, r, path)
		return
	}

	if r.Method == http.MethodPut {
		s.handleProxySwitch(w, r)
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func (s *ClashMockServer) effectiveNowLocked() string {
	if s.activeOutbound != "" && s.activeOutbound != "auto" {
		return s.activeOutbound
	}
	if s.bestAutoNode != "" {
		return s.bestAutoNode
	}
	return "auto"
}

func (s *ClashMockServer) handleSelectorInfo(w http.ResponseWriter, r *http.Request, selector string) {
	s.mu.RLock()
	now := s.effectiveNowLocked()
	s.mu.RUnlock()

	cfg := s.state.Get()
	allTags := []string{"auto"}
	for _, n := range cfg.Nodes {
		if n != nil {
			allTags = append(allTags, n.Tag)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"name": selector,
		"type": "Selector",
		"now":  now,
		"all":  allTags,
	})
}

func (s *ClashMockServer) handleProxiesList(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cfg := s.state.Get()
	proxies := make(map[string]interface{})

	var allTags []string
	bestAutoDelay := s.delays["auto"]

	for _, n := range cfg.Nodes {
		if n == nil {
			continue
		}
		allTags = append(allTags, n.Tag)
		delay, checked := s.delays[n.Tag]

		if delay > 0 && (bestAutoDelay <= 0 || delay < bestAutoDelay) {
			bestAutoDelay = delay
		}

		var history []map[string]interface{}
		if !checked {
			history = []map[string]interface{}{
				{"delay": 100, "time": time.Now().Format(time.RFC3339)},
			}
		} else if delay > 0 {
			history = []map[string]interface{}{
				{"delay": delay, "time": time.Now().Format(time.RFC3339)},
			}
		} else {
			history = []map[string]interface{}{}
		}

		proxies[n.Tag] = map[string]interface{}{
			"name":    n.Tag,
			"type":    n.Protocol,
			"history": history,
		}
	}

	var autoHistory []map[string]interface{}
	if bestAutoDelay > 0 {
		autoHistory = []map[string]interface{}{
			{"delay": bestAutoDelay, "time": time.Now().Format(time.RFC3339)},
		}
	} else {
		autoHistory = []map[string]interface{}{
			{"delay": 100, "time": time.Now().Format(time.RFC3339)},
		}
	}

	proxies["auto"] = map[string]interface{}{
		"name":    "auto",
		"type":    "URLTest",
		"now":     s.bestAutoNode,
		"history": autoHistory,
	}

	proxies[config.MainSelectorTag] = map[string]interface{}{
		"name": config.MainSelectorTag,
		"type": "Selector",
		"now":  s.effectiveNowLocked(),
		"all":  append([]string{"auto"}, allTags...),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"proxies": proxies,
	})
}

func isValidNodeForXray(node *config.GenericNode) bool {
	if node == nil || strings.TrimSpace(node.Address) == "" || node.Port <= 0 {
		return false
	}
	proto := strings.ToLower(strings.TrimSpace(node.Protocol))
	sec := strings.ToLower(strings.TrimSpace(node.Security))

	switch proto {
	case "vless":
		if strings.TrimSpace(node.UUID) == "" {
			return false
		}
		if sec == "reality" && strings.TrimSpace(node.PublicKey) == "" {
			return false
		}
		if sec != "reality" && sec != "tls" {
			ip := net.ParseIP(node.Address)
			if ip == nil || (!ip.IsLoopback() && !ip.IsPrivate()) {
				return false
			}
		}
	case "vmess":
		if strings.TrimSpace(node.UUID) == "" {
			return false
		}
	case "trojan", "shadowsocks", "ss", "hysteria2", "hy2", "hysteria":
		if strings.TrimSpace(node.Password) == "" && strings.TrimSpace(node.UUID) == "" {
			return false
		}
	default:
		return false
	}
	return true
}

func (s *ClashMockServer) resolveNodeForTag(tag string, cfg config.CheburConfig) *config.GenericNode {
	s.mu.RLock()
	active := s.activeOutbound
	bestAuto := s.bestAutoNode
	delaysCopy := make(map[string]int, len(s.delays))
	for k, v := range s.delays {
		delaysCopy[k] = v
	}
	s.mu.RUnlock()

	effectiveTag := tag
	if effectiveTag == config.MainSelectorTag {
		effectiveTag = active
	}

	if effectiveTag == "auto" {
		if bestAuto != "" {
			for _, n := range cfg.Nodes {
				if n != nil && n.Tag == bestAuto && isValidNodeForXray(n) {
					return n
				}
			}
		}

		var bestNode *config.GenericNode
		bestDelay := 0
		for _, n := range cfg.Nodes {
			if !isValidNodeForXray(n) {
				continue
			}
			if d, ok := delaysCopy[n.Tag]; ok && d > 0 {
				if bestNode == nil || d < bestDelay {
					bestNode = n
					bestDelay = d
				}
			}
		}
		if bestNode != nil {
			return bestNode
		}

		for _, n := range cfg.Nodes {
			if isValidNodeForXray(n) {
				return n
			}
		}
		return nil
	}

	for _, n := range cfg.Nodes {
		if n != nil && (n.Tag == effectiveTag || n.Tag == tag) {
			return n
		}
	}

	return nil
}

func (s *ClashMockServer) handleProxyDelay(w http.ResponseWriter, r *http.Request, tag string) {
	timeoutMs := 3500
	if tStr := r.URL.Query().Get("timeout"); tStr != "" {
		if tVal, err := strconv.Atoi(tStr); err == nil && tVal > 0 {
			timeoutMs = tVal
		}
	}
	if timeoutMs < 2500 {
		timeoutMs = 2500
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond

	probeURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if probeURL == "" {
		probeURL = defaultProbeURL
	}

	cfg := s.state.Get()
	targetNode := s.resolveNodeForTag(tag, cfg)

	if targetNode == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "proxy not found"})
		return
	}

	if tag == "auto" || tag == config.MainSelectorTag {
		s.mu.RLock()
		cachedMs, hasCached := s.delays[targetNode.Tag]
		s.mu.RUnlock()
		if hasCached && cachedMs > 0 {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": cachedMs})
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), timeout+1500*time.Millisecond)
	defer cancel()

	delay, err := s.measureSingleNodeHTTPGet(ctx, targetNode, probeURL, timeout)
	if err != nil {
		s.mu.Lock()
		s.delays[targetNode.Tag] = -1
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGatewayTimeout)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": err.Error()})
		return
	}

	delayMs := int(delay.Milliseconds())
	if delayMs <= 0 {
		delayMs = 1
	}

	s.mu.Lock()
	s.delays[targetNode.Tag] = delayMs
	s.recalculateBestAutoLocked(cfg.Nodes)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"delay": delayMs})
}

func (s *ClashMockServer) measureSingleNodeHTTPGet(ctx context.Context, node *config.GenericNode, targetURL string, timeout time.Duration) (time.Duration, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("alloc port: %w", err)
	}
	freePort := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()

	outboundObj, err := buildSingleProbeOutbound(node, "probe-out")
	if err != nil {
		return 0, err
	}

	probeCfg := map[string]interface{}{
		"log": map[string]interface{}{"loglevel": "none"},
		"inbounds": []map[string]interface{}{
			{
				"tag":      "probe-socks",
				"listen":   "127.0.0.1",
				"port":     freePort,
				"protocol": "socks",
				"settings": map[string]interface{}{
					"udp":  true,
					"auth": "noauth",
				},
			},
		},
		"outbounds": []map[string]interface{}{outboundObj},
	}

	cfgBytes, err := json.Marshal(probeCfg)
	if err != nil {
		return 0, err
	}

	randBytes := make([]byte, 4)
	_, _ = rand.Read(randBytes)
	tmpDir := "/tmp/run/cheburnet"
	_ = os.MkdirAll(tmpDir, 0755)
	tmpCfgPath := filepath.Join(tmpDir, fmt.Sprintf("probe_%s.json", hex.EncodeToString(randBytes)))

	if err := os.WriteFile(tmpCfgPath, cfgBytes, 0600); err != nil {
		return 0, err
	}
	defer os.Remove(tmpCfgPath)

	cmd := exec.CommandContext(ctx, "xray", "run", "-c", tmpCfgPath)
	cmd.Env = append(os.Environ(), "XRAY_LOCATION_ASSET=/usr/share/xray")
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start probe xray: %w", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	socksAddr := fmt.Sprintf("127.0.0.1:%d", freePort)
	ready := false
	for i := 0; i < 60; i++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if conn, dialErr := net.DialTimeout("tcp", socksAddr, 25*time.Millisecond); dialErr == nil {
			_ = conn.Close()
			ready = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		return 0, fmt.Errorf("probe xray socks port not ready")
	}

	return doHTTPGetViaSocks(ctx, socksAddr, targetURL, timeout)
}

func buildSingleProbeOutbound(node *config.GenericNode, outTag string) (map[string]interface{}, error) {
	if node == nil || node.Address == "" || node.Port <= 0 {
		return nil, fmt.Errorf("invalid node parameters")
	}

	proto := strings.ToLower(strings.TrimSpace(node.Protocol))
	out := map[string]interface{}{
		"tag": outTag,
	}

	sockopt := map[string]interface{}{
		"mark": network.EmergencyDirectMarkInt,
	}
	if node.BindInterface != "" {
		sockopt["interface"] = strings.TrimSpace(node.BindInterface)
	}

	streamSettings := map[string]interface{}{
		"sockopt": sockopt,
	}

	sec := strings.ToLower(strings.TrimSpace(node.Security))
	netType := strings.ToLower(strings.TrimSpace(node.Network))
	if netType == "" {
		netType = "tcp"
	}

	sni := strings.TrimSpace(node.SNI)
	if sni == "" {
		sni = strings.TrimSpace(node.Host)
	}
	if sni == "" {
		sni = node.Address
	}

	switch proto {
	case "vless":
		if sec != "reality" && sec != "tls" {
			ip := net.ParseIP(node.Address)
			isPrivate := ip != nil && (ip.IsLoopback() || ip.IsPrivate())
			if !isPrivate {
				return nil, fmt.Errorf("vless without TLS/Reality prohibited")
			}
		}

		out["protocol"] = "vless"
		out["settings"] = map[string]interface{}{
			"vnext": []map[string]interface{}{
				{
					"address": node.Address,
					"port":    node.Port,
					"users": []map[string]interface{}{
						{
							"id":         strings.TrimSpace(node.UUID),
							"encryption": "none",
							"flow":       strings.TrimSpace(node.Flow),
						},
					},
				},
			},
		}
		streamSettings["network"] = netType
		if sec == "reality" {
			streamSettings["security"] = "reality"
			streamSettings["realitySettings"] = map[string]interface{}{
				"serverName":  sni,
				"publicKey":   strings.TrimSpace(node.PublicKey),
				"shortId":     strings.TrimSpace(node.ShortID),
				"fingerprint": strings.TrimSpace(node.Fingerprint),
			}
		} else if sec == "tls" {
			streamSettings["security"] = "tls"
			streamSettings["tlsSettings"] = map[string]interface{}{
				"serverName":    sni,
				"allowInsecure": node.Insecure,
			}
		}
		switch netType {
		case "ws":
			streamSettings["wsSettings"] = map[string]interface{}{
				"path":    node.Path,
				"headers": map[string]string{"Host": node.Host},
			}
		case "grpc":
			streamSettings["grpcSettings"] = map[string]interface{}{
				"serviceName": node.Path,
				"multiMode":   true,
			}
		case "xhttp", "splithttp":
			streamSettings["network"] = "xhttp"
			xhttpObj := map[string]interface{}{
				"path": node.Path,
				"host": node.Host,
			}
			if node.XHTTPMode != "" {
				xhttpObj["mode"] = node.XHTTPMode
			}
			if len(node.XHTTPHeaders) > 0 || node.XHTTPNoGRPC {
				extraMap := make(map[string]interface{})
				if len(node.XHTTPHeaders) > 0 {
					extraMap["headers"] = node.XHTTPHeaders
				}
				if node.XHTTPNoGRPC {
					extraMap["noGRPCHeader"] = true
				}
				xhttpObj["extra"] = extraMap
			}
			streamSettings["xhttpSettings"] = xhttpObj
		}

	case "vmess":
		method := strings.TrimSpace(node.Method)
		if method == "" {
			method = "auto"
		}
		out["protocol"] = "vmess"
		out["settings"] = map[string]interface{}{
			"vnext": []map[string]interface{}{
				{
					"address": node.Address,
					"port":    node.Port,
					"users": []map[string]interface{}{
						{
							"id":       strings.TrimSpace(node.UUID),
							"security": method,
						},
					},
				},
			},
		}
		streamSettings["network"] = netType
		if sec == "tls" {
			streamSettings["security"] = "tls"
			streamSettings["tlsSettings"] = map[string]interface{}{
				"serverName":    sni,
				"allowInsecure": node.Insecure,
			}
		}
		if netType == "ws" {
			streamSettings["wsSettings"] = map[string]interface{}{
				"path":    node.Path,
				"headers": map[string]string{"Host": node.Host},
			}
		}

	case "hysteria2", "hy2", "hysteria":
		password := node.Password
		if password == "" {
			password = node.UUID
		}
		out["protocol"] = "hysteria"
		out["settings"] = map[string]interface{}{
			"version": 2,
			"address": node.Address,
			"port":    node.Port,
		}
		streamSettings["network"] = "hysteria"
		streamSettings["security"] = "tls"
		streamSettings["tlsSettings"] = map[string]interface{}{
			"serverName":    sni,
			"allowInsecure": node.Insecure,
		}
		streamSettings["hysteriaSettings"] = map[string]interface{}{
			"version":        2,
			"auth":           strings.TrimSpace(password),
			"udpIdleTimeout": 60,
		}

	case "trojan":
		out["protocol"] = "trojan"
		out["settings"] = map[string]interface{}{
			"servers": []map[string]interface{}{
				{
					"address":  node.Address,
					"port":     node.Port,
					"password": strings.TrimSpace(node.Password),
				},
			},
		}
		streamSettings["network"] = netType
		streamSettings["security"] = "tls"
		streamSettings["tlsSettings"] = map[string]interface{}{
			"serverName":    sni,
			"allowInsecure": node.Insecure,
		}

	case "shadowsocks", "ss":
		out["protocol"] = "shadowsocks"
		out["settings"] = map[string]interface{}{
			"servers": []map[string]interface{}{
				{
					"address":  node.Address,
					"port":     node.Port,
					"method":   strings.TrimSpace(node.Method),
					"password": strings.TrimSpace(node.Password),
				},
			},
		}

	default:
		return nil, fmt.Errorf("unsupported protocol: %s", proto)
	}

	out["streamSettings"] = streamSettings
	return out, nil
}

func (s *ClashMockServer) handleProxySwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	s.activeOutbound = req.Name
	s.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)
}

func (s *ClashMockServer) handleTraffic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"up":   1024,
		"down": 4096,
	})
}
