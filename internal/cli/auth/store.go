package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Authentication type and subject type constants for CLI profiles.
const (
	AuthTypeOAuth = "oauth"
	AuthTypeURK   = "urk"
	AuthTypeURP   = "urp"

	SubTypeAdmin   = "admin"
	SubTypeMailbox = "mailbox"
)

// Sentinel errors returned by ProfileStore.
var (
	ErrProfileNotFound = errors.New("auth: profile not found")
	ErrNoActiveProfile = errors.New("auth: no active profile")
	ErrInvalidProfile  = errors.New("auth: invalid profile")
)

// Profile represents a persisted CLI authentication profile for a urMail server.
type Profile struct {
	Name         string     `json:"name"`
	ServerURL    string     `json:"server_url"`
	SubType      string     `json:"sub_type,omitempty"`
	AuthType     string     `json:"auth_type"`
	AccessToken  string     `json:"access_token,omitempty"`
	RefreshToken string     `json:"refresh_token,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	StaticToken  string     `json:"static_token,omitempty"`
	Active       bool       `json:"active"`
}

// MaskedProfile is a redacted view of Profile safe for terminal or JSON listing.
type MaskedProfile struct {
	Name         string     `json:"name"`
	ServerURL    string     `json:"server_url"`
	SubType      string     `json:"sub_type,omitempty"`
	AuthType     string     `json:"auth_type"`
	AccessToken  string     `json:"access_token,omitempty"`
	RefreshToken string     `json:"refresh_token,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	StaticToken  string     `json:"static_token,omitempty"`
	Active       bool       `json:"active"`
}

type storeFile struct {
	Profiles []Profile `json:"profiles"`
}

// Store persists multi-server, multi-account CLI profiles on disk with 0600 permissions.
type Store struct {
	path string
}

// DefaultStorePath returns $XDG_CONFIG_HOME/urmail/profiles.json or falls back to
// the user's OS config directory (~/.config/urmail/profiles.json).
func DefaultStorePath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "urmail", "profiles.json"), nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", fmt.Errorf("resolve config dir: %w", err)
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return filepath.Join(cfgDir, "urmail", "profiles.json"), nil
}

// NewStore creates a Store backed by path. If path is empty, DefaultStorePath is used.
func NewStore(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = DefaultStorePath()
		if err != nil {
			return nil, err
		}
	}
	return &Store{path: path}, nil
}

// Path returns the backing file path of the store.
func (s *Store) Path() string {
	return s.path
}

// Save upserts a profile. If p.Active is true, all other profiles are deactivated.
func (s *Store) Save(p Profile) error {
	normalized, err := normalizeAndValidateProfile(p)
	if err != nil {
		return err
	}

	profiles, err := s.readAll()
	if err != nil {
		return err
	}

	if normalized.Active {
		for i := range profiles {
			profiles[i].Active = false
		}
	}

	replaced := false
	for i := range profiles {
		if profiles[i].Name == normalized.Name {
			profiles[i] = normalized
			replaced = true
			break
		}
	}
	if !replaced {
		profiles = append(profiles, normalized)
	}

	return s.writeAll(profiles)
}

// Load returns the named profile, or the currently active profile when name is empty.
func (s *Store) Load(name string) (*Profile, error) {
	profiles, err := s.readAll()
	if err != nil {
		return nil, err
	}

	target := strings.TrimSpace(name)
	if target == "" {
		for i := range profiles {
			if profiles[i].Active {
				cp := cloneProfile(profiles[i])
				return &cp, nil
			}
		}
		return nil, ErrNoActiveProfile
	}

	for i := range profiles {
		if profiles[i].Name == target {
			cp := cloneProfile(profiles[i])
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrProfileNotFound, target)
}

// Use marks the named profile as active and deactivates all other profiles.
func (s *Store) Use(name string) (*Profile, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return nil, fmt.Errorf("%w: profile name is required", ErrInvalidProfile)
	}

	profiles, err := s.readAll()
	if err != nil {
		return nil, err
	}

	idx := -1
	for i := range profiles {
		if profiles[i].Name == target {
			idx = i
			profiles[i].Active = true
		} else {
			profiles[i].Active = false
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("%w: %s", ErrProfileNotFound, target)
	}

	if err := s.writeAll(profiles); err != nil {
		return nil, err
	}
	cp := cloneProfile(profiles[idx])
	return &cp, nil
}

// Delete removes the named profile from the store.
func (s *Store) Delete(name string) error {
	target := strings.TrimSpace(name)
	if target == "" {
		return fmt.Errorf("%w: profile name is required", ErrInvalidProfile)
	}

	profiles, err := s.readAll()
	if err != nil {
		return err
	}

	filtered := make([]Profile, 0, len(profiles))
	found := false
	for _, p := range profiles {
		if p.Name == target {
			found = true
			continue
		}
		filtered = append(filtered, p)
	}
	if !found {
		return fmt.Errorf("%w: %s", ErrProfileNotFound, target)
	}

	return s.writeAll(filtered)
}

// List returns all profiles with token fields masked for safe display.
func (s *Store) List() ([]MaskedProfile, error) {
	profiles, err := s.readAll()
	if err != nil {
		return nil, err
	}

	out := make([]MaskedProfile, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, p.Masked())
	}
	return out, nil
}

