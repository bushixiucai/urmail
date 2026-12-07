package agentd

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/caddysite"
)

const (
	maxSiteLogReadBytes = 4 * 1024 * 1024 // 4 MiB
	defaultLogLimit     = 100
	maxLogLimit         = 1000
	caddyLogsDir        = "/var/log/urmail-caddy"
)

type siteLogEntry struct {
	Timestamp string  `json:"timestamp"`
	Status    int     `json:"status"`
	Method    string  `json:"method"`
	Host      string  `json:"host"`
	Path      string  `json:"path"`
	RemoteIP  string  `json:"remote_ip"`
	Size      int64   `json:"size"`
	Duration  float64 `json:"duration"`
	UserAgent string  `json:"user_agent,omitempty"`
	Message   string  `json:"message,omitempty"`
	RuleID    string  `json:"rule_id,omitempty"`
}

type logTopPath struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

type logTopIP struct {
	IP    string `json:"ip"`
	Count int    `json:"count"`
}

type siteLogSummary struct {
	TotalRequests int          `json:"total_requests"`
	Status2xx     int          `json:"status_2xx"`
	Status3xx     int          `json:"status_3xx"`
	Status4xx     int          `json:"status_4xx"`
	Status5xx     int          `json:"status_5xx"`
	WAFBlocked    int          `json:"waf_blocked"`
	TotalBytes    int64        `json:"total_bytes"`
	TopPaths      []logTopPath `json:"top_paths"`
	TopIPs        []logTopIP   `json:"top_ips"`
}

// detectCaddyCapabilities returns whether the running Caddy instance supports Coraza WAF and RateLimit.
func (m *ApplyManager) detectCaddyCapabilities() (corazaOK, rateLimitOK bool) {
	if caddyAdminAdaptURL == defaultCaddyAdaptURL {
		if _, err := os.Stat(caddyAdminSocketPath); err != nil {
			return false, false
		}
	}
	corazaOK = validateCaddyAdmin([]byte("{\n  order coraza_waf first\n}\n:0 {\n  coraza_waf\n}\n")) == nil
	rateLimitOK = validateCaddyAdmin([]byte(":0 {\n  rate_limit {\n    zone cap {\n      key {remote_host}\n      events 10\n      window 10s\n    }\n  }\n}\n")) == nil
	return corazaOK, rateLimitOK
}

