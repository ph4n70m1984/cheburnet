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

// normalizeGeositeTag преобразует имена категорий из UCI (russia_inside, google_ai)
// в формат, используемый в itdoginfo/allow-domains geosite.dat (russia-inside, google-ai)
func normalizeGeositeTag(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "geosite:")
	return strings.ReplaceAll(clean, "_", "-")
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

	var outbounds []map[string]interface{}
	var proxyTags []string

	groupRegexMap := make(map[string][]*regexp.Regexp)
	groupBindIface := make(map[string]string)

	for _, ng := range cfg.NodeGroups {
		if !ng.Enabled {
			continue
		}
		if ng.BindInterface != "" {
			groupBindIface[ng.Name] = strings.TrimSpace(ng.BindInterface)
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
		if node == nil {
			continue
		}
		if node.BindInterface == "" {
			for grpName, regs := range groupRegexMap {
				if iface, hasIface := groupBindIface[grpName]; hasIface && iface != "" {
					for _, re := range regs {
						if re.MatchString(node.Tag) {
							node.BindInterface = iface
							break
						}
					}
				}
			}
		}

		ob, err := b.buildNodeOutbound(node)
		if err != nil {
			log.Printf("[WARN] [xray-builder] Пропущен узел '%s': %v", node.Tag, err)
			continue
		}
		outbounds = append(outbounds, ob)
		proxyTags = append(proxyTags, node.Tag)
	}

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

	probeURL := cfg.URLTestURL
	if probeURL == "" {
		probeURL = "http://cp.cloudflare.com/generate_204"
	}
	probeInterval := cfg.URLTestInterval
	if probeInterval == "" {
		probeInterval = "3m"
	}

	var observatory map[string]interface{}
	if len(proxyTags) > 0 {
		observatory = map[string]interface{}{
			"subjectSelector":   proxyTags,
			"probeURL":          probeURL,
			"probeInterval":     probeInterval,
			"enableConcurrency": true,
		}
	}

	allTargetDomains := make(map[string]struct{})
	allTargetSubnets := make(map[string]struct{})
	hasDiscord := false
	hasTelegram := false

	for _, d := range cfg.CustomDomains {
		clean := strings.TrimSpace(d)
		if clean != "" {
			allTargetDomains[formatXrayDomain(clean)] = struct{}{}
		}
	}

	for _, s := range cfg.CustomSubnets {
		clean := strings.TrimSpace(s)
		if clean != "" {
			allTargetSubnets[clean] = struct{}{}
		}
	}

	// Нативные категории из кастомного itdoginfo/allow-domains geosite.dat
	for _, rs := range cfg.RuleSets {
		rawNorm := strings.ToLower(strings.TrimSpace(rs))
		if rawNorm == "" {
			continue
		}
		geoTag := normalizeGeositeTag(rawNorm)

		if geoTag == "discord" {
			hasDiscord = true
		}
		if geoTag == "telegram" {
			hasTelegram = true
		}

		allTargetDomains["geosite:"+geoTag] = struct{}{}

		if b.rulesLoader != nil {
			if subnets, err := b.rulesLoader.GetSubnets(rawNorm); err == nil {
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

	if len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"ip":          []string{"198.18.0.0/15"},
			"balancerTag": "auto-balancer",
		})
	}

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
			rule := map[string]interface{}{
				"type":   "field",
				"source": []string{cidr},
			}
			if cp.Outbound != "" && cp.Outbound != "auto" && cp.Outbound != "PROXY" {
				if _, isGrp := groupRegexMap[cp.Outbound]; isGrp {
					rule["balancerTag"] = cp.Outbound + "-balancer"
				} else {
					rule["outboundTag"] = cp.Outbound
				}
			} else {
				rule["balancerTag"] = "auto-balancer"
			}
			rules = append(rules, rule)
		}
	}

	for _, rp := range cfg.RoutePolicies {
		if !rp.Enabled {
			continue
		}

		applyTarget := func(rule map[string]interface{}) {
			if rp.Outbound == "direct-out" {
				rule["outboundTag"] = "direct-out"
			} else if rp.Outbound != "" && rp.Outbound != "auto" && rp.Outbound != "PROXY" {
				if _, isGrp := groupRegexMap[rp.Outbound]; isGrp {
					rule["balancerTag"] = rp.Outbound + "-balancer"
				} else {
					rule["outboundTag"] = rp.Outbound
				}
			} else {
				rule["balancerTag"] = "auto-balancer"
			}
		}

		rpDomMap := make(map[string]struct{})
		rpSubMap := make(map[string]struct{})

		for _, d := range rp.Domains {
			clean := strings.TrimSpace(d)
			if clean != "" {
				rpDomMap[formatXrayDomain(clean)] = struct{}{}
			}
		}
		for _, s := range rp.Subnets {
			clean := strings.TrimSpace(s)
			if clean != "" {
				rpSubMap[clean] = struct{}{}
			}
		}
		for _, rs := range rp.RuleSets {
			rawNorm := strings.ToLower(strings.TrimSpace(rs))
			if rawNorm == "" {
				continue
			}
			geoTag := normalizeGeositeTag(rawNorm)
			rpDomMap["geosite:"+geoTag] = struct{}{}

			if b.rulesLoader != nil {
				if subnets, err := b.rulesLoader.GetSubnets(rawNorm); err == nil {
					for _, sn := range subnets {
						rpSubMap[sn] = struct{}{}
					}
				}
			}
		}

		if len(rpDomMap) > 0 && len(proxyTags) > 0 {
			var rpDomains []string
			for d := range rpDomMap {
				rpDomains = append(rpDomains, d)
			}
			r := map[string]interface{}{
				"type":   "field",
				"domain": rpDomains,
			}
			applyTarget(r)
			rules = append(rules, r)
		}

		if len(rpSubMap) > 0 && len(proxyTags) > 0 {
			var rpSubnets []string
			for s := range rpSubMap {
				rpSubnets = append(rpSubnets, s)
			}
			r := map[string]interface{}{
				"type": "field",
				"ip":   rpSubnets,
			}
			applyTarget(r)
			rules = append(rules, r)
		}
	}

	if hasDiscord && len(proxyTags) > 0 {
		rules = append(rules, map[string]interface{}{
			"type":        "field",
			"network":     "udp",
			"port":        "443,50000-65535",
			"balancerTag": "auto-balancer",
		})
	}

	if len(cfg.CustomPorts) > 0 && len(proxyTags) > 0 {
		var portStrs []string
		for _, p := range cfg.CustomPorts {
			clean := strings.ReplaceAll(strings.TrimSpace(p), ":", "-")
			if clean != "" {
				portStrs = append(portStrs, clean)
			}
		}
		if len(portStrs) > 0 {
			rules = append(rules, map[string]interface{}{
				"type":        "field",
				"port":        strings.Join(portStrs, ","),
				"balancerTag": "auto-balancer",
			})
		}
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

	remoteServer := cfg.DNSServer
	if remoteServer == "" || remoteServer == "1.1.1.1" {
		remoteServer = "https://1.1.1.1/dns-query"
	} else if !strings.Contains(remoteServer, "://") && cfg.DNSProtocol == "doh" {
		remoteServer = "https://" + remoteServer + "/dns-query"
	}

	bootstrapServer := cfg.BootstrapDNS
	if bootstrapServer == "" {
		bootstrapServer = "77.88.8.8"
	}

	fakednsServerEntry := map[string]interface{}{
		"address": "fakedns",
	}
	if !isGlobal && len(domainList) > 0 {
		fakednsServerEntry["domains"] = domainList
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

func formatXrayDomain(raw string) string {
	clean := strings.TrimSpace(raw)
	if strings.HasPrefix(clean, "domain:") ||
		strings.HasPrefix(clean, "full:") ||
		strings.HasPrefix(clean, "regexp:") ||
		strings.HasPrefix(clean, "keyword:") ||
		strings.HasPrefix(clean, "geosite:") {
		return clean
	}
	clean = strings.TrimPrefix(clean, "*.")
	clean = strings.TrimPrefix(clean, ".")
	return "domain:" + clean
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

	sockopt := map[string]interface{}{
		"mark": network.EmergencyDirectMarkInt, // 0x00300000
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
		sni = addr
	}

	switch proto {
	case "vless":
		// Xray >= 26.x запрещает VLESS без TLS/Reality на публичных адресах
		if sec != "reality" && sec != "tls" {
			ip := net.ParseIP(addr)
			isPrivate := ip != nil && (ip.IsLoopback() || ip.IsPrivate())
			if !isPrivate {
				return nil, fmt.Errorf("vless without TLS or Reality on public address %s is prohibited", addr)
			}
		}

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

		switch netType {
		case "ws":
			streamSettings["wsSettings"] = map[string]interface{}{
				"path": node.Path,
				"headers": map[string]string{
					"Host": node.Host,
				},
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
		out["protocol"] = "vmess"
		out["settings"] = map[string]interface{}{
			"vnext": []map[string]interface{}{
				{
					"address": addr,
					"port":    node.Port,
					"users": []map[string]interface{}{
						{
							"id":       strings.TrimSpace(node.UUID),
							"security": firstNonEmptyStr(node.Method, "auto"),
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
				"path": node.Path,
				"headers": map[string]string{
					"Host": node.Host,
				},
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
			"address": addr,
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

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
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
