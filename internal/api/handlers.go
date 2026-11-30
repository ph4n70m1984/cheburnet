package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"cheburnet/internal/config"
	"cheburnet/internal/engine"
	"cheburnet/internal/engine/adaptive"
	"cheburnet/internal/service"
	"cheburnet/pkg/uri"

	"github.com/gofiber/fiber/v2"
)

const TargetConfigPath = "/tmp/run/cheburnet/sing-box.json"

var (
	lastActiveNode   string
	lastActiveNodeMu sync.RWMutex
)

type DelayResult struct {
	Delay   *int   `json:"delay"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
}

func persistNodesCache(nodes []*config.GenericNode) {
	if len(nodes) == 0 {
		return
	}
	_ = os.MkdirAll("/etc/cheburnet", 0755)
	data, err := json.MarshalIndent(nodes, "", "  ")
	if err != nil {
		return
	}
	tmpPath := "/etc/cheburnet/nodes_cache.json.tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err == nil {
		_ = os.Rename(tmpPath, "/etc/cheburnet/nodes_cache.json")
	}
}

func (s *Server) clashRequest(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	targetURL := "http://127.0.0.1:9090" + path
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}

	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	cfg := s.state.Get()
	if secret := strings.TrimSpace(cfg.ClashAPISecret); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	return s.clashClient.Do(req)
}

func (s *Server) getRealActiveNode(ctx context.Context, defaultTag string) string {
	lastActiveNodeMu.RLock()
	cached := lastActiveNode
	lastActiveNodeMu.RUnlock()

	if cached == "" {
		cached = defaultTag
	}

	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	resp, err := s.clashRequest(reqCtx, http.MethodGet, "/proxies/"+config.MainSelectorTag, nil)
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
		lastActiveNodeMu.Lock()
		lastActiveNode = result.Now
		lastActiveNodeMu.Unlock()
		return result.Now
	}

	return cached
}

func (s *Server) handleStatus(c *fiber.Ctx) error {
	cfg := s.state.Get()

	outboundIP := "Офлайн"

	reqCtx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.ipify.org", nil)
	if err == nil {
		if resp, err := s.ipifyClient.Do(req); err == nil {
			if b, err := io.ReadAll(io.LimitReader(resp.Body, 64)); err == nil {
				outboundIP = strings.TrimSpace(string(b))
			}
			_ = resp.Body.Close()
		}
	}

	activeNode := "auto"
	if len(cfg.Nodes) > 0 {
		fallback := "auto"
		if strings.ToLower(strings.TrimSpace(cfg.ConfigType)) != "urltest" {
			fallback = cfg.Nodes[0].Tag
		}
		activeNode = s.getRealActiveNode(c.Context(), fallback)
	}

	return c.JSON(fiber.Map{
		"engine":       "sing-box",
		"nodes_count":  len(cfg.Nodes),
		"active_node":  activeNode,
		"active_group": cfg.ActiveGroup,
		"auto_hwid":    cfg.AutoHWID,
		"custom_hwid":  cfg.CustomHWID,
		"outbound_ip":  outboundIP,
		"features": fiber.Map{
			"public_sub":     HasPublicSubFeature,
			"adaptive_probe": adaptive.IsEnabled(),
		},
	})
}

func (s *Server) handleGetNodes(c *fiber.Ctx) error {
	cfg := s.state.Get()

	fallback := "auto"
	isURLTest := strings.ToLower(strings.TrimSpace(cfg.ConfigType)) == "urltest" || cfg.ConfigType == ""
	isAdaptive := strings.ToLower(strings.TrimSpace(cfg.ConfigType)) == "adaptive"

	if !isURLTest && len(cfg.Nodes) > 0 {
		fallback = cfg.Nodes[0].Tag
	}
	activeNode := s.getRealActiveNode(c.Context(), fallback)

	type nodeView struct {
		Tag      string `json:"tag"`
		Protocol string `json:"protocol"`
		Address  string `json:"address,omitempty"`
		Port     int    `json:"port,omitempty"`
		Active   bool   `json:"active"`
		Latency  int    `json:"latency"`
		Status   string `json:"status"`
	}

	latencies := make(map[string]int)
	bestLatency := 0

	reqCtx, cancel := context.WithTimeout(c.Context(), 1500*time.Millisecond)
	defer cancel()

	if resp, err := s.clashRequest(reqCtx, http.MethodGet, "/proxies", nil); err == nil && resp.StatusCode == http.StatusOK {
		var clashData struct {
			Proxies map[string]struct {
				History []struct {
					Delay int `json:"delay"`
				} `json:"history"`
				Now string `json:"now"`
			} `json:"proxies"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&clashData); err == nil {
			for tag, p := range clashData.Proxies {
				if len(p.History) > 0 {
					latencies[tag] = p.History[len(p.History)-1].Delay
				}
			}

			if autoGroup, ok := clashData.Proxies["auto"]; ok && autoGroup.Now != "" {
				bestLatency = latencies[autoGroup.Now]
			}
		}
		_ = resp.Body.Close()
	}

	var res []nodeView

	if len(cfg.Nodes) > 0 && isURLTest {
		autoStatus := "● Доступен"
		if bestLatency == 0 {
			autoStatus = "● Ожидание"
		}

		res = append(res, nodeView{
			Tag:      "auto",
			Protocol: "urltest",
			Active:   activeNode == "auto",
			Latency:  bestLatency,
			Status:   autoStatus,
		})
	}

	for _, n := range cfg.Nodes {
		d := latencies[n.Tag]

		if d == 0 && isAdaptive && s.adaptiveProber != nil {
			if m := s.adaptiveProber.GetNodeMetric(n.Tag); m != nil && m.RTT > 0 {
				d = int(m.RTT.Milliseconds())
			}
		}

		status := "● Доступен"
		if d == 0 {
			status = "● Ожидание"
		}

		res = append(res, nodeView{
			Tag:      n.Tag,
			Protocol: n.Protocol,
			Address:  n.Address,
			Port:     n.Port,
			Active:   activeNode == n.Tag,
			Latency:  d,
			Status:   status,
		})
	}

	return c.JSON(res)
}