// SiteLogsQuery reads and filters the tail (up to 4 MiB) of a site's Caddy access or WAF log.
func (m *ApplyManager) SiteLogsQuery(raw json.RawMessage) (string, string, error) {
	var p struct {
		SiteKey     string `json:"site_key"`
		LogType     string `json:"log_type"`
		StatusClass string `json:"status_class"`
		Q           string `json:"q"`
		Limit       int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if err := caddysite.ValidateSiteKey(p.SiteKey); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrRejected, err)
	}

	logType := strings.ToLower(strings.TrimSpace(p.LogType))
	if logType == "" {
		logType = "access"
	}
	var fileName string
	switch logType {
	case "access":
		fileName = fmt.Sprintf("site-%s.log", p.SiteKey)
	case "waf":
		fileName = fmt.Sprintf("waf-%s.log", p.SiteKey)
	default:
		return "", "", fmt.Errorf("%w: invalid log_type %q", ErrRejected, p.LogType)
	}

	statusClass := strings.ToLower(strings.TrimSpace(p.StatusClass))
	switch statusClass {
	case "", "2xx", "3xx", "4xx", "5xx":
	default:
		return "", "", fmt.Errorf("%w: invalid status_class %q", ErrRejected, p.StatusClass)
	}

	limit := p.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}
	if limit > maxLogLimit {
		limit = maxLogLimit
	}

	logPath := filepath.Join(m.target(caddyLogsDir), fileName)
	f, err := os.Open(logPath) // #nosec G304 -- logPath constructed from validated site_key.
	if err != nil {
		if os.IsNotExist(err) {
			out, _ := json.Marshal(map[string]any{
				"log_file_present": false,
				"entries":          []siteLogEntry{},
				"summary": siteLogSummary{
					TopPaths: []logTopPath{},
					TopIPs:   []logTopIP{},
				},
			})
			return string(out), "", nil
		}
		return "", "", err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", "", err
	}

	truncated := false
	if info.Size() > maxSiteLogReadBytes {
		if _, err := f.Seek(-maxSiteLogReadBytes, io.SeekEnd); err != nil {
			return "", "", err
		}
		truncated = true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSiteLogReadBytes))
	if err != nil {
		return "", "", err
	}

	text := string(data)
	if truncated {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		} else {
			text = ""
		}
	}

	qLower := strings.ToLower(strings.TrimSpace(p.Q))
	summary := siteLogSummary{
		TopPaths: []logTopPath{},
		TopIPs:   []logTopIP{},
	}
	pathCounts := make(map[string]int)
	ipCounts := make(map[string]int)
	matched := make([]siteLogEntry, 0)

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		entry, ok := parseCaddyLogLine(line)
		if !ok {
			continue
		}

		summary.TotalRequests++
		summary.TotalBytes += entry.Size
		switch {
		case entry.Status >= 200 && entry.Status < 300:
			summary.Status2xx++
		case entry.Status >= 300 && entry.Status < 400:
			summary.Status3xx++
		case entry.Status >= 400 && entry.Status < 500:
			summary.Status4xx++
		case entry.Status >= 500 && entry.Status < 600:
			summary.Status5xx++
		}
		if logType == "waf" || entry.RuleID != "" || (entry.Status == 403 && strings.Contains(strings.ToLower(entry.Message), "waf")) {
			summary.WAFBlocked++
		}
		if entry.Path != "" {
			pathCounts[entry.Path]++
		}
		if entry.RemoteIP != "" {
			ipCounts[entry.RemoteIP]++
		}

		if statusClass != "" && !matchesStatusClass(entry.Status, statusClass) {
			continue
		}
		if qLower != "" && !strings.Contains(strings.ToLower(line), qLower) {
			continue
		}
		matched = append(matched, entry)
	}

	summary.TopPaths = topNPaths(pathCounts, 10)
	summary.TopIPs = topNIPs(ipCounts, 10)

	// Reverse matched entries so newest-first, then cap to limit.
	for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
		matched[i], matched[j] = matched[j], matched[i]
	}
	if len(matched) > limit {
		matched = matched[:limit]
	}

	out, _ := json.Marshal(map[string]any{
		"log_file_present": true,
		"entries":          matched,
		"summary":          summary,
	})
	return string(out), "", nil
}

