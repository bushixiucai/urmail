package collab

import (
	"encoding/csv"
	"errors"
	"io"
	"strings"
)

var csvExportHeaders = []string{
	"display_name", "given_name", "family_name", "email", "phone",
	"organization", "department", "job_title",
	"street", "city", "region", "postal_code", "country",
	"birthday", "note",
}

// ParseContactsCSV reads legacy name,email rows or full exported header rows.
// It rejects files over 1000 data rows.
func ParseContactsCSV(raw string) ([]Contact, error) {
	reader := csv.NewReader(strings.NewReader(raw))
	reader.FieldsPerRecord = -1
	var out []Contact
	var headerMap map[string]int
	first := true
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrInvalidContact
		}
		if first {
			first = false
			if parsedHeaders, ok := parseCSVHeaders(row); ok {
				headerMap = parsedHeaders
				continue
			}
		}
		if len(out) == 1000 {
			return nil, ErrInvalidContact
		}
		var rawContact Contact
		if headerMap != nil {
			rawContact = contactFromCSVRow(headerMap, row)
		} else {
			if len(row) < 2 {
				return nil, ErrInvalidContact
			}
			rawContact = Contact{
				DisplayName: unguardCSVCell(row[0]),
				Emails:      []Email{{Address: unguardCSVCell(row[1])}},
			}
		}
		contact, err := NormalizeContact(rawContact)
		if err != nil {
			return nil, err
		}
		out = append(out, contact)
	}
	if len(out) == 0 {
		return nil, ErrInvalidContact
	}
	return out, nil
}

// FormatContactsCSV writes contacts in UTF-8 CSV format with formula-injection protection.
func FormatContactsCSV(contacts []Contact) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	if err := w.Write(csvExportHeaders); err != nil {
		return "", err
	}
	for _, c := range contacts {
		email := ""
		if len(c.Emails) > 0 {
			parts := make([]string, 0, len(c.Emails))
			for _, e := range c.Emails {
				parts = append(parts, e.Address)
			}
			email = strings.Join(parts, ";")
		}
		phone := ""
		if len(c.Phones) > 0 {
			parts := make([]string, 0, len(c.Phones))
			for _, p := range c.Phones {
				parts = append(parts, p.Number)
			}
			phone = strings.Join(parts, ";")
		}
		var addr Address
		if len(c.Addresses) > 0 {
			addr = c.Addresses[0]
		}
		record := []string{
			guardCSVCell(c.DisplayName),
			guardCSVCell(c.GivenName),
			guardCSVCell(c.FamilyName),
			guardCSVCell(email),
			guardCSVCell(phone),
			guardCSVCell(c.Organization),
			guardCSVCell(c.Department),
			guardCSVCell(c.JobTitle),
			guardCSVCell(addr.Street),
			guardCSVCell(addr.City),
			guardCSVCell(addr.Region),
			guardCSVCell(addr.PostalCode),
			guardCSVCell(addr.Country),
			guardCSVCell(c.Birthday),
			guardCSVCell(c.Note),
		}
		if err := w.Write(record); err != nil {
			return "", err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	return b.String(), nil
}

func guardCSVCell(value string) string {
	if value == "" {
		return ""
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	}
	return value
}

func unguardCSVCell(value string) string {
	if len(value) >= 2 && value[0] == '\'' {
		switch value[1] {
		case '=', '+', '-', '@', '\t', '\r':
			return value[1:]
		}
	}
	return value
}

func parseCSVHeaders(row []string) (map[string]int, bool) {
	if len(row) == 0 {
		return nil, false
	}
	mapped := make(map[string]int, len(row))
	hasKnown := false
	for i, col := range row {
		key := canonicalCSVHeader(col)
		if key != "" {
			if _, exists := mapped[key]; !exists {
				mapped[key] = i
			}
			hasKnown = true
		}
	}
	return mapped, hasKnown
}

func canonicalCSVHeader(col string) string {
	switch strings.ToLower(strings.TrimSpace(strings.TrimPrefix(col, "\ufeff"))) {
	case "name", "display_name":
		return "display_name"
	case "given_name", "first_name":
		return "given_name"
	case "family_name", "last_name":
		return "family_name"
	case "email", "emails":
		return "email"
	case "phone", "phones", "tel":
		return "phone"
	case "organization", "org", "company":
		return "organization"
	case "department", "dept":
		return "department"
	case "job_title", "title":
		return "job_title"
	case "street":
		return "street"
	case "city":
		return "city"
	case "region", "state":
		return "region"
	case "postal_code", "zip":
		return "postal_code"
	case "country":
		return "country"
	case "birthday", "bday":
		return "birthday"
	case "note", "notes":
		return "note"
	default:
		return ""
	}
}

func contactFromCSVRow(headerMap map[string]int, row []string) Contact {
	get := func(key string) string {
		idx, ok := headerMap[key]
		if !ok || idx < 0 || idx >= len(row) {
			return ""
		}
		return unguardCSVCell(row[idx])
	}
	c := Contact{
		DisplayName:  get("display_name"),
		GivenName:    get("given_name"),
		FamilyName:   get("family_name"),
		Organization: get("organization"),
		Department:   get("department"),
		JobTitle:     get("job_title"),
		Birthday:     get("birthday"),
		Note:         get("note"),
	}
	if rawEmail := strings.TrimSpace(get("email")); rawEmail != "" {
		for _, part := range strings.Split(rawEmail, ";") {
			part = strings.TrimSpace(part)
			if part != "" {
				c.Emails = append(c.Emails, Email{Address: part})
			}
		}
	}
	if rawPhone := strings.TrimSpace(get("phone")); rawPhone != "" {
		for _, part := range strings.Split(rawPhone, ";") {
			part = strings.TrimSpace(part)
			if part != "" {
				c.Phones = append(c.Phones, Phone{Number: part})
			}
		}
	}
	addr := Address{
		Street:     get("street"),
		City:       get("city"),
		Region:     get("region"),
		PostalCode: get("postal_code"),
		Country:    get("country"),
	}
	if addr.Street != "" || addr.City != "" || addr.Region != "" || addr.PostalCode != "" || addr.Country != "" {
		c.Addresses = []Address{addr}
	}
	return c
}