func (s *Server) handleSelectNode(c *fiber.Ctx) error {
	var req struct {
		Tag string `json:"tag"`
	}
	if err := c.BodyParser(&req); err != nil || req.Tag == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "tag is required"})
	}

	payload, err := json.Marshal(map[string]string{
		"name": req.Tag,
	})
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "marshal payload failed"})
	}

	reqCtx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
	defer cancel()

	resp, err := s.clashRequest(reqCtx, http.MethodPut, "/proxies/"+config.MainSelectorTag, payload)
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"error": "failed to reach sing-box API: " + err.Error()})
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": fmt.Sprintf("sing-box returned code %d", resp.StatusCode)})
	}

	lastActiveNodeMu.Lock()
	lastActiveNode = req.Tag
	lastActiveNodeMu.Unlock()

	return c.JSON(fiber.Map{
		"status":      "ok",
		"active_node": req.Tag,
	})
}

func (s *Server) handleAddNode(c *fiber.Ctx) error {
	var req struct {
		URI string `json:"uri"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	candidate := s.state.Clone()
	node, err := uri.ParseNodeURI(req.URI, candidate.AutoHWID, candidate.CustomHWID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	candidate.Nodes = append(candidate.Nodes, node)
	candidate.ManualNodes = append(candidate.ManualNodes, req.URI)

	eng := s.getEngine()
	if eng != nil {
		if err := engine.SafeReload(c.Context(), eng, candidate, TargetConfigPath); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to safely reload engine with new node: " + err.Error(),
			})
		}
	}

	committed, err := s.state.Commit(candidate, false)
	if err != nil {
		log.Printf("[WARN] State commit warning: %v", err)
	}
	persistNodesCache(committed.Nodes)

	return c.JSON(fiber.Map{"status": "ok", "node": node, "total_nodes": len(committed.Nodes)})
}

func (s *Server) handleUpdateSubscriptions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
	defer cancel()

	_ = exec.CommandContext(ctx, "uci", "commit", "cheburnet").Run()

	prevCfg := s.state.Get()
	candidate := s.state.Clone()

	uciStorage := config.NewUCIStorage()
	if freshCfg, err := uciStorage.Load(); err == nil && freshCfg != nil {
		candidate.Subscriptions = freshCfg.Subscriptions
		candidate.ManualNodes = freshCfg.ManualNodes
		candidate.AutoHWID = freshCfg.AutoHWID
		candidate.CustomHWID = freshCfg.CustomHWID
		candidate.RuleSets = freshCfg.RuleSets
		candidate.RulesetUpdateInterval = freshCfg.RulesetUpdateInterval
		candidate.ClashAPISecret = freshCfg.ClashAPISecret
		candidate.NodeGroups = freshCfg.NodeGroups
		candidate.Groups = freshCfg.Groups
	}

	var allNodes []*config.GenericNode

	for _, raw := range candidate.ManualNodes {
		if node, err := uri.ParseNodeURI(raw, candidate.AutoHWID, candidate.CustomHWID); err == nil {
			allNodes = append(allNodes, node)
		}
	}

	updatedSubs := 0
	for _, sub := range candidate.Subscriptions {
		if strings.TrimSpace(sub.URL) == "" || !sub.Enabled {
			continue
		}
		nodes, err := s.subWorker.FetchNodes(ctx, sub)
		if err == nil && len(nodes) > 0 {
			allNodes = append(allNodes, nodes...)
			updatedSubs++
		} else {
			log.Printf("[api] subscription '%s' fetch failed (%v), keeping cached nodes", sub.Name, err)
			prefix := fmt.Sprintf("[%s] ", strings.TrimSpace(sub.Name))
			for _, oldNode := range prevCfg.Nodes {
				if sub.Name != "" && strings.HasPrefix(oldNode.Tag, prefix) {
					allNodes = append(allNodes, oldNode)
				}
			}
		}
	}

	candidate.Nodes = allNodes

	eng := s.getEngine()
	if eng != nil && len(candidate.Nodes) > 0 {
		if err := engine.SafeReload(ctx, eng, candidate, TargetConfigPath); err != nil {
			log.Printf("[api] update subscriptions hot-reload error: %v", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to hot-reload updated subscriptions: " + err.Error(),
			})
		}
	}

	committed, err := s.state.Commit(candidate, false)
	if err != nil {
		log.Printf("[WARN] State commit warning: %v", err)
	}
	persistNodesCache(committed.Nodes)

	if s.rulesCron != nil {
		s.rulesCron.UpdateRulesets(committed.RuleSets)
		s.rulesCron.SetInterval(committed.RulesetUpdateInterval)
	}

	if s.adaptiveWorker != nil {
		s.adaptiveWorker.Trigger()
	}

	go func() {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer bgCancel()
		_, _ = s.clashRequest(bgCtx, http.MethodGet, "/proxies/auto/delay?url=http://cp.cloudflare.com/generate_204&timeout=3000", nil)
	}()

	return c.JSON(fiber.Map{
		"status":         "ok",
		"updated_subs":   updatedSubs,
		"total_nodes":    len(committed.Nodes),
		"total_rulesets": len(committed.RuleSets),
		"rulesets":       committed.RuleSets,
	})
}

func (s *Server) handleAddSource(c *fiber.Ctx) error {
	var req struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		UserAgent string `json:"user_agent"`
		HWID      string `json:"hwid"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "url cannot be empty"})
	}

	candidate := s.state.Clone()
	uci := config.NewUCIStorage()

	var subToAdd *config.SubscriptionConfig
	var manualNodeToAdd string

	switch req.Type {
	case "subscription":
		subCfg := config.SubscriptionConfig{
			URL:       req.URL,
			UserAgent: req.UserAgent,
			HWID:      req.HWID,
			Enabled:   true,
		}
		if subCfg.UserAgent == "" {
			subCfg.UserAgent = "Happ/4.1.3 (iPhone; iOS 17.5.1; Scale/3.00)"
		}

		newNodes, err := s.subWorker.FetchNodes(c.Context(), subCfg)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "failed to fetch subscription: " + err.Error()})
		}
		if len(newNodes) == 0 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "no valid nodes found in subscription"})
		}

		candidate.Subscriptions = append(candidate.Subscriptions, subCfg)
		existingTags := make(map[string]bool)
		for _, n := range candidate.Nodes {
			existingTags[n.Tag] = true
		}
		for _, n := range newNodes {
			if !existingTags[n.Tag] {
				candidate.Nodes = append(candidate.Nodes, n)
				existingTags[n.Tag] = true
			}
		}
		subToAdd = &subCfg

	case "node":
		node, err := uri.ParseNodeURI(req.URL, candidate.AutoHWID, candidate.CustomHWID)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid node uri: " + err.Error()})
		}

		candidate.Nodes = append(candidate.Nodes, node)
		candidate.ManualNodes = append(candidate.ManualNodes, req.URL)
		manualNodeToAdd = req.URL

	default:
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "type must be 'subscription' or 'node'"})
	}

	eng := s.getEngine()
	if err := engine.SafeReload(c.Context(), eng, candidate, TargetConfigPath); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "failed to safely reload engine with new source: " + err.Error(),
		})
	}

	if subToAdd != nil {
		_ = uci.AddSubscription(*subToAdd)
	}
	if manualNodeToAdd != "" {
		_ = uci.AddManualNode(manualNodeToAdd)
	}

	committed, err := s.state.Commit(candidate, false)
	if err != nil {
		log.Printf("[WARN] State commit warning: %v", err)
	}
	persistNodesCache(committed.Nodes)

	if s.adaptiveWorker != nil {
		s.adaptiveWorker.Trigger()
	}

	return c.JSON(fiber.Map{
		"status":      "ok",
		"total_nodes": len(committed.Nodes),
	})
}

