package composev2

// Compose configuration scan (wiring item 7, gap §1 line 6): default-deny
// static scan of a compose YAML subset. R4.1: refuses docker.sock mounts
// anywhere; R1.4: writer services must carry restart "no". This is a
// BOUNDED line-level scanner, not a YAML parser: it verifies exactly the
// safety properties below and fails closed on anything it cannot
// confidently classify (tabs, unclassifiable service blocks, missing
// restart on writers, unparseable structure). Full renderer validation
// (`docker compose config`) stays at the authorized on-site window ([L]).
//
// Default-fail-closed: no violations → pass; ANY structural uncertainty →
// error (treated as refusal, never as pass).

import (
	"fmt"
	"strings"
)

// ComposeScanViolation is one fail-closed finding.
type ComposeScanViolation struct {
	Service string // "" = global
	Kind    string // "socket" | "restart" | "missing-restart"
	Detail  string
}

// ComposeScanResult is the scan outcome.
type ComposeScanResult struct {
	Violations []ComposeScanViolation
	Services   []string
}

// OK reports whether the scan passed (no violations, no error).
func (r ComposeScanResult) OK() bool { return len(r.Violations) == 0 }

// ScanComposeConfigForWriters scans compose file bytes. writers lists the
// services that MUST carry an explicit `restart: "no"`. Structural
// uncertainty returns an error; policy violations return a result with
// violations (callers must treat non-OK as refusal).
func ScanComposeConfigForWriters(data []byte, writers []string) (ComposeScanResult, error) {
	var res ComposeScanResult
	writerSet := map[string]bool{}
	for _, w := range writers {
		writerSet[strings.TrimSpace(w)] = true
	}
	text := string(data)
	lines := strings.Split(text, "\n")
	inServices := false
	currentService := ""
	restartSeen := map[string]bool{}

	for rawLineNo, raw := range lines {
		lineNo := rawLineNo + 1
		// Tabs are never legal YAML indentation here → structural error.
		if strings.Contains(raw, "\t") {
			return res, fmt.Errorf("config scan line %d: tab in indentation (fail-closed)", lineNo)
		}
		// Skip full-line comments and blank lines.
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Strip trailing comments conservatively: only when preceded by a
		// space (values with # inside words stay intact and get scanned).
		content := raw
		if idx := strings.Index(raw, " #"); idx >= 0 {
			content = raw[:idx]
		}
		indent := len(content) - len(strings.TrimLeft(content, " "))
		body := strings.TrimSpace(content)

		// GLOBAL default-deny: any non-comment occurrence of docker.sock,
		// inline comments included (conservative — such notes must not
		// survive review of an isolated project file).
		if strings.Contains(trimmed, "docker.sock") {
			res.Violations = append(res.Violations, ComposeScanViolation{
				Service: currentService,
				Kind:    "socket",
				Detail:  fmt.Sprintf("line %d: docker.sock reference (R4.1 socket ban)", lineNo),
			})
		}

		if indent == 0 {
			// Top-level key.
			if body == "services:" {
				inServices = true
				currentService = ""
			} else {
				inServices = false
				currentService = ""
			}
			continue
		}

		if !inServices {
			continue
		}

		switch {
		case indent == 2 && strings.HasSuffix(body, ":"):
			// Service block header at exactly two spaces.
			name := strings.TrimSuffix(body, ":")
			if name == "" || strings.ContainsAny(name, " \"'") {
				return res, fmt.Errorf("config scan line %d: unclassifiable service header %q (fail-closed)", lineNo, body)
			}
			currentService = name
			res.Services = append(res.Services, name)
		case indent > 2 && strings.HasPrefix(body, "- "):
			// List item (mount, command element, ...). The global socket
			// pass above already covered it; nothing else is policy-relevant.
		case indent > 2 && strings.Contains(body, ":"):
			// Service-level key.
			key := body
			value := ""
			if i := strings.Index(body, ":"); i >= 0 {
				key = strings.TrimSpace(body[:i])
				value = strings.TrimSpace(body[i+1:])
			}
			switch key {
			case "restart":
				if currentService == "" {
					return res, fmt.Errorf("config scan line %d: restart outside a service block (fail-closed)", lineNo)
				}
				restartSeen[currentService] = true
				v := strings.Trim(value, "\"'")
				if writerSet[currentService] && v != "no" {
					res.Violations = append(res.Violations, ComposeScanViolation{
						Service: currentService,
						Kind:    "restart",
						Detail:  fmt.Sprintf("line %d: writer restart=%q want \"no\" (R1.4)", lineNo, v),
					})
				}
			}
		default:
			// Plain scalar continuation or unclassifiable line inside
			// services → structural uncertainty.
			return res, fmt.Errorf("config scan line %d: unclassifiable line %q inside services (fail-closed)", lineNo, body)
		}
	}

	if !inServices && len(res.Services) == 0 {
		return res, fmt.Errorf("config scan: no services block found (fail-closed)")
	}
	// Writers must carry an explicit restart (missing = fail-closed).
	for _, w := range writers {
		if !restartSeen[w] {
			res.Violations = append(res.Violations, ComposeScanViolation{
				Service: w,
				Kind:    "missing-restart",
				Detail:  "writer service has no explicit restart line (fail-closed, R1.4)",
			})
		}
	}
	return res, nil
}
