package xray

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"cheburnet/internal/config"
	"cheburnet/internal/network"
)

type Builder struct {
	rulesLoader *network.CompressedRulesetLoader
}

func NewBuilder() *Builder {
	return &Builder{
		rulesLoader: network.NewCompressedRulesetLoader(),
	}
}

func (b *Builder) Build(cfg *config.CheburConfig, outputPath string) error {
	tproxyPort := cfg.TProxyPort
	if tproxyPort <= 0 {
		tproxyPort = 1602
	}

	dnsPort := cfg.DNSPort
	if dnsPort <= 0 {
		dnsPort = 1053
	}

	mixedPort := cfg.MixedPort
	if mixedPort <= 0 {
		mixedPort = 2080
	}

	isGlobal := cfg.RoutingMode == "global"

	// 1. Inbounds: Dokodemo-door (TProxy) + DNS-in (Dnsmasq) + SOCKS
	inbounds := []map[string]interface{}{
		{
			"tag":      "tproxy-in",
			"listen":   "0.0.0.0",
			"port":     tproxyPort,
			"protocol": "dokodemo-door",
			"settings": map[string]interface{}{
				"network":        "tcp,udp",
				"followRedirect": true,
			},
			"streamSettings": map[string]interface{}{
				"sockopt": map[string]interface{}{
					"tproxy": "tproxy",
					"mark":   network.SelfMarkInt, // 0x00200000
				},
			},
			"sniffing": map[string]interface{}{
				"enabled":      true,
				"destOverride": []string{"http", "tls", "fakedns"},
				"metadataOnly": false,
			},
		},
		{
			"tag":      "dns-in",
			"listen":   "127.0.0.42",
			"port":     dnsPort,
			"protocol": "dokodemo-door",
			"settings": map[string]interface{}{
				"network": "tcp,udp",
				"address": "127.0.0.1",
				"port":    53,
			},
		},
		{
			"tag":      "socks-in",
			"listen":   "127.0.0.1",
			"port":     mixedPort,
			"protocol": "socks",
			"settings": map[string]interface{}{
				"udp":  true,
				"auth": "noauth",
			},
		},
	}

	// 2. Outbounds: Сборка прокси-нод
	var outbounds []map[string]interface{}
	var proxyTags []string

	groupRegexMap := make(map[string][]*regexp.Regexp)
	for _, ng := range cfg.NodeGroups {
		if !ng.Enabled {
			continue
		}
		var regs []*regexp.Regexp
		for _, rStr := range ng.Regex {
			if rStr != "" {
				if re, err := regexp.Compile("(?i)" + rStr); err == nil {
					regs = append(regs, re)
				}
			}
		}
		if len(regs) > 0 {
			groupRegexMap[ng.Name] = regs
		}
	}

	for _, node := range cfg.Nodes {
		ob, err := b.buildNodeOutbound(node)
		if err != nil {
			log.Printf("[WARN] [xray-builder] Пропущен узел '%s': %v", node.Tag, err)
			continue
		}
		outbounds = append(outbounds, ob)
		proxyTags = append(proxyTags, node.Tag)
	}

	// Системные терминальные шлюзы
	outbounds = append(outbounds,
		map[string]interface{}{
			"tag":      "direct-out",
			"protocol": "freedom",
			"settings": map[string]interface{}{
				"domainStrategy": "UseIP",
			},
			"streamSettings": map[string]interface{}{
				"sockopt": map[string]interface{}{
					"mark": network.EmergencyDirectMarkInt, // 0x00300000
				},
			},
		},
		map[string]interface{}{
			"tag":      "block-out",
			"protocol": "blackhole",
			"settings": map[string]interface{}{
				"response": map[string]interface{}{
					"type": "none",
				},
			},
		},
		map[string]interface{}{
			"tag":      "dns-out",
			"protocol": "dns",
			"settings": map[string]interface{}{
				"network": "tcp,udp",
			},
		},
	)

	// 3. Балансировщики и Observatory
	var balancers []map[string]interface{}
	if len(proxyTags) > 0 {
		balancers = append(balancers, map[string]interface{}{
			"tag":      "auto-balancer",
			"selector": proxyTags,
			"strategy": map[string]interface{}{
				"type": "leastPing",
			},
		})

		for grpName, regs := range groupRegexMap {
			var matched []string
			for _, tag := range proxyTags {
				for _, re := range regs {
					if re.MatchString(tag) {
						matched = append(matched, tag)
						break
					}
				}
			}
			if len(matched) > 0 {
				balancers = append(balancers, map[string]interface{}{
					"tag":      grpName + "-balancer",
					"selector": matched,
					"strategy": map[string]interface{}{
						"type": "leastPing",
					},
				})
			}
		}
	}

	var observatory map[string]interface{}
	if len(proxyTags) > 0 {
		observatory = map[string]interface{}{
			"subjectSelector":   proxyTags,
			"probeURL":          "http://cp.cloudflare.com/generate_204",
			"probeInterval":     "3m",
			"enableConcurrency": true,
		}
	}

	// 4. Сбор всех доменов и подсетей правил
	allTargetDomains := make(map[string]struct{})
	allTargetSubnets := make(map[string]struct{})
	hasDiscord := false
	hasTelegram := false

	for _, d := range cfg.CustomDomains {
		clean := strings.TrimSpace(d)
		if clean != "" {
			allTargetDomains["domain:"+clean] = struct{}{}
		}
	}

	for _, s := range cfg.CustomSubnets {
		clean := strings.TrimSpace(s)
		if clean != "" {
			allTargetSubnets[clean] = struct{}{}
		}
	}

	// Обработка наборов правил (RuleSets)
	for _, rs := range cfg.RuleSets {
		norm := strings.ToLower(strings.TrimSpace(rs))
		if norm == "" {
			continue
		}
		if norm == "discord" {
			hasDiscord = true
		}
		if norm == "telegram" {
			hasTelegram = true
		}
		// Трансляция системных наборов в geosite
		allTargetDomains["geosite:"+norm] = struct{}{}

		// Загрузка CIDR подсетей из rulesLoader
		if b.rulesLoader != nil {
			if subnets, err := b.rulesLoader.GetSubnets(norm); err == nil {
				for _, sn := range subnets {
					allTargetSubnets[sn] = struct{}{}
				}
			}
		}
	}

	if hasTelegram {
		for _, sn := range []string{"91.108.4.0/22", "91.108.8.0/22", "91.108.12.0/22", "91.108.16.0/22", "91.108.56.0/22", "149.154.160.0/20", "149.154.164.0/22", "149.154.168.0/22", "149.154.172.0/22"} {
			allTargetSubnets[sn] = struct{}{}
		}
	}

	var domainList []string
	for d := range allTargetDomains {
		domainList = append(domainList, d)
	}

	var subnetList []string
	for s := range allTargetSubnets {
		subnetList = append(subnetList, s)
	}

	// 5. Правила маршрутизации (Routing)
	rules := []map[string]interface{}{
		{
			"type":        "field",
			"inboundTag":  []string{"dns-in"},
			"outboundTag": "dns-out",
		},
		{
			"type":        "field",
			"inboundTag":  []string{"tproxy-in"},
			"port":        "53",
			"outboundTag": "dns-out",
		},
	}

	// Всегда направляем Fake-IP в активный балансировщик
	if len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"ip":          []string{"198.18.0.0/15"},
			"balancerTag": "auto-balancer",
		})
	}

	// Клиентские политики (ClientPolicies)
	leasesMap := loadDHCPLeasesMap()
	for _, cp := range cfg.ClientPolicies {
		if !cp.Enabled || cp.Target == "" {
			continue
		}
		cidr := resolveTargetToCIDRWithLeases(cp.Target, leasesMap)
		if cidr == "" {
			continue
		}
		if cp.Mode == config.ClientModeDirect {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"source":      []string{cidr},
				"outboundTag": "direct-out",
			})
		} else if cp.Mode == config.ClientModeFullProxy && len(proxyTags) > 0 {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"source":      []string{cidr},
				"balancerTag": "auto-balancer",
			})
		}
	}

	// Доменные политики (RoutePolicies)
	for _, rp := range cfg.RoutePolicies {
		if !rp.Enabled {
			continue
		}
		balancerTag := "auto-balancer"
		if rp.Outbound != "" && rp.Outbound != "auto" && rp.Outbound != "PROXY" {
			balancerTag = rp.Outbound + "-balancer"
		}

		var rpDomains []string
		for _, d := range rp.Domains {
			clean := strings.TrimSpace(d)
			if clean != "" {
				rpDomains = append(rpDomains, "domain:"+clean)
			}
		}
		for _, rs := range rp.RuleSets {
			clean := strings.ToLower(strings.TrimSpace(rs))
			if clean != "" {
				rpDomains = append(rpDomains, "geosite:"+clean)
			}
		}
		if len(rpDomains) > 0 && len(proxyTags) > 0 {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"domain":      rpDomains,
				"balancerTag": balancerTag,
			})
		}

		var rpSubnets []string
		for _, s := range rp.Subnets {
			clean := strings.TrimSpace(s)
			if clean != "" {
				rpSubnets = append(rpSubnets, clean)
			}
		}
		if len(rpSubnets) > 0 && len(proxyTags) > 0 {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"ip":          rpSubnets,
				"balancerTag": balancerTag,
			})
		}
	}

	// Discord Voice (UDP 443, 50000:65535)
	if hasDiscord && len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"network":     "udp",
			"port":        "443,50000-65535",
			"balancerTag": "auto-balancer",
		})
	}

	// Кастомные порты
	if len(cfg.CustomPorts) > 0 && len(proxyTags) > 0 {
		var portStrs []string
		for _, p := range cfg.CustomPorts {
			portStrs = append(portStrs, fmt.Sprintf("%d", p))
		}
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"port":        strings.Join(portStrs, ","),
			"balancerTag": "auto-balancer",
		})
	}

	if len(domainList) > 0 && len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"domain":      domainList,
			"balancerTag": "auto-balancer",
		})
	}

	if len(subnetList) > 0 && len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"ip":          subnetList,
			"balancerTag": "auto-balancer",
		})
	}

	// Финальное правило
	if isGlobal && len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"network":     "tcp,udp",
			"balancerTag": "auto-balancer",
		})
	} else {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"network":     "tcp,udp",
			"outboundTag": "direct-out",
		})
	}

	// 6. DNS и FakeDNS
	remoteServer := cfg.DNSServer
	if remoteServer == "" {
		remoteServer = "https://1.1.1.1/dns-query"
	}
	bootstrapServer := cfg.BootstrapDNS
	if bootstrapServer == "" {
		bootstrapServer = "77.88.8.8"
	}

	var fakednsDomains []string
	if isGlobal {
		fakednsDomains = nil // Все домены направляются в FakeDNS
	} else {
		fakednsDomains = domainList
	}

	fakednsServerEntry := map[string]interface{}{
		"address": "fakedns",
	}
	if len(fakednsDomains) > 0 {
		fakednsServerEntry["domains"] = fakednsDomains
	}

	dnsServers := []interface{}{
		fakednsServerEntry,
		remoteServer,
		bootstrapServer,
	}

	xrayConfig := map[string]interface{}{
		"log": map[string]interface{}{
			"loglevel": "warning",
		},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"routing": map[string]interface{}{
			"domainStrategy": "AsIs",
			"rules":          rules,
			"balancers":      balancers,
		},
		"fakedns": []map[string]interface{}{
			{
				"ipPool":   "198.18.0.0/15",
				"poolSize": 65535,
			},
		},
		"dns": map[string]interface{}{
			"servers":       dnsServers,
			"queryStrategy": "UseIPv4",
		},
	}

	if observatory != nil {
		xrayConfig["observatory"] = observatory
	}

	data, err := json.MarshalIndent(xrayConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal xray config: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}

	tmpPath := outputPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, outputPath)
}