func (s *Server) handleReloadConfig(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 15*time.Second)
	defer cancel()

	if err := exec.CommandContext(ctx, "uci", "commit", "cheburnet").Run(); err != nil {
		log.Printf("[WARN] uci commit returned error: %v", err)
	}

	if s.onAction != nil {
		if err := s.onAction("reload_config"); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to hot-reload configuration: " + err.Error(),
			})
		}
		cfg := s.state.Get()
		return c.JSON(fiber.Map{
			"status":  "ok",
			"message": "Configuration hot-reloaded without reboot",
			"nodes":   len(cfg.Nodes),
		})
	}

	uciStorage := config.NewUCIStorage()
	newCfg, err := uciStorage.Load()
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to read UCI: " + err.Error(),
		})
	}

	prevCfg := s.state.Get()
	candidate := s.state.Clone()
	*candidate = *newCfg

	var allNodes []*config.GenericNode
	for _, raw := range candidate.ManualNodes {
		if node, err := uri.ParseNodeURI(raw, candidate.AutoHWID, candidate.CustomHWID); err == nil {
			allNodes = append(allNodes, node)
		}
	}
	for _, sub := range candidate.Subscriptions {
		if sub.URL == "" || !sub.Enabled {
			continue
		}
		subNodes, err := s.subWorker.FetchNodes(ctx, sub)
		if err == nil {
			allNodes = append(allNodes, subNodes...)
		} else {
			prefix := fmt.Sprintf("[%s] ", strings.TrimSpace(sub.Name))
			for _, oldNode := range prevCfg.Nodes {
				if sub.Name != "" && strings.HasPrefix(oldNode.Tag, prefix) {
					allNodes = append(allNodes, oldNode)
				}
			}
		}
	}
	candidate.Nodes = allNodes

	eng := s.getEngine()
	if len(candidate.Nodes) > 0 {
		if err := engine.SafeReload(ctx, eng, candidate, TargetConfigPath); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "Failed to hot-reload engine: " + err.Error(),
			})
		}
	} else {
		_ = eng.Stop()
	}

	committed, err := s.state.Commit(candidate, false)
	if err != nil {
		log.Printf("[WARN] State commit warning: %v", err)
	}
	persistNodesCache(committed.Nodes)

	return c.JSON(fiber.Map{
		"status":  "ok",
		"message": "Configuration hot-reloaded without reboot",
		"nodes":   len(committed.Nodes),
	})
}