// Masked returns a redacted copy of the Profile.
func (p Profile) Masked() MaskedProfile {
	var exp *time.Time
	if p.ExpiresAt != nil {
		t := *p.ExpiresAt
		exp = &t
	}
	return MaskedProfile{
		Name:         p.Name,
		ServerURL:    p.ServerURL,
		SubType:      p.SubType,
		AuthType:     p.AuthType,
		AccessToken:  MaskToken(p.AccessToken),
		RefreshToken: MaskToken(p.RefreshToken),
		ExpiresAt:    exp,
		StaticToken:  MaskToken(p.StaticToken),
		Active:       p.Active,
	}
}

// MaskToken redacts a secret token while keeping a small recognizable prefix/suffix.
func MaskToken(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	if len(tok) <= 8 {
		return "****"
	}
	prefixLen := 4
	if strings.HasPrefix(tok, "urk_") || strings.HasPrefix(tok, "urp_") {
		prefixLen = 6
	}
	if prefixLen+4 >= len(tok) {
		return "****"
	}
	return tok[:prefixLen] + "..." + tok[len(tok)-4:]
}

func normalizeAndValidateProfile(p Profile) (Profile, error) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return Profile{}, fmt.Errorf("%w: name is required", ErrInvalidProfile)
	}
	p.ServerURL = strings.TrimRight(strings.TrimSpace(p.ServerURL), "/")
	if p.ServerURL == "" {
		return Profile{}, fmt.Errorf("%w: server_url is required", ErrInvalidProfile)
	}
	p.AuthType = strings.ToLower(strings.TrimSpace(p.AuthType))
	switch p.AuthType {
	case AuthTypeOAuth, AuthTypeURK, AuthTypeURP:
	default:
		return Profile{}, fmt.Errorf("%w: unsupported auth_type %q", ErrInvalidProfile, p.AuthType)
	}
	p.SubType = strings.ToLower(strings.TrimSpace(p.SubType))
	if p.SubType != "" && p.SubType != SubTypeAdmin && p.SubType != SubTypeMailbox {
		return Profile{}, fmt.Errorf("%w: unsupported sub_type %q", ErrInvalidProfile, p.SubType)
	}
	return p, nil
}

func cloneProfile(p Profile) Profile {
	cp := p
	if p.ExpiresAt != nil {
		t := *p.ExpiresAt
		cp.ExpiresAt = &t
	}
	return cp
}

func (s *Store) readAll() ([]Profile, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read profiles: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var sf storeFile
	if err := json.Unmarshal(data, &sf); err != nil {
		return nil, fmt.Errorf("decode profiles: %w", err)
	}
	return sf.Profiles, nil
}

func (s *Store) writeAll(profiles []Profile) error {
	sort.Slice(profiles, func(i, j int) bool {
		return profiles[i].Name < profiles[j].Name
	})

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod config dir: %w", err)
	}

	payload, err := json.MarshalIndent(storeFile{Profiles: profiles}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode profiles: %w", err)
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, ".profiles-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp profiles file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp profiles file: %w", err)
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp profiles file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp profiles file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("rename profiles file: %w", err)
	}
	cleanup = false

	if err := os.Chmod(s.path, 0o600); err != nil {
		return fmt.Errorf("chmod profiles file: %w", err)
	}
	return nil
}