func (b *Builder) buildNodeOutbound(node *config.GenericNode) (map[string]interface{}, error) {
	if node == nil {
		return nil, fmt.Errorf("node is nil")
	}

	tag := strings.TrimSpace(node.Tag)
	addr := strings.TrimSpace(node.Address)
	if tag == "" || addr == "" || node.Port <= 0 {
		return nil, fmt.Errorf("invalid node: tag=%s, addr=%s, port=%d", tag, addr, node.Port)
	}

	proto := strings.ToLower(strings.TrimSpace(node.Protocol))
	out := map[string]interface{}{
		"tag": tag,
	}

	streamSettings := map[string]interface{}{
		"sockopt": map[string]interface{}{
			"mark": network.EmergencyDirectMarkInt, // 0x00300000
		},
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
		sni = addr
	}

	switch proto {
	case "vless":
		out["protocol"] = "vless"
		out["settings"] = map[string]interface{}{
			"vnext": []map[string]interface{}{
				{
					"address": addr,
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

		if netType == "ws" {
			streamSettings["wsSettings"] = map[string]interface{}{
				"path": node.Path,
				"headers": map[string]string{
					"Host": node.Host,
				},
			}
		} else if netType == "grpc" {
			streamSettings["grpcSettings"] = map[string]interface{}{
				"serviceName": node.Path,
				"multiMode":   true,
			}
		}

	case "hysteria2", "hy2", "hysteria":
		password := node.Password
		if password == "" {
			password = node.UUID
		}

		// Спецификация Project X: protocol="hysteria"[cite: 2]
		out["protocol"] = "hysteria"
		out["settings"] = map[string]interface{}{
			"version": 2,
			"address": addr,
			"port":    node.Port,
		}

		// Спецификация Project X: network="hysteria" + hysteriaSettings[cite: 1, 2]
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
					"address":  addr,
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
					"address":  addr,
					"port":     node.Port,
					"method":   strings.TrimSpace(node.Method),
					"password": strings.TrimSpace(node.Password),
				},
			},
		}

	default:
		return nil, fmt.Errorf("неподдерживаемый протокол: %s", proto)
	}

	out["streamSettings"] = streamSettings
	return out, nil
}

func loadDHCPLeasesMap() map[string]string {
	leases := make(map[string]string)
	data, err := os.ReadFile("/tmp/dhcp.leases")
	if err != nil {
		return leases
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.Fields(line)
		if len(parts) >= 4 {
			mac := strings.ToLower(parts[1])
			ip := parts[2]
			hostname := strings.ToLower(parts[3])
			leases[mac] = ip
			leases[hostname] = ip
		}
	}
	return leases
}

func resolveTargetToCIDRWithLeases(target string, leases map[string]string) string {
	target = strings.TrimSpace(target)
	if net.ParseIP(target) != nil {
		return target + "/32"
	}
	if _, _, err := net.ParseCIDR(target); err == nil {
		return target
	}
	if ip, ok := leases[strings.ToLower(target)]; ok {
		return ip + "/32"
	}
	return ""
}
