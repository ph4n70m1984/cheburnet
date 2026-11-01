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

	// 1. Входящие соединения (Inbounds): TProxy + DNS + SOCKS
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

	// 2. Исходящие соединения (Outbounds)
	var outbounds []map[string]interface{}
	var allNodeTags []string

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
		allNodeTags = append(allNodeTags, node.Tag)
	}

	// Терминальные исходящие подключения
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

	// 3. Балансировщики
	var balancers []map[string]interface{}
	balancers = append(balancers, map[string]interface{}{
		"tag":      "auto-balancer",
		"selector": allNodeTags,
		"strategy": map[string]interface{}{
			"type": "leastPing",
		},
	})

	for grpName, regs := range groupRegexMap {
		var matched []string
		for _, tag := range allNodeTags {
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

	observatory := map[string]interface{}{
		"subjectSelector":   allNodeTags,
		"probeURL":          "http://cp.cloudflare.com/generate_204",
		"probeInterval":     "3m",
		"enableConcurrency": true,
	}

	// 4. Правила маршрутизации (Routing)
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
		{
			"type":        "field",
			"ip":          []string{"198.18.0.0/15"},
			"balancerTag": "auto-balancer",
		},
	}

	// Клиентские политики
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
		} else if cp.Mode == config.ClientModeFullProxy {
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

		var domains []string
		for _, d := range rp.Domains {
			clean := strings.TrimSpace(d)
			if clean != "" {
				domains = append(domains, "domain:"+clean)
			}
		}
		if len(domains) > 0 {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"domain":      domains,
				"balancerTag": balancerTag,
			})
		}

		var subnets []string
		for _, s := range rp.Subnets {
			clean := strings.TrimSpace(s)
			if clean != "" {
				subnets = append(subnets, clean)
			}
		}
		if len(subnets) > 0 {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"ip":          subnets,
				"balancerTag": balancerTag,
			})
		}
	}

	var customDomains []string
	for _, d := range cfg.CustomDomains {
		clean := strings.TrimSpace(d)
		if clean != "" {
			customDomains = append(customDomains, "domain:"+clean)
		}
	}
	if len(customDomains) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"domain":      customDomains,
			"balancerTag": "auto-balancer",
		})
	}

	var customSubnets []string
	for _, s := range cfg.CustomSubnets {
		clean := strings.TrimSpace(s)
		if clean != "" {
			customSubnets = append(customSubnets, clean)
		}
	}
	if len(customSubnets) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"ip":          customSubnets,
			"balancerTag": "auto-balancer",
		})
	}

	finalTag := "direct-out"
	if isGlobal {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"network":     "tcp,udp",
			"balancerTag": "auto-balancer",
		})
	} else {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"network":     "tcp,udp",
			"outboundTag": finalTag,
		})
	}

	// 5. Конфигурация DNS
	remoteServer := cfg.DNSServer
	if remoteServer == "" {
		remoteServer = "https://1.1.1.1/dns-query"
	}
	bootstrapServer := cfg.BootstrapDNS
	if bootstrapServer == "" {
		bootstrapServer = "77.88.8.8"
	}

	dnsServers := []interface{}{
		map[string]interface{}{
			"address": remoteServer,
			"domains": customDomains,
		},
		map[string]interface{}{
			"address": "fakedns",
			"domains": customDomains,
		},
		bootstrapServer,
	}

	xrayConfig := map[string]interface{}{
		"log": map[string]interface{}{
			"loglevel": "warning",
		},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"routing": map[string]interface{}{
			"domainStrategy": "IPIfNonMatch",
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
		"observatory": observatory,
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
		"tag":      tag,
		"protocol": proto,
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

	switch proto {
	case "vless":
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
				"serverName":  strings.TrimSpace(node.SNI),
				"publicKey":   strings.TrimSpace(node.PublicKey),
				"shortId":     strings.TrimSpace(node.ShortID),
				"fingerprint": strings.TrimSpace(node.Fingerprint),
			}
		} else if sec == "tls" {
			streamSettings["security"] = "tls"
			streamSettings["tlsSettings"] = map[string]interface{}{
				"serverName":    strings.TrimSpace(node.SNI),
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
		out["protocol"] = "hysteria"
		password := node.Password
		if password == "" {
			password = node.UUID
		}

		out["settings"] = map[string]interface{}{
			"version": 2,
			"auth":    strings.TrimSpace(password),
		}

		streamSettings["network"] = "quic"
		streamSettings["security"] = "tls"
		streamSettings["tlsSettings"] = map[string]interface{}{
			"serverName":    strings.TrimSpace(node.SNI),
			"allowInsecure": node.Insecure,
		}

		hysteriaMap := map[string]interface{}{
			"version": 2,
			"auth":    strings.TrimSpace(password),
		}
		if node.ObfsType != "" && node.ObfsPassword != "" {
			hysteriaMap["obfuscation"] = map[string]interface{}{
				"type":     node.ObfsType,
				"password": node.ObfsPassword,
			}
		}
		if node.PortRange != "" {
			hysteriaMap["udphop"] = node.PortRange
		}
		streamSettings["hysteriaSettings"] = hysteriaMap

	case "trojan":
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
			"serverName":    strings.TrimSpace(node.SNI),
			"allowInsecure": node.Insecure,
		}

	case "shadowsocks", "ss":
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
		return nil, fmt.Errorf("unsupported protocol: %s", proto)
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
