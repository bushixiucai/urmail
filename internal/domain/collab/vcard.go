package collab

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

// VCard renders one contact as vCard 3.0.
func VCard(in Contact) (string, error) {
	norm, err := NormalizeContact(in)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	line := func(value string) { b.WriteString(foldICal(value)); b.WriteString("\r\n") }
	line("BEGIN:VCARD")
	line("VERSION:3.0")
	line("FN:" + escapeVCard(norm.DisplayName))
	line("N:" + escapeVCard(norm.FamilyName) + ";" + escapeVCard(norm.GivenName) + ";;;")
	for _, email := range norm.Emails {
		parameters := ";TYPE=INTERNET"
		if strings.EqualFold(email.Label, "home") || strings.EqualFold(email.Label, "work") {
			parameters += "," + strings.ToUpper(email.Label)
		}
		if email.Label != "" {
			parameters += ";X-URMAIL-LABEL=" + url.QueryEscape(email.Label)
		}
		line("EMAIL" + parameters + ":" + escapeVCard(email.Address))
	}
	for _, phone := range norm.Phones {
		parameters := ""
		if phone.Label != "" {
			parameters = ";X-URMAIL-LABEL=" + url.QueryEscape(phone.Label)
		}
		line("TEL" + parameters + ":" + escapeVCard(phone.Number))
	}
	if norm.Organization != "" || norm.Department != "" {
		if norm.Department != "" {
			line("ORG:" + escapeVCard(norm.Organization) + ";" + escapeVCard(norm.Department))
		} else {
			line("ORG:" + escapeVCard(norm.Organization))
		}
	}
	if norm.JobTitle != "" {
		line("TITLE:" + escapeVCard(norm.JobTitle))
	}
	for _, addr := range norm.Addresses {
		parameters := ""
		if addr.Label != "" {
			if strings.EqualFold(addr.Label, "home") || strings.EqualFold(addr.Label, "work") {
				parameters += ";TYPE=" + strings.ToUpper(addr.Label)
			}
			parameters += ";X-URMAIL-LABEL=" + url.QueryEscape(addr.Label)
		}
		line("ADR" + parameters + ":;;" + escapeVCard(addr.Street) + ";" + escapeVCard(addr.City) + ";" + escapeVCard(addr.Region) + ";" + escapeVCard(addr.PostalCode) + ";" + escapeVCard(addr.Country))
	}
	if norm.Birthday != "" {
		line("BDAY:" + escapeVCard(norm.Birthday))
	}
	if norm.Photo != "" {
		if subtype, payload, ok := splitPhotoDataURI(norm.Photo); ok {
			line("PHOTO;ENCODING=b;TYPE=" + strings.ToUpper(subtype) + ":" + payload)
		}
	}
	if norm.Note != "" {
		line("NOTE:" + escapeVCard(norm.Note))
	}
	if len(norm.VcardExtra) > 0 {
		keys := make([]string, 0, len(norm.VcardExtra))
		for k := range norm.VcardExtra {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if validVCardExtraKey(k) {
				if val, ok := norm.VcardExtra[k].(string); ok && !hasControlChar(val) {
					line(strings.ToUpper(k) + ":" + escapeVCard(val))
				}
			}
		}
	}
	line("END:VCARD")
	return b.String(), nil
}

