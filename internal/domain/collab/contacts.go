package collab

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// ErrInvalidContact is returned when a contact cannot be stored.
var ErrInvalidContact = errors.New("invalid contact")

// ErrConflict is returned when a write uses a stale object version.
var ErrConflict = errors.New("stale version")

// Email is one address on a contact.
type Email struct {
	Address string `json:"address"`
	Label   string `json:"label,omitempty"`
}

// Phone is one telephone number on a contact.
type Phone struct {
	Number string `json:"number"`
	Label  string `json:"label,omitempty"`
}

// Address is one postal address on a contact.
type Address struct {
	Street     string `json:"street,omitempty"`
	City       string `json:"city,omitempty"`
	Region     string `json:"region,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	Country    string `json:"country,omitempty"`
	Label      string `json:"label,omitempty"`
}

// Contact is the mailbox-owned person record.
type Contact struct {
	DisplayName  string
	GivenName    string
	FamilyName   string
	Emails       []Email
	Phones       []Phone
	Note         string
	Organization string
	Department   string
	JobTitle     string
	Addresses    []Address
	Birthday     string
	Photo        string
	VcardExtra   map[string]any
}

var allowedPhotoPrefixes = []string{
	"data:image/png;base64,",
	"data:image/jpeg;base64,",
	"data:image/webp;base64,",
	"data:image/gif;base64,",
}

// NormalizeContact trims fields, lower-cases addresses and rejects unsafe input.
func NormalizeContact(in Contact) (Contact, error) {
	if utf8.RuneCountInString(in.DisplayName) > 200 || utf8.RuneCountInString(in.GivenName) > 100 || utf8.RuneCountInString(in.FamilyName) > 100 {
		return Contact{}, ErrInvalidContact
	}

	org, err := cleanStrictLine(in.Organization, 200)
	if err != nil {
		return Contact{}, err
	}
	dept, err := cleanStrictLine(in.Department, 200)
	if err != nil {
		return Contact{}, err
	}
	title, err := cleanStrictLine(in.JobTitle, 200)
	if err != nil {
		return Contact{}, err
	}
	bday, err := cleanStrictLine(in.Birthday, 32)
	if err != nil || len(bday) > 32 {
		return Contact{}, ErrInvalidContact
	}
	photo, err := normalizePhoto(in.Photo)
	if err != nil {
		return Contact{}, err
	}

	out := Contact{
		DisplayName:  cleanLine(in.DisplayName, 200),
		GivenName:    cleanLine(in.GivenName, 100),
		FamilyName:   cleanLine(in.FamilyName, 100),
		Note:         strings.TrimSpace(in.Note),
		Organization: org,
		Department:   dept,
		JobTitle:     title,
		Birthday:     bday,
		Photo:        photo,
	}
	if utf8.RuneCountInString(out.Note) > 4000 {
		return Contact{}, ErrInvalidContact
	}
	seen := map[string]struct{}{}
	for _, email := range in.Emails {
		if utf8.RuneCountInString(email.Label) > 40 {
			return Contact{}, ErrInvalidContact
		}
		addr := strings.ToLower(strings.TrimSpace(email.Address))
		if !validEmail(addr) {
			return Contact{}, ErrInvalidContact
		}
		if _, ok := seen[addr]; ok {
			continue
		}
		seen[addr] = struct{}{}
		out.Emails = append(out.Emails, Email{Address: addr, Label: cleanLine(email.Label, 40)})
	}
	for _, phone := range in.Phones {
		if utf8.RuneCountInString(phone.Label) > 40 || utf8.RuneCountInString(phone.Number) > 40 {
			return Contact{}, ErrInvalidContact
		}
		number := cleanLine(phone.Number, 40)
		if number == "" {
			return Contact{}, ErrInvalidContact
		}
		out.Phones = append(out.Phones, Phone{Number: number, Label: cleanLine(phone.Label, 40)})
	}
	if len(in.Addresses) > 10 {
		return Contact{}, ErrInvalidContact
	}
	for _, rawAddr := range in.Addresses {
		addr, ok, err := normalizeAddress(rawAddr)
		if err != nil {
			return Contact{}, err
		}
		if ok {
			out.Addresses = append(out.Addresses, addr)
		}
	}
	if len(in.VcardExtra) > 0 {
		if len(in.VcardExtra) > 50 {
			return Contact{}, ErrInvalidContact
		}
		extra := make(map[string]any, len(in.VcardExtra))
		for k, v := range in.VcardExtra {
			key, err := cleanStrictLine(k, 64)
			if err != nil || key == "" {
				return Contact{}, ErrInvalidContact
			}
			extra[key] = v
		}
		raw, err := json.Marshal(extra)
		if err != nil || len(raw) > 16384 {
			return Contact{}, ErrInvalidContact
		}
		out.VcardExtra = extra
	}
	if out.DisplayName == "" && out.GivenName == "" && out.FamilyName == "" && len(out.Emails) == 0 {
		return Contact{}, ErrInvalidContact
	}
	if len(out.Emails) > 20 || len(out.Phones) > 20 {
		return Contact{}, ErrInvalidContact
	}
	if out.DisplayName == "" {
		out.DisplayName = strings.TrimSpace(out.GivenName + " " + out.FamilyName)
	}
	if out.DisplayName == "" && len(out.Emails) > 0 {
		out.DisplayName = out.Emails[0].Address
	}
	return out, nil
}

func normalizeAddress(in Address) (Address, bool, error) {
	street, err := cleanStrictLine(in.Street, 200)
	if err != nil {
		return Address{}, false, err
	}
	city, err := cleanStrictLine(in.City, 200)
	if err != nil {
		return Address{}, false, err
	}
	region, err := cleanStrictLine(in.Region, 200)
	if err != nil {
		return Address{}, false, err
	}
	postal, err := cleanStrictLine(in.PostalCode, 32)
	if err != nil {
		return Address{}, false, err
	}
	country, err := cleanStrictLine(in.Country, 200)
	if err != nil {
		return Address{}, false, err
	}
	label, err := cleanStrictLine(in.Label, 40)
	if err != nil {
		return Address{}, false, err
	}
	if street == "" && city == "" && region == "" && postal == "" && country == "" {
		return Address{}, false, nil
	}
	return Address{
		Street:     street,
		City:       city,
		Region:     region,
		PostalCode: postal,
		Country:    country,
		Label:      label,
	}, true, nil
}

func normalizePhoto(raw string) (string, error) {
	photo := strings.TrimSpace(raw)
	if photo == "" {
		return "", nil
	}
	if len(photo) > 65536 || utf8.RuneCountInString(photo) > 65536 || hasControlChar(photo) {
		return "", ErrInvalidContact
	}
	comma := strings.IndexByte(photo, ',')
	if comma <= 0 {
		return "", ErrInvalidContact
	}
	header := strings.ToLower(photo[:comma+1])
	payload := photo[comma+1:]
	if payload == "" || strings.ContainsAny(payload, " \t\r\n") {
		return "", ErrInvalidContact
	}
	allowed := false
	for _, prefix := range allowedPhotoPrefixes {
		if header == prefix {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", ErrInvalidContact
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(decoded) == 0 {
		return "", ErrInvalidContact
	}
	return header + payload, nil
}

func cleanStrictLine(value string, maxRunes int) (string, error) {
	trimmed := strings.TrimSpace(value)
	if hasControlChar(trimmed) || utf8.RuneCountInString(trimmed) > maxRunes {
		return "", ErrInvalidContact
	}
	return trimmed, nil
}

func hasControlChar(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func cleanLine(value string, maxRunes int) string {
	value = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	if utf8.RuneCountInString(value) > maxRunes {
		return string([]rune(value)[:maxRunes])
	}
	return value
}

func validEmail(addr string) bool {
	if len(addr) < 3 || len(addr) > 320 || strings.ContainsAny(addr, " \t") {
		return false
	}
	at := strings.IndexByte(addr, '@')
	return at > 0 && at < len(addr)-1 && strings.Count(addr, "@") == 1
}
