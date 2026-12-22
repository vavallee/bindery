// Package mediaserver asks a Jellyfin, Emby or Plex server to rescan its
// library after Bindery imports a book (#4475).
//
// Endpoint paths and auth headers are constants (see client.go) and pinned by
// tests. Jellyfin's were checked against its published OpenAPI document; Emby
// and Plex follow their long standing public APIs but were not exercised
// against a real server.
package mediaserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/models"
)

// Server types.
const (
	TypeJellyfin = "jellyfin"
	TypeEmby     = "emby"
	TypePlex     = "plex"
)

// SettingServers is the settings key holding the JSON list of Server values.
// It carries tokens, so it is a secret setting: never returned by the generic
// settings endpoints.
const SettingServers = "mediaservers.servers"

// MaxServers bounds the list so a settings write cannot grow without limit.
const MaxServers = 10

// Server is one configured media server connection.
type Server struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	BaseURL string `json:"baseUrl"`
	// Token is the API key (Jellyfin, Emby) or X-Plex-Token (Plex).
	Token string `json:"token"`
	// SectionID is the Plex library section to refresh. Empty means every
	// section. Unused for Jellyfin and Emby, which refresh the whole library.
	SectionID string `json:"sectionId,omitempty"`
	Enabled   bool   `json:"enabled"`
}

var sectionIDRe = regexp.MustCompile(`^[0-9]{1,9}$`)

// ValidType reports whether t is a supported server type.
func ValidType(t string) bool {
	return t == TypeJellyfin || t == TypeEmby || t == TypePlex
}

// Validate normalises s in place and checks it. The base URL goes through the
// outbound address policy, so link-local and cloud metadata addresses are
// refused at save time.
func (s *Server) Validate() error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		return errors.New("name is required")
	}
	if len(s.Name) > 100 {
		return errors.New("name is too long")
	}
	if !ValidType(s.Type) {
		return fmt.Errorf("type must be %s, %s or %s", TypeJellyfin, TypeEmby, TypePlex)
	}
	if pu, perr := url.Parse(strings.TrimSpace(s.BaseURL)); perr == nil && pu.User != nil {
		return errors.New("the server URL must not contain a username or password")
	}
	u, err := httpsec.ValidateServiceBaseURL(s.BaseURL, "the media server")
	if err != nil {
		return err
	}
	s.BaseURL = u
	tok, err := httpsec.NormalizeAPIKey(s.Token)
	if err != nil {
		return errors.New("token contains invalid control characters")
	}
	s.Token = tok
	s.SectionID = strings.TrimSpace(s.SectionID)
	if s.Type != TypePlex {
		s.SectionID = ""
	} else if s.SectionID != "" && !sectionIDRe.MatchString(s.SectionID) {
		return errors.New("sectionId must be the numeric Plex library section id")
	}
	return nil
}

// SettingsStore is the slice of the settings repository the store needs.
type SettingsStore interface {
	Get(ctx context.Context, key string) (*models.Setting, error)
	Set(ctx context.Context, key, value string) error
}

// Store persists the server list as one JSON settings value.
type Store struct{ settings SettingsStore }

// NewStore returns a Store backed by settings.
func NewStore(settings SettingsStore) *Store { return &Store{settings: settings} }

// Load returns the saved servers. A missing or unparsable value is an empty
// list: a bad row must not break imports.
func (s *Store) Load(ctx context.Context) []Server {
	row, err := s.settings.Get(ctx, SettingServers)
	if err != nil || row == nil || strings.TrimSpace(row.Value) == "" {
		return nil
	}
	var out []Server
	if err := json.Unmarshal([]byte(row.Value), &out); err != nil {
		return nil
	}
	return out
}

// Save replaces the saved list.
func (s *Store) Save(ctx context.Context, servers []Server) error {
	if servers == nil {
		servers = []Server{}
	}
	b, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	return s.settings.Set(ctx, SettingServers, string(b))
}