// ParseVCard accepts a single UTF-8 vCard 3.0 with folded lines. Unsupported
// legacy transfer encodings are refused instead of importing corrupted text.
func ParseVCard(raw string) (Contact, error) {
	if len(raw) > 200000 || !utf8.ValidString(raw) {
		return Contact{}, ErrInvalidContact
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := []string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') && len(lines) > 0 {
			lines[len(lines)-1] += line[1:]
		} else {
			lines = append(lines, line)
		}
	}
	var result Contact
	inside := false
	cards := 0
	for _, line := range lines {
		if strings.EqualFold(line, "BEGIN:VCARD") {
			if inside || cards > 0 {
				return Contact{}, ErrInvalidContact
			}
			inside = true
			continue
		}
		if strings.EqualFold(line, "END:VCARD") {
			if !inside {
				return Contact{}, ErrInvalidContact
			}
			cards++
			inside = false
			continue
		}
		if !inside || line == "" {
			continue
		}
		head, value, ok := strings.Cut(line, ":")
		if !ok {
			return Contact{}, ErrInvalidContact
		}
		parts := strings.Split(head, ";")
		name := strings.ToUpper(parts[0])
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name = name[i+1:]
		}
		label := ""
		encoding := ""
		photoType := ""
		for _, parameter := range parts[1:] {
			key, v, _ := strings.Cut(parameter, "=")
			switch strings.ToUpper(key) {
			case "ENCODING":
				encoding = strings.ToUpper(strings.TrimSpace(v))
				if name == "PHOTO" {
					if encoding != "8BIT" && encoding != "B" && encoding != "BASE64" {
						return Contact{}, ErrInvalidContact
					}
				} else if encoding != "8BIT" {
					return Contact{}, ErrInvalidContact
				}
			case "CHARSET":
				if !strings.EqualFold(v, "UTF-8") {
					return Contact{}, ErrInvalidContact
				}
			case "X-URMAIL-LABEL":
				decoded, err := url.QueryUnescape(v)
				if err != nil {
					return Contact{}, ErrInvalidContact
				}
				label = decoded
			case "TYPE":
				for _, kind := range strings.Split(strings.ToLower(v), ",") {
					kind = strings.TrimSpace(kind)
					if name == "PHOTO" && photoType == "" {
						if kind == "jpg" {
							kind = "jpeg"
						}
						if kind == "png" || kind == "jpeg" || kind == "webp" || kind == "gif" {
							photoType = kind
						}
					}
					if label == "" && (kind == "home" || kind == "work" || kind == "cell" || kind == "mobile") {
						label = kind
					}
				}
			}
		}
		switch name {
		case "VERSION":
			if value != "3.0" {
				return Contact{}, ErrInvalidContact
			}
		case "FN":
			result.DisplayName = unescapeVCard(value)
		case "N":
			values := splitVCardValues(value)
			if len(values) > 0 {
				result.FamilyName = unescapeVCard(values[0])
			}
			if len(values) > 1 {
				result.GivenName = unescapeVCard(values[1])
			}
		case "EMAIL":
			result.Emails = append(result.Emails, Email{Address: unescapeVCard(value), Label: label})
		case "TEL":
			result.Phones = append(result.Phones, Phone{Number: unescapeVCard(value), Label: label})
		case "ORG":
			values := splitVCardValues(value)
			if len(values) > 0 {
				result.Organization = unescapeVCard(values[0])
			}
			if len(values) > 1 {
				result.Department = unescapeVCard(values[1])
			}
		case "TITLE":
			result.JobTitle = unescapeVCard(value)
		case "ADR":
			values := splitVCardValues(value)
			var addr Address
			addr.Label = label
			if len(values) > 2 {
				addr.Street = unescapeVCard(values[2])
				if len(values) > 1 && strings.TrimSpace(values[1]) != "" {
					if addr.Street != "" {
						addr.Street = unescapeVCard(values[1]) + ", " + addr.Street
					} else {
						addr.Street = unescapeVCard(values[1])
					}
				}
			} else if len(values) > 1 {
				addr.Street = unescapeVCard(values[1])
			}
			if len(values) > 3 {
				addr.City = unescapeVCard(values[3])
			}
			if len(values) > 4 {
				addr.Region = unescapeVCard(values[4])
			}
			if len(values) > 5 {
				addr.PostalCode = unescapeVCard(values[5])
			}
			if len(values) > 6 {
				addr.Country = unescapeVCard(values[6])
			}
			result.Addresses = append(result.Addresses, addr)
		case "BDAY":
			result.Birthday = unescapeVCard(value)
		case "PHOTO":
			if encoding == "B" || encoding == "BASE64" {
				if photoType == "" {
					return Contact{}, ErrInvalidContact
				}
				result.Photo = fmt.Sprintf("data:image/%s;base64,%s", photoType, strings.TrimSpace(value))
			} else {
				result.Photo = unescapeVCard(value)
			}
		case "NOTE":
			result.Note = unescapeVCard(value)
		default:
			if strings.HasPrefix(name, "X-") && validVCardExtraKey(name) {
				if result.VcardExtra == nil {
					result.VcardExtra = map[string]any{}
				}
				if len(result.VcardExtra) < 50 {
					result.VcardExtra[name] = unescapeVCard(value)
				}
			}
		}
	}
	if cards != 1 || inside {
		return Contact{}, ErrInvalidContact
	}
	return NormalizeContact(result)
}

func splitPhotoDataURI(photo string) (subtype, payload string, ok bool) {
	comma := strings.IndexByte(photo, ',')
	if comma <= 0 {
		return "", "", false
	}
	header := strings.ToLower(photo[:comma+1])
	for _, prefix := range allowedPhotoPrefixes {
		if header == prefix {
			sub := strings.TrimPrefix(prefix, "data:image/")
			sub = strings.TrimSuffix(sub, ";base64,")
			return sub, photo[comma+1:], true
		}
	}
	return "", "", false
}

func validVCardExtraKey(key string) bool {
	if !strings.HasPrefix(strings.ToUpper(key), "X-") || len(key) < 3 || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

func splitVCardValues(value string) []string {
	out := []string{}
	start := 0
	escaped := false
	for i, c := range value {
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == ';' {
			out = append(out, value[start:i])
			start = i + 1
		}
	}
	return append(out, value[start:])
}

func escapeVCard(value string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "\n", "\\n", ",", "\\,", ";", "\\;")
	return replacer.Replace(value)
}

func unescapeVCard(value string) string {
	replacer := strings.NewReplacer("\\n", "\n", "\\,", ",", "\\;", ";", "\\\\", "\\")
	return replacer.Replace(value)
}
