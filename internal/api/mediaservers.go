package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/vavallee/bindery/internal/mediaserver"
)

// SettingMediaServers is the settings key holding the media server list. It
// carries tokens, so isSecretSetting treats it as a secret: the generic
// settings endpoints never return it.
const SettingMediaServers = mediaserver.SettingServers

// MediaServerView is one server as returned to the admin UI. The token is
// reduced to a boolean.
type MediaServerView struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	BaseURL         string `json:"baseUrl"`
	SectionID       string `json:"sectionId,omitempty"`
	Enabled         bool   `json:"enabled"`
	TokenConfigured bool   `json:"tokenConfigured"`
}

type mediaServerInput struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	BaseURL   string `json:"baseUrl"`
	Token     string `json:"token"`
	SectionID string `json:"sectionId"`
	Enabled   bool   `json:"enabled"`
}

// mediaServerTestFunc probes one server. It is a function field, as the
// Grimmory handler's client factory is, so tests can replace it.
type mediaServerTestFunc func(ctx context.Context, s mediaserver.Server) (string, error)

// MediaServersHandler handles /api/v1/mediaservers. Every route is admin only.
type MediaServersHandler struct {
	store  *mediaserver.Store
	testFn mediaServerTestFunc
}

// NewMediaServersHandler returns a handler over store.
func NewMediaServersHandler(store *mediaserver.Store) *MediaServersHandler {
	return &MediaServersHandler{store: store, testFn: mediaserver.NewClient().Test}
}

func mediaServerViews(servers []mediaserver.Server) []MediaServerView {
	out := make([]MediaServerView, 0, len(servers))
	for _, s := range servers {
		out = append(out, MediaServerView{
			ID: s.ID, Name: s.Name, Type: s.Type, BaseURL: s.BaseURL,
			SectionID: s.SectionID, Enabled: s.Enabled, TokenConfigured: s.Token != "",
		})
	}
	return out
}

// List returns the configured servers with tokens redacted.
func (h *MediaServersHandler) List(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, mediaServerViews(h.store.Load(r.Context())))
}

// Save replaces the whole list. An entry with a known id and an empty token
// keeps its saved token, unless its base URL moved, in which case the token is
// dropped rather than sent to the new address. Nothing is written when any
// entry is invalid.
func (h *MediaServersHandler) Save(w http.ResponseWriter, r *http.Request) {
	var in []mediaServerInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(in) > mediaserver.MaxServers {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many media servers"})
		return
	}
	stored := map[string]mediaserver.Server{}
	for _, s := range h.store.Load(r.Context()) {
		stored[s.ID] = s
	}
	out := make([]mediaserver.Server, 0, len(in))
	seen := map[string]bool{}
	for _, it := range in {
		s := mediaserver.Server{ID: it.ID, Name: it.Name, Type: it.Type, BaseURL: it.BaseURL, Token: it.Token, SectionID: it.SectionID, Enabled: it.Enabled}
		old, known := stored[it.ID]
		if !known {
			s.ID = newMediaServerID()
		}
		if seen[s.ID] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "duplicate id"})
			return
		}
		seen[s.ID] = true
		if s.Token == "" && known {
			s.Token = old.Token
		}
		if err := s.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		// The saved token belongs to the saved address. A moved URL without a
		// new token is refused, so the token is never sent somewhere new.
		if known && it.Token == "" && !sameServiceURL(s.BaseURL, old.BaseURL) {
			s.Token = ""
		}
		if s.Token == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a token is required for " + s.Name})
			return
		}
		out = append(out, s)
	}
	if err := h.store.Save(r.Context(), out); err != nil {
		slog.Warn("mediaserver: failed to persist settings", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save media servers"})
		return
	}
	writeJSON(w, http.StatusOK, mediaServerViews(out))
}

type mediaServerTestResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// Test probes one server with an authenticated read and refreshes nothing.
// The body names a saved server by id, or carries type, baseUrl and token for
// an unsaved one. A saved token is only used for the saved address.
func (h *MediaServersHandler) Test(w http.ResponseWriter, r *http.Request) {
	var in mediaServerInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, mediaServerTestResponse{Message: "invalid request body"})
		return
	}
	s := mediaserver.Server{ID: in.ID, Name: in.Name, Type: in.Type, BaseURL: in.BaseURL, Token: in.Token, SectionID: in.SectionID}
	if s.Name == "" {
		s.Name = "media server"
	}
	if in.ID != "" {
		for _, old := range h.store.Load(r.Context()) {
			if old.ID == in.ID && in.Token == "" && sameServiceURL(in.BaseURL, old.BaseURL) {
				s.Token = old.Token
			}
		}
	}
	if s.Token == "" {
		writeJSON(w, http.StatusBadRequest, mediaServerTestResponse{Message: "token is required"})
		return
	}
	if err := s.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, mediaServerTestResponse{Message: err.Error()})
		return
	}
	msg, err := h.testFn(r.Context(), s)
	if err != nil {
		slog.Warn("mediaserver: test failed", "type", s.Type, "error", err)
		writeJSON(w, http.StatusBadGateway, mediaServerTestResponse{Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, mediaServerTestResponse{OK: true, Message: msg})
}

func newMediaServerID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