func (s *Server) handleCheckUpdates(c *fiber.Ctx) error {
	cfg := s.state.Get()
	rep, err := s.updater.CheckUpdates(c.Context(), cfg.AutoUpdate)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(rep)
}

func (s *Server) handlePerformUpdate(c *fiber.Ctx) error {
	var body struct {
		Target string `json:"target"`
	}
	if err := c.BodyParser(&body); err != nil || body.Target == "" {
		body.Target = "all"
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		if err := s.updater.PerformUpgrade(ctx, body.Target); err != nil {
			log.Printf("[ERROR] Upgrade failed: %v", err)
			return
		}

		switch body.Target {
		case "sing-box", "cores":
			log.Println("[INFO] Sing-box core upgraded. Restarting sing-box process without reboot...")
			eng := s.getEngine()
			if eng != nil {
				if err := eng.ValidateConfig(ctx, TargetConfigPath); err != nil {
					log.Printf("[ERROR] Upgraded sing-box failed config validation: %v", err)
					return
				}
				_ = eng.Stop()
				time.Sleep(100 * time.Millisecond)
				if err := eng.Start(context.Background(), TargetConfigPath); err != nil {
					log.Printf("[ERROR] Failed to start upgraded sing-box core: %v", err)
				} else {
					log.Println("[INFO] Upgraded sing-box core started successfully.")
				}
			}

		case "cheburnet", "all":
			log.Println("[INFO] Upgrade completed. Triggering seamless self-exec (SIGUSR2) without reboot...")
			time.Sleep(400 * time.Millisecond)
			if err := syscall.Kill(os.Getpid(), syscall.SIGUSR2); err != nil {
				log.Printf("[WARN] SIGUSR2 self-exec failed (%v), falling back to procd restart...", err)
				_ = service.RestartAsync()
			}
		}
	}()

	return c.JSON(fiber.Map{
		"status":  "in_progress",
		"message": "Seamless update process started in background (no reboot required)",
		"target":  body.Target,
	})
}

