package singbox

import (
	"bufio"
	"net"
	"os"
	"strconv"
	"strings"
)

func cleanTokens(raw []string) []string {
	var res []string
	seen := make(map[string]struct{})
	for _, entry := range raw {
		for _, tok := range strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
		}) {
			t := strings.TrimSpace(tok)
			if t != "" {
				if _, ok := seen[t]; !ok {
					seen[t] = struct{}{}
					res = append(res, t)
				}
			}
		}
	}
	return res
}

func loadDHCPLeasesMap() map[string]string {
	leases := make(map[string]string)
	f, err := os.Open("/tmp/dhcp.leases")
	if err != nil {
		return leases
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 3 {
			leases[strings.ToLower(fields[1])] = fields[2]
		}
	}
	return leases
}

func resolveTargetToCIDRWithLeases(target string, leases map[string]string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	if strings.Contains(t, ":") && !strings.Contains(t, ".") {
		if ip, ok := leases[strings.ToLower(t)]; ok {
			t = ip
		} else {
			return ""
		}
	}
	if strings.Contains(t, "/") {
		if _, _, err := net.ParseCIDR(t); err == nil {
			return t
		}
		return ""
	}
	if ip := net.ParseIP(t); ip != nil {
		if ip.To4() != nil {
			return t + "/32"
		}
		return t + "/128"
	}
	return ""
}

func parsePortsAndRanges(raw []string) ([]uint16, []string) {
	var single []uint16
	var ranges []string

	for _, tok := range cleanTokens(raw) {
		if strings.Contains(tok, ":") || strings.Contains(tok, "-") {
			norm := strings.ReplaceAll(tok, "-", ":")
			parts := strings.Split(norm, ":")
			if len(parts) == 2 {
				p1, e1 := strconv.Atoi(parts[0])
				p2, e2 := strconv.Atoi(parts[1])
				if e1 == nil && e2 == nil && p1 > 0 && p2 >= p1 && p2 <= 65535 {
					ranges = append(ranges, strconv.Itoa(p1)+":"+strconv.Itoa(p2))
				}
			}
			continue
		}
		if p, err := strconv.Atoi(tok); err == nil && p > 0 && p <= 65535 {
			single = append(single, uint16(p))
		}
	}
	return single, ranges
}
