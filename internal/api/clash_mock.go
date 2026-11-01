package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"cheburnet/internal/config"
	"cheburnet/internal/network"
)

type ClashMockServer struct {
	state          *config.StateManager
	mu             sync.RWMutex
	activeOutbound string
	delays         map[string]int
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

	server := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	return server.ListenAndServe()
}

func (s *ClashMockServer) SetNodeDelay(tag string, delayMs int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays[tag] = delayMs
}

func (s *ClashMockServer) handleProxiesRoute(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/proxies")
	path = strings.TrimPrefix(path, "/")

	// 1. GET /proxies -> Список всех прокси
	if path == "" {
		if r.Method == http.MethodGet {
			s.handleProxiesList(w, r)
			return
		}
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 2. GET /proxies/{tag}/delay -> Измерение задержки ноды (для LuCI и probe_enabled)[cite: 20]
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

	// 3. PUT /proxies/{selector} -> Переключение селектора
	if r.Method == http.MethodPut {
		s.handleProxySwitch(w, r)
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func (s *ClashMockServer) handleProxiesList(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cfg := s.state.Get()
	proxies := make(map[string]interface{})

	var allTags []string
	for _, n := range cfg.Nodes {
		allTags = append(allTags, n.Tag)
		delay := s.delays[n.Tag]
		if delay == 0 {
			delay = 100
		}
		proxies[n.Tag] = map[string]interface{}{
			"name": n.Tag,
			"type": n.Protocol,
			"history": []map[string]interface{}{
				{"delay": delay, "time": time.Now().Format(time.RFC3339)},
			},
		}
	}

	proxies[config.MainSelectorTag] = map[string]interface{}{
		"name": config.MainSelectorTag,
		"type": "Selector",
		"now":  s.activeOutbound,
		"all":  append([]string{"auto"}, allTags...),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"proxies": proxies,
	})
}

func (s *ClashMockServer) handleProxyDelay(w http.ResponseWriter, r *http.Request, tag string) {
	timeoutMs := 1600
	if tStr := r.URL.Query().Get("timeout"); tStr != "" {
		if tVal, err := strconv.Atoi(tStr); err == nil && tVal > 0 {
			timeoutMs = tVal
		}
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond

	cfg := s.state.Get()
	var targetNode *config.GenericNode

	effectiveTag := tag
	s.mu.RLock()
	if effectiveTag == config.MainSelectorTag || effectiveTag == "auto" {
		effectiveTag = s.activeOutbound
	}
	s.mu.RUnlock()

	for _, n := range cfg.Nodes {
		if n.Tag == effectiveTag || n.Tag == tag {
			targetNode = n
			break
		}
	}

	if targetNode == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "proxy not found"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	delay, err := pingNodeDirect(ctx, targetNode, timeout)
	if err != nil {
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
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"delay": delayMs})
}

func pingNodeDirect(ctx context.Context, node *config.GenericNode, timeout time.Duration) (time.Duration, error) {
	if node.Address == "" || node.Port <= 0 {
		return 0, fmt.Errorf("invalid address/port")
	}

	target := net.JoinHostPort(node.Address, strconv.Itoa(node.Port))
	dialer := network.NewBypassDialer(timeout, network.EmergencyDirectMarkInt)

	proto := strings.ToLower(node.Protocol)
	sec := strings.ToLower(node.Security)

	start := time.Now()

	// Для Hysteria 2 замеряем UDP
	if proto == "hysteria2" || proto == "hy2" || proto == "hysteria" {
		conn, err := dialer.DialContext(ctx, "udp", target)
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(timeout))
		if _, err := conn.Write([]byte{0x00}); err != nil {
			return 0, err
		}
		return time.Since(start), nil
	}

	// Для TCP протоколов (VLESS, Trojan, SS)
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return 0, err
	}
	defer conn.Close()

	if sec == "tls" || sec == "reality" {
		sni := strings.TrimSpace(node.SNI)
		if sni == "" {
			sni = strings.TrimSpace(node.Host)
		}
		if sni == "" {
			sni = node.Address
		}

		tlsConn := tls.Client(conn, &tls.Config{
			ServerName:         sni,
			InsecureSkipVerify: node.Insecure,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return 0, fmt.Errorf("tls handshake: %w", err)
		}
	}

	return time.Since(start), nil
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