func (s *Server) handleProxyDelay(c *fiber.Ctx) error {
	rawName := c.Params("name")

	name, err := url.PathUnescape(rawName)
	if err != nil || name == "" {
		name = rawName
	}
	if unquoted, err := url.QueryUnescape(name); err == nil && unquoted != "" {
		name = unquoted
	}

	if s.adaptiveProber != nil {
		if m := s.adaptiveProber.GetNodeMetric(name); m != nil && m.RTT > 0 {
			d := int(m.RTT.Milliseconds())
			return c.JSON(DelayResult{
				Delay:  &d,
				Status: "ok",
			})
		}
	}

	cfg := s.state.Get()
	testURL := c.Query("url", "")
	if testURL == "" {
		testURL = cfg.URLTestURL
	}
	if testURL == "" {
		testURL = "http://cp.cloudflare.com/generate_204"
	}

	timeoutParam := c.Query("timeout", "4000")
	tVal, err := strconv.Atoi(timeoutParam)
	if err != nil || tVal < 1500 {
		timeoutParam = "4000"
		tVal = 4000
	}

	if strings.EqualFold(name, "auto") || strings.EqualFold(name, "proxy") {
		reqCtx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
		defer cancel()

		targetGroup := "auto"
		if strings.ToLower(strings.TrimSpace(cfg.ConfigType)) != "urltest" {
			targetGroup = config.MainSelectorTag
		}

		resp, err := s.clashRequest(reqCtx, http.MethodGet, "/proxies/"+targetGroup, nil)
		if err == nil && resp.StatusCode == http.StatusOK {
			var groupData struct {
				Now string `json:"now"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&groupData); err == nil && groupData.Now != "" {
				_ = resp.Body.Close()

				escapedTarget := url.PathEscape(groupData.Now)
				delayPath := fmt.Sprintf("/proxies/%s/delay?url=%s&timeout=%s", escapedTarget, url.QueryEscape(testURL), timeoutParam)

				dCtx, dCancel := context.WithTimeout(c.Context(), time.Duration(tVal+1500)*time.Millisecond)
				defer dCancel()

				if dResp, dErr := s.clashRequest(dCtx, http.MethodGet, delayPath, nil); dErr == nil {
					defer dResp.Body.Close()
					var res DelayResult
					if err := json.NewDecoder(dResp.Body).Decode(&res); err == nil {
						return c.JSON(res)
					}
				}
			} else {
				_ = resp.Body.Close()
			}
		}

		return c.JSON(DelayResult{
			Delay:  nil,
			Status: "unknown",
		})
	}

	escapedName := url.PathEscape(name)
	delayPath := fmt.Sprintf("/proxies/%s/delay?url=%s&timeout=%s", escapedName, url.QueryEscape(testURL), timeoutParam)

	reqCtx, cancel := context.WithTimeout(c.Context(), time.Duration(tVal+1500)*time.Millisecond)
	defer cancel()

	resp, err := s.clashRequest(reqCtx, http.MethodGet, delayPath, nil)
	if err != nil {
		return c.Status(fiber.StatusGatewayTimeout).JSON(DelayResult{
			Delay:   nil,
			Status:  "timeout",
			Message: "timeout",
		})
	}
	defer resp.Body.Close()

	var result DelayResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return c.Status(resp.StatusCode).SendString("error reading response")
	}

	return c.Status(resp.StatusCode).JSON(result)
}
