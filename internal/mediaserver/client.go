package mediaserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/useragent"
)

// Request timeout for every call to a media server.
const requestTimeout = 10 * time.Second

// Endpoint paths and auth header names. Pinned by tests: a change here is a
// change in what Bindery sends to people's servers.
const (
	// Jellyfin and Emby: full library refresh (POST, admin or API key) and an
	// authenticated read used by the Test button.
	pathRefresh    = "/Library/Refresh"
	pathSystemInfo = "/System/Info"

	// Plex: list sections (also the Test call), and refresh one section.
	pathPlexSections       = "/library/sections"
	plexSectionRefreshPath = "/library/sections/%s/refresh"

	headerEmbyToken = "X-Emby-Token" //nolint:gosec // header name, not a credential
	headerPlexToken = "X-Plex-Token" //nolint:gosec // header name, not a credential
	headerAuth      = "Authorization"
)

// jellyfinAuth is the Authorization value Jellyfin documents for API keys.
func jellyfinAuth(token string) string {
	return fmt.Sprintf(`MediaBrowser Token=%q`, token)
}

// Client talks to media servers.
type Client struct {
	http *http.Client
}

// NewClient returns a Client that dials directly with the service address
// policy. It never follows a redirect: a call to the configured server has no
// legitimate one, and following would forward the token header to whatever
// host the answer names.
func NewClient() *Client {
	return &Client{http: &http.Client{
		Timeout:       requestTimeout,
		Transport:     httpsec.DirectGuardedTransport(httpsec.PolicyService),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// do sends one request. The returned error never contains the token: the
// token is only ever in a header, and URL errors are scrubbed.
func (c *Client) do(ctx context.Context, s Server, method, path string, query url.Values) (*http.Response, error) {
	// Validate again at the request site: the address policy is enforced on
	// every call, not only when the list was saved.
	base, err := httpsec.ValidateServiceBaseURL(s.BaseURL, "the media server")
	if err != nil {
		return nil, errors.New("the media server address is not allowed")
	}
	target := base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, errors.New("invalid server URL")
	}
	req.Header.Set("User-Agent", useragent.Get())
	switch s.Type {
	case TypeJellyfin:
		req.Header.Set(headerAuth, jellyfinAuth(s.Token))
	case TypeEmby:
		req.Header.Set(headerEmbyToken, s.Token)
	case TypePlex:
		req.Header.Set(headerPlexToken, s.Token)
		req.Header.Set("Accept", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, httpsec.RedactURLError(err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		defer func() { _ = resp.Body.Close() }()
		return nil, redirectErr(s, resp)
	}
	return resp, nil
}

// redirectErr names the host the server redirected to and nothing else: no
// path, no query, which can carry text the server chose.
func redirectErr(s Server, resp *http.Response) error {
	if u, err := url.Parse(resp.Header.Get("Location")); err == nil && u.Host != "" {
		return fmt.Errorf("%s redirected to %s; Bindery does not follow redirects, so use the address the server answers on directly", s.Type, u.Host)
	}
	return fmt.Errorf("%s redirected; Bindery does not follow redirects, so use the address the server answers on directly", s.Type)
}

func statusErr(s Server, resp *http.Response) error {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s refused the token (HTTP %d)", s.Type, resp.StatusCode)
	}
	return fmt.Errorf("%s answered HTTP %d", s.Type, resp.StatusCode)
}

// Refresh asks the server to rescan its library.
func (c *Client) Refresh(ctx context.Context, s Server) error {
	if s.Type == TypePlex {
		return c.refreshPlex(ctx, s)
	}
	resp, err := c.do(ctx, s, http.MethodPost, pathRefresh, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return statusErr(s, resp)
	}
	return nil
}

func (c *Client) refreshPlex(ctx context.Context, s Server) error {
	ids := []string{s.SectionID}
	if s.SectionID == "" {
		all, err := c.plexSectionIDs(ctx, s)
		if err != nil {
			return err
		}
		ids = all
	}
	var firstErr error
	for _, id := range ids {
		resp, err := c.do(ctx, s, http.MethodGet, fmt.Sprintf(plexSectionRefreshPath, url.PathEscape(id)), nil)
		if err == nil {
			if resp.StatusCode/100 != 2 {
				err = statusErr(s, resp)
			}
			_ = resp.Body.Close()
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type plexSections struct {
	MediaContainer struct {
		Directory []struct {
			Key   string `json:"key"`
			Title string `json:"title"`
		} `json:"Directory"`
	} `json:"MediaContainer"`
}

func (c *Client) plexSectionIDs(ctx context.Context, s Server) ([]string, error) {
	resp, err := c.do(ctx, s, http.MethodGet, pathPlexSections, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return nil, statusErr(s, resp)
	}
	var body plexSections
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, errors.New("plex returned a sections list Bindery could not read")
	}
	var ids []string
	for _, d := range body.MediaContainer.Directory {
		if sectionIDRe.MatchString(d.Key) {
			ids = append(ids, d.Key)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("plex has no library sections to refresh")
	}
	return ids, nil
}

// Test checks that the server answers and accepts the token, without
// refreshing anything. It returns a short human message.
func (c *Client) Test(ctx context.Context, s Server) (string, error) {
	path := pathSystemInfo
	if s.Type == TypePlex {
		path = pathPlexSections
	}
	resp, err := c.do(ctx, s, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return "", statusErr(s, resp)
	}
	return "Connected to " + s.Name, nil
}
