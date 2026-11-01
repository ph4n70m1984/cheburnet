package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"cheburnet/internal/config"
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

	mux.HandleFunc("/proxies", s.handleProxies)
	mux.HandleFunc("/proxies/", s.handleProxySwitch)
	mux.HandleFunc("/traffic", s.handleTraffic)

	server := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
	}

	return server.ListenAndServe()
}

func (s *ClashMockServer) SetNodeDelay(tag string, delayMs int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays[tag] = delayMs
}

func (s *ClashMockServer) handleProxies(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cfg := s.state.Get()
	proxies := make(map[string]interface{})

	var allTags []string
	for _, n := range cfg.Nodes {
		allTags = append(allTags, n.Tag)
		delay := s.delays[n.Tag]
		if delay == 0 {
			delay = 120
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

func (s *ClashMockServer) handleProxySwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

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