func parseCaddyLogLine(line string) (siteLogEntry, bool) {
	var raw struct {
		TS       any     `json:"ts"`
		Status   int     `json:"status"`
		Size     int64   `json:"size"`
		Duration float64 `json:"duration"`
		Msg      string  `json:"msg"`
		RuleID   string  `json:"rule_id"`
		Request  *struct {
			RemoteIP string              `json:"remote_ip"`
			ClientIP string              `json:"client_ip"`
			Method   string              `json:"method"`
			URI      string              `json:"uri"`
			Host     string              `json:"host"`
			Headers  map[string][]string `json:"headers"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return siteLogEntry{}, false
	}
	entry := siteLogEntry{
		Timestamp: formatLogTimestamp(raw.TS),
		Status:    raw.Status,
		Size:      raw.Size,
		Duration:  raw.Duration,
		Message:   raw.Msg,
		RuleID:    raw.RuleID,
	}
	if raw.Request != nil {
		entry.Method = raw.Request.Method
		entry.Host = raw.Request.Host
		entry.Path = raw.Request.URI
		entry.RemoteIP = raw.Request.ClientIP
		if entry.RemoteIP == "" {
			entry.RemoteIP = raw.Request.RemoteIP
		}
		if ua := raw.Request.Headers["User-Agent"]; len(ua) > 0 {
			entry.UserAgent = ua[0]
		}
	}
	return entry, true
}

func formatLogTimestamp(v any) string {
	switch t := v.(type) {
	case float64:
		sec := int64(t)
		nsec := int64((t - float64(sec)) * 1e9)
		return time.Unix(sec, nsec).UTC().Format(time.RFC3339)
	case string:
		return t
	default:
		return ""
	}
}

func matchesStatusClass(status int, class string) bool {
	switch class {
	case "2xx":
		return status >= 200 && status < 300
	case "3xx":
		return status >= 300 && status < 400
	case "4xx":
		return status >= 400 && status < 500
	case "5xx":
		return status >= 500 && status < 600
	default:
		return true
	}
}

func topNPaths(counts map[string]int, limit int) []logTopPath {
	out := make([]logTopPath, 0, len(counts))
	for p, c := range counts {
		out = append(out, logTopPath{Path: p, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func topNIPs(counts map[string]int, limit int) []logTopIP {
	out := make([]logTopIP, 0, len(counts))
	for ip, c := range counts {
		out = append(out, logTopIP{IP: ip, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].IP < out[j].IP
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type listeningPort struct {
	Port         int    `json:"port"`
	Address      string `json:"address"`
	Protocol     string `json:"protocol"`
	SuggestedURL string `json:"suggested_url"`
}

// SystemListeningPorts parses /proc/net/tcp and /proc/net/tcp6 to discover local
// TCP listening ports, excluding urMail internal and reserved HTTP/HTTPS ports.
func (m *ApplyManager) SystemListeningPorts(_ json.RawMessage) (string, string, error) {
	tcpData, _ := os.ReadFile("/proc/net/tcp")
	tcp6Data, _ := os.ReadFile("/proc/net/tcp6")
	ports := parseProcNetTCP(tcpData, tcp6Data)
	out, _ := json.Marshal(map[string]any{"ports": ports})
	return string(out), "", nil
}

func parseProcNetTCP(tcpData, tcp6Data []byte) []listeningPort {
	byPort := make(map[int]listeningPort)
	parseTable := func(data []byte, proto string, ipv6 bool) {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[3] != "0A" {
				continue
			}
			addr, port, ok := parseProcNetAddr(fields[1], ipv6)
			if !ok || port <= 0 {
				continue
			}
			portStr := strconv.Itoa(port)
			if portStr == "80" || portStr == "443" {
				continue
			}
			if _, blocked := caddysite.BlockedLoopbackPorts[portStr]; blocked {
				continue
			}
			if _, exists := byPort[port]; !exists {
				byPort[port] = listeningPort{
					Port:         port,
					Address:      addr,
					Protocol:     proto,
					SuggestedURL: fmt.Sprintf("http://127.0.0.1:%d", port),
				}
			}
		}
	}
	parseTable(tcpData, "tcp", false)
	parseTable(tcp6Data, "tcp6", true)

	ports := make([]listeningPort, 0, len(byPort))
	for _, p := range byPort {
		ports = append(ports, p)
	}
	sort.Slice(ports, func(i, j int) bool {
		return ports[i].Port < ports[j].Port
	})
	return ports
}

func parseProcNetAddr(raw string, ipv6 bool) (string, int, bool) {
	parts := strings.SplitN(raw, ":", 2)
	if len(parts) != 2 {
		return "", 0, false
	}
	portVal, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return "", 0, false
	}
	ipHex := parts[0]
	if !ipv6 {
		if len(ipHex) != 8 {
			return "", 0, false
		}
		rawBytes, err := hex.DecodeString(ipHex)
		if err != nil || len(rawBytes) != 4 {
			return "", 0, false
		}
		v := binary.BigEndian.Uint32(rawBytes)
		ip := net.IPv4(byte(v&0xff), byte((v>>8)&0xff), byte((v>>16)&0xff), byte((v>>24)&0xff))
		return ip.String(), int(portVal), true
	}
	if len(ipHex) != 32 {
		return "", 0, false
	}
	rawBytes, err := hex.DecodeString(ipHex)
	if err != nil || len(rawBytes) != 16 {
		return "", 0, false
	}
	ipBytes := make([]byte, 16)
	for i := 0; i < 4; i++ {
		off := i * 4
		ipBytes[off+0] = rawBytes[off+3]
		ipBytes[off+1] = rawBytes[off+2]
		ipBytes[off+2] = rawBytes[off+1]
		ipBytes[off+3] = rawBytes[off+0]
	}
	return net.IP(ipBytes).String(), int(portVal), true
}
