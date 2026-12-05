package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/auth/oidc"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
)

const (
	// oidcFlowCookie is the name used on installs that cannot carry a
	// __Host- cookie, which means plain HTTP. See oidcFlowCookieName.
	oidcFlowCookie = "bindery_oidc_flow"
	// oidcFlowCookieHost is the __Host- prefixed name, and it is the one that
	// actually closes #2362.
	//
	// Signing the flow blob (the rest of this change) stops an attacker
	// FORGING one. It does not stop the attack the issue describes, because
	// forging was never necessary: /api/v1/auth/oidc/{provider}/login is in
	// AllowUnauthPath — it has to be, the IdP round trip precedes any session
	// — and it hands a genuine, correctly signed cookie to anyone who asks.
	// An attacker curls it, authenticates at the IdP as themselves, keeps the
	// code, plants the real cookie in the victim's browser with the same
	// write primitive the issue already grants, and sends them the callback
	// link. Signature verifies, provider binding matches, expiry is fresh,
	// and the PKCE verifier is in the cookie, so the exchange completes and
	// the victim is signed in as the attacker.
	//
	// The __Host- prefix is what removes the write primitive rather than the
	// forgery. A browser refuses to store a __Host- cookie unless it is
	// Secure, has Path=/, and carries no Domain attribute, and it refuses to
	// let a request set one over plain HTTP. That is exactly the pair of
	// holes #2362 leans on: a sibling subdomain cannot set it because Domain
	// scoping is forbidden, and a plaintext hop cannot set it at all.
	oidcFlowCookieHost = "__Host-" + oidcFlowCookie
	oidcFlowMaxAge     = 10 * 60 // 10 minutes

	// oidcUnavailableLocation sends a browser from
	// /api/v1/auth/oidc/{provider}/login back to the login page. It is relative
	// so it keeps any BINDERY_URL_BASE or proxy path prefix, and it is set as a
	// header directly because http.Redirect would resolve it against the
	// prefix stripped request path.
	oidcUnavailableLocation = "../../../../../login?sso=unavailable"
)

// oidcFlowCookieName returns the flow cookie name this request can use, and
// the Path that name requires.
//
// __Host- forces Path=/, so the cookie stops being scoped to
// /api/v1/auth/oidc and is sent on every same-origin request instead. That is
// a real widening and it is the price of the prefix: the spec does not allow
// a narrower path. It stays HttpOnly, signed, and ten minutes long, and the
// alternative is a cookie any sibling subdomain can overwrite.
//
// A plain-HTTP install cannot use the prefix at all, since __Host- implies
// Secure. Those installs keep the old name and the narrow path and remain
// exposed to #2362 — which is honest, because an attacker who can inject over
// a plaintext hop has better options than cookie-planting anyway.
func oidcFlowCookieName(r *http.Request) (name, path string) {
	if cookieSecure(r) {
		return oidcFlowCookieHost, "/"
	}
	return oidcFlowCookie, "/api/v1/auth/oidc"
}

var oidcProviderIDRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// OIDCHandler owns GET /auth/oidc/:provider/login and /callback.
//
// resolveBase resolves the public-facing base URL from the incoming request.
// Most deploys want the helper from this package (ResolveOIDCRedirectBase)
// which honors the configured BINDERY_OIDC_REDIRECT_BASE_URL env var first
// and falls back to forwarded headers from a trusted proxy. Tests can supply
// a fixed-value resolver.
//
// baseConfigured is true when BINDERY_OIDC_REDIRECT_BASE_URL was explicitly
// set, false when the base URL will be derived from request headers. Used by
// GetRedirectBase to tell the UI whether to show a "URL may not match" warning.
type OIDCHandler struct {
	mgr               *oidc.Manager
	users             *db.UserRepo
	settings          *db.SettingsRepo
	auth              *AuthHandler
	resolveBase       func(*http.Request) string
	baseConfigured    bool
	oidcAutoProvision bool
	oidcEmailLink     bool
	// localAuthEnabled mirrors BINDERY_LOCAL_AUTH_ENABLED. When false, the
	// promote-first-OIDC-user fallback (issue #688) is armed.
	localAuthEnabled bool
	// oidcDefaultRole is the role assigned to a freshly auto-provisioned OIDC
	// user (issue #688). Any auth.ValidRole value; coerced to "user" if invalid.
	oidcDefaultRole string
	// oidcAdminGroup, when non-empty, makes the IdP authoritative for the admin
	// role: every login promotes/demotes the user based on group membership.
	oidcAdminGroup string
	// oidcGroupClaim is the ID-token claim path holding the user's groups.
	oidcGroupClaim string

	// lifetimeCtx is the process-lifecycle context, cancelled on server
	// shutdown so the async Manager.Reload goroutine spawned by SetProviders
	// is cancelled cleanly. Falls back to context.Background(); see #846.
	lifetimeCtx context.Context
}

// WithLifetimeCtx attaches the process-lifecycle context so the async
// Manager.Reload goroutine respects shutdown.
func (h *OIDCHandler) WithLifetimeCtx(ctx context.Context) *OIDCHandler {
	if ctx != nil {
		h.lifetimeCtx = ctx
	}
	return h
}

// bgCtx returns the lifetime context if set, otherwise context.Background().
func (h *OIDCHandler) bgCtx() context.Context {
	if h.lifetimeCtx != nil {
		return h.lifetimeCtx
	}
	return context.Background()
}

func NewOIDCHandler(mgr *oidc.Manager, users *db.UserRepo, settings *db.SettingsRepo, authHandler *AuthHandler, resolveBase func(*http.Request) string) *OIDCHandler {
	return &OIDCHandler{
		mgr:               mgr,
		users:             users,
		settings:          settings,
		auth:              authHandler,
		resolveBase:       resolveBase,
		oidcAutoProvision: true,
		oidcEmailLink:     false,
		localAuthEnabled:  true,
		oidcDefaultRole:   auth.RoleUser,
		oidcGroupClaim:    "groups",
	}
}

// flowSecret returns the key the OIDC flow cookie is signed with: the
// install's current session secret, the same one the session cookie and the
// CSRF token are derived from (#2362). The flow signature carries its own
// domain-separation label, so sharing the key does not let a value from one
// stand in for the other.
//
// The secrets live on AuthHandler, which is in this package, so nothing has to
// be plumbed into internal/auth/oidc. Nil when no AuthHandler is attached,
// which EncodeFlowState refuses rather than treating as "sign with nothing".
func (h *OIDCHandler) flowSecret(ctx context.Context) []byte {
	if h.auth == nil {
		return nil
	}
	return h.auth.sessionSecret(ctx)
}

// flowSecrets returns the ordered verification candidates {current, previous},
// so a login started just before a session-secret rotation still completes.
func (h *OIDCHandler) flowSecrets(ctx context.Context) [][]byte {
	if h.auth == nil {
		return nil
	}
	return h.auth.sessionSecrets(ctx)
}

// WithBaseConfigured sets the baseConfigured flag, indicating that
// BINDERY_OIDC_REDIRECT_BASE_URL was explicitly configured. When false,
// GetRedirectBase signals the UI to display a warning that the callback URL
// shown may not match what the IdP receives (because it is derived from
// request headers, which can vary).
func (h *OIDCHandler) WithBaseConfigured(configured bool) *OIDCHandler {
	h.baseConfigured = configured
	return h
}

// WithOIDCAutoProvision controls whether an unknown OIDC subject (issuer+sub
// pair not found in the DB) triggers automatic user creation. When false, the
// callback returns 403 instead of provisioning a new account.
func (h *OIDCHandler) WithOIDCAutoProvision(v bool) *OIDCHandler {
	h.oidcAutoProvision = v
	return h
}

// WithOIDCEmailLink controls whether an unknown OIDC subject is matched
// against existing users by email on first login. When true, a successful
// email match links the OIDC identity to the existing account rather than
// creating a new one or returning 403.
func (h *OIDCHandler) WithOIDCEmailLink(v bool) *OIDCHandler {
	h.oidcEmailLink = v
	return h
}

// WithLocalAuthEnabled mirrors BINDERY_LOCAL_AUTH_ENABLED into the OIDC handler.
// When false, the promote-first-OIDC-user fallback is armed: an OIDC login that
// finds zero admins in the DB promotes the user being provisioned to admin
// (issue #688). Default true.
func (h *OIDCHandler) WithLocalAuthEnabled(v bool) *OIDCHandler {
	h.localAuthEnabled = v
	return h
}

// WithOIDCDefaultRole sets the role assigned at OIDC auto-provision time
// (issue #688). Valid values are "admin", "user" and "requester"; any other
// value falls back to "user".
func (h *OIDCHandler) WithOIDCDefaultRole(role string) *OIDCHandler {
	if !auth.ValidRole(role) {
		role = auth.RoleUser
	}
	h.oidcDefaultRole = role
	return h
}

// WithOIDCAdminGroup sets the IdP group whose presence in the configured group
// claim grants the admin role (issue #688). When non-empty, the IdP becomes
// authoritative: every login promotes the user to admin if the group is present
// and demotes to user if it is absent. Empty disables group-based role mapping.
func (h *OIDCHandler) WithOIDCAdminGroup(group string) *OIDCHandler {
	h.oidcAdminGroup = strings.TrimSpace(group)
	return h
}

// WithOIDCGroupClaim sets the ID-token claim path Bindery reads the user's
// groups from (issue #688). Default "groups".
func (h *OIDCHandler) WithOIDCGroupClaim(claim string) *OIDCHandler {
	if c := strings.TrimSpace(claim); c != "" {
		h.oidcGroupClaim = c
	}
	return h
}

// Login initiates the Authorization Code + PKCE flow.
// GET /api/v1/auth/oidc/:provider/login
func (h *OIDCHandler) Login(w http.ResponseWriter, r *http.Request) {
	providerID := chi.URLParam(r, "provider")
	if !oidcProviderIDRe.MatchString(providerID) {
		writeErr(w, http.StatusBadRequest, "invalid provider id")
		return
	}

	state, err := oidc.NewState()
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	nonce, err := oidc.NewNonce()
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	verifier, err := oidc.NewVerifier()
	if err != nil {
		writeServerError(w, r, err)
		return
	}

	redirectBase := h.resolveBase(r)
	authURL, err := h.mgr.AuthURL(r.Context(), redirectBase, providerID, state, nonce, verifier)
	if err != nil {
		// A configured provider whose discovery has not succeeded: the browser
		// is navigating, so land it on the login page with a message instead of
		// a raw JSON error. No error detail goes with it.
		if h.mgr.Status(providerID) != nil {
			w.Header().Set("Location", oidcUnavailableLocation)
			w.WriteHeader(http.StatusFound)
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	// Store state+nonce+verifier+redirectBase in a secure HttpOnly cookie so
	// the callback can verify them without any server-side session store.
	// redirectBase is round-tripped because the IdP requires the redirect_uri
	// in the token exchange to match the one used in the authorize request,
	// and we resolve it from the request rather than a static env var.
	flowVal, err := oidc.EncodeFlowState(h.flowSecret(r.Context()), providerID, state, nonce, verifier, redirectBase)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	flowName, flowPath := oidcFlowCookieName(r)
	http.SetCookie(w, &http.Cookie{
		Name:     flowName,
		Value:    flowVal,
		Path:     flowPath,
		HttpOnly: true,
		Secure:   cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   oidcFlowMaxAge,
	})

	http.Redirect(w, r, authURL, http.StatusFound)
}

// Callback completes the code exchange and issues a Bindery session cookie.
// GET /api/v1/auth/oidc/:provider/callback
func (h *OIDCHandler) Callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	providerID := chi.URLParam(r, "provider")
	if !oidcProviderIDRe.MatchString(providerID) {
		writeErr(w, http.StatusBadRequest, "invalid provider id")
		return
	}

	// Retrieve and validate the flow state cookie.
	//
	// Read by the ONE name this request's scheme mandates, never both. On an
	// HTTPS install the unprefixed name is not accepted as a fallback, and
	// that refusal is the entire protection: a sibling subdomain or a
	// plaintext hop can still plant `bindery_oidc_flow`, so honouring it here
	// would leave #2362 open while looking fixed.
	//
	// The cost is one failed login for anyone who was mid-flow across the
	// upgrade that introduced this. Their cookie carries the old name, the
	// callback does not see it, and they get "missing flow cookie" and press
	// the button again. A ten-minute window, one retry, in exchange for the
	// hole actually closing.
	flowName, flowPath := oidcFlowCookieName(r)
	flowCookie, err := r.Cookie(flowName)
	if err != nil {
		slog.Warn("oidc callback: no flow cookie under the expected name", // #nosec -- providerID validated by oidcProviderIDRe at handler entry
			"provider", providerID,
			"expected", flowName,
		)
		writeErr(w, http.StatusBadRequest, "missing flow cookie")
		return
	}
	fs, err := oidc.DecodeFlowState(h.flowSecrets(ctx), providerID, flowCookie.Value)
	if err != nil {
		// The signature, the expiry and the provider binding are all server-side
		// facts; the caller gets one message for all of them. The detail goes to
		// the log, where an operator can tell an upgrade-in-flight cookie
		// (ErrFlowStateUnsigned) apart from a tampered one.
		slog.Warn("oidc callback: flow state rejected", // #nosec -- providerID validated by oidcProviderIDRe at handler entry
			"provider", providerID,
			"error", err,
		)
		writeErr(w, http.StatusBadRequest, "invalid flow state")
		return
	}

	// Clear the flow cookie under the name in use, and also under the legacy
	// name and path. The second expiry is not redundant: a browser that still
	// holds a pre-upgrade `bindery_oidc_flow` would otherwise keep it for the
	// full ten minutes with nothing left that reads it, and a stale credential
	// nobody consumes is still a credential sitting in a browser.
	http.SetCookie(w, &http.Cookie{
		Name:     flowName,
		Value:    "",
		Path:     flowPath,
		HttpOnly: true,
		Secure:   cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	if flowName != oidcFlowCookie {
		http.SetCookie(w, &http.Cookie{
			Name:     oidcFlowCookie,
			Value:    "",
			Path:     "/api/v1/auth/oidc",
			HttpOnly: true,
			Secure:   cookieSecure(r),
			SameSite: http.SameSiteLaxMode,
			MaxAge:   -1,
		})
	}

	// Validate state parameter.
	if r.URL.Query().Get("state") != fs.State {
		writeErr(w, http.StatusBadRequest, "state mismatch")
		return
	}

	// Check for IdP error response.
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		desc := r.URL.Query().Get("error_description")
		// Strip CRLF from user-controlled query params before structured logging.
		slog.Warn("oidc callback: provider error", // #nosec -- providerID validated by oidcProviderIDRe at handler entry
			"error", sanitizeLog(errParam),
			"desc", sanitizeLog(desc),
			"provider", providerID,
		)
		writeErr(w, http.StatusUnauthorized, "oidc error from provider")
		return
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		writeErr(w, http.StatusBadRequest, "missing code")
		return
	}

	// Use the redirectBase pinned by /login when available — the IdP enforces
	// that the token-exchange redirect_uri matches the authorize redirect_uri.
	// Older flow cookies (pre-upgrade) may not have it; fall back to resolving
	// from the current request, which is correct for any deploy where the
	// proxy chain is stable across the two requests.
	redirectBase := fs.RedirectBase
	if redirectBase == "" {
		redirectBase = h.resolveBase(r)
	}
	claims, err := h.mgr.Exchange(ctx, redirectBase, providerID, code, fs.Nonce, fs.CodeVerifier)
	if err != nil {
		slog.Warn("oidc: token exchange failed", "provider", providerID, "error", err) // #nosec -- providerID validated by oidcProviderIDRe at handler entry
		writeErr(w, http.StatusUnauthorized, "token exchange failed")
		return
	}

	// Enforce the provider's AllowedGroups policy. When AllowedGroups is
	// configured (non-empty), a login is only admitted if the IdP's group
	// claim intersects it; an empty AllowedGroups means "allow all" and the
	// check is a no-op. This is fail-closed by design: if the IdP is not
	// sending a group claim, or sends a different group name than what is
	// configured, every login is rejected — the admin must fix the IdP scope
	// mapping or the configured group name.
	//
	// Read the operator-configured claim (BINDERY_OIDC_GROUP_CLAIM), the same
	// claim the admin-role sync below uses — not the literal "groups" claim
	// baked into claims.Groups. Pointing the group claim at a non-default name
	// otherwise made this policy compare against an always-empty slice, locking
	// every user out (or, with AllowedGroups unset, silently no-op).
	if cfg, ok := h.mgr.ProviderConfig(providerID); ok && len(cfg.AllowedGroups) > 0 {
		userGroups := oidc.GroupClaimValues(claims.Raw, h.oidcGroupClaim)
		if !oidc.GroupsAllowed(cfg.AllowedGroups, userGroups) {
			// Absent and present-but-unmatched are both rejections here, since
			// this policy is fail-closed on purpose, but they call for
			// different fixes and the operator has to be told which one they
			// are looking at (#2097).
			present := oidc.GroupClaimPresent(claims.Raw, h.oidcGroupClaim)
			slog.Warn("oidc: login rejected by AllowedGroups policy",
				"provider", providerID, // #nosec -- providerID validated by oidcProviderIDRe at handler entry
				"sub", sanitizeLog(claims.Sub),
				"claim_present", present,
				"user_groups", len(userGroups),
				"allowed_groups", strings.Join(cfg.AllowedGroups, ","),
			)
			if !present {
				writeErr(w, http.StatusForbidden,
					"access denied: the identity provider did not send a \""+h.oidcGroupClaim+"\" claim "+
						"in either the id_token or userinfo, so group membership cannot be checked "+
						"(add the claim to the provider's scope or claim mapping)")
				return
			}
			writeErr(w, http.StatusForbidden,
				"access denied: your account is not a member of an allowed group for this provider "+
					"(check the provider's allowed_groups setting)")
			return
		}
	}

	// 1. Look up by (issuer, sub)
	user, err := h.users.GetByOIDC(ctx, claims.Issuer, claims.Sub)
	if err != nil {
		slog.Error("oidc: user lookup failed", "error", err)
		writeErr(w, http.StatusInternalServerError, "user lookup failed")
		return
	}

	// 2. Email-link: try to match an existing user by email.
	//
	// SECURITY: only ever link by email when the IdP asserts the address is
	// verified (`email_verified == true`). Linking binds the OIDC
	// (issuer, sub) pair to an existing Bindery account — potentially an
	// admin account — so an unverified `email` claim is an account-takeover
	// vector: an attacker who can set an arbitrary unverified email at a
	// trusted IdP could otherwise claim a victim's account. If the email is
	// unverified (or the IdP omits `email_verified`), skip linking and fall
	// through to normal provisioning-by-subject below.
	if user == nil && h.oidcEmailLink && claims.Email != "" && !claims.EmailVerified {
		slog.Warn("oidc: skipping email-link for unverified email claim",
			"provider", providerID, // #nosec -- providerID validated by oidcProviderIDRe at handler entry
			"sub", sanitizeLog(claims.Sub),
			"reason", "IdP did not assert email_verified=true; falling through to subject-based provisioning")
	}
	if user == nil && h.oidcEmailLink && claims.Email != "" && claims.EmailVerified {
		byEmail, err := h.users.GetByEmail(ctx, claims.Email)
		if err != nil {
			slog.Error("oidc: email lookup failed", "error", err)
			writeErr(w, http.StatusInternalServerError, "user lookup failed")
			return
		}
		if byEmail != nil {
			if err := h.users.LinkOIDCSubject(ctx, byEmail.ID, claims.Issuer, claims.Sub); err != nil {
				slog.Error("oidc: link subject failed", "error", err)
				writeErr(w, http.StatusInternalServerError, "user link failed")
				return
			}
			slog.Info("oidc: linked existing user by email", "username", byEmail.Username, "email", claims.Email)
			user = byEmail
		}
	}

	// 3. Auto-provision or deny
	if user == nil {
		if !h.oidcAutoProvision {
			slog.Warn("oidc: unknown user and auto-provisioning disabled", "issuer", claims.Issuer, "sub", sanitizeLog(claims.Sub))
			writeErr(w, http.StatusForbidden, "access denied: account not provisioned")
			return
		}
		// Decide the provisioning role (issue #688). Start from the configured
		// default; the promote-first-OIDC-user fallback may upgrade it to admin.
		// The fallback is gated by SettingsRepo.SetIfAbsent on the
		// FirstAdminPromoted guard — only one concurrent first-time login can
		// win the race and become admin; any other simultaneous logins fall
		// back to the default role even when they all observed admins == 0.
		provisionRole := h.resolveProvisionRole(ctx)
		user, err = h.users.GetOrCreateByOIDC(ctx,
			claims.Issuer, claims.Sub,
			claims.PreferredUsername, claims.Email, claims.Name,
			provisionRole,
		)
		if err != nil {
			slog.Error("oidc: user provisioning failed", "error", err)
			writeErr(w, http.StatusInternalServerError, "user provisioning failed")
			return
		}
	}

	// 4. Group-claim role sync (issue #688). When BINDERY_OIDC_ADMIN_GROUP is
	// configured, the IdP is authoritative for the admin role on every login:
	// promote when the group is present, demote an admin when it is absent.
	// Membership decides admin and nothing else, so a non admin keeps the role
	// an admin gave them (see groupSyncRole).
	if h.oidcAdminGroup != "" {
		groups := oidc.GroupClaimValues(claims.Raw, h.oidcGroupClaim)
		// An absent claim is not a denial. Both the ID token and userinfo were
		// checked by now, so a claim still missing here means the IdP was never
		// configured to send it — not that this user is outside the admin
		// group. Demoting on that evidence takes an operator's own admin rights
		// away on their next login, and with local auth disabled locks them out
		// of their instance entirely (#2097). Leave the role alone and say why.
		if !oidc.GroupClaimPresent(claims.Raw, h.oidcGroupClaim) {
			slog.Warn("oidc: group claim absent, leaving role unchanged",
				"provider", providerID, // #nosec -- providerID validated by oidcProviderIDRe at handler entry
				"sub", sanitizeLog(claims.Sub),
				"group_claim", h.oidcGroupClaim,
				"admin_group", h.oidcAdminGroup,
				"hint", "the IdP is not sending this claim in the id_token or userinfo; check the scope and claim mapping")
		} else {
			want := groupSyncRole(user.Role, oidc.ContainsGroup(groups, h.oidcAdminGroup), h.oidcDefaultRole)
			if user.Role != want {
				if err := h.users.SetRoleUnguarded(ctx, user.ID, want); err != nil {
					slog.Error("oidc: group-claim role sync failed", "error", err, "user_id", user.ID)
					writeErr(w, http.StatusInternalServerError, "role sync failed")
					return
				}
				slog.Info("oidc: synced role from group claim",
					"username", user.Username, "from", user.Role, "to", want,
					"admin_group", h.oidcAdminGroup, "group_claim", h.oidcGroupClaim)
				user.Role = want
			}
		}
	}

	// Reuse the existing session issuance — OIDC sits in front of it.
	h.auth.issueSession(w, r, ctx, user.ID, true)
	// #nosec -- providerID validated by oidcProviderIDRe; user.Username from DB
	slog.Info("oidc: login successful", "provider", providerID, "username", user.Username)

	// Redirect to the UI root.
	http.Redirect(w, r, "/", http.StatusFound)
}

// groupSyncRole is the role a login's admin group membership leaves the user
// with, when BINDERY_OIDC_ADMIN_GROUP is set and the group claim is present:
//
//   - in the admin group: admin;
//   - not in it and currently admin: the configured default role, or user when
//     that default is itself admin, so leaving the group always demotes;
//   - otherwise: the current role, unchanged.
//
// The group grants admin and nothing below it. Before the requester role the
// rule was "in the group gives admin, otherwise user", which would have turned
// every requester into a full user at their next login.
func groupSyncRole(current string, inAdminGroup bool, defaultRole string) string {
	if inAdminGroup {
		return auth.RoleAdmin
	}
	if current != auth.RoleAdmin {
		return current
	}
	if defaultRole == auth.RoleAdmin || !auth.ValidRole(defaultRole) {
		return auth.RoleUser
	}
	return defaultRole
}

// resolveProvisionRole decides the role for a brand-new OIDC user (issue #688).
//
// It starts from the configured BINDERY_OIDC_DEFAULT_ROLE. The
// promote-first-OIDC-user fallback then upgrades the result to "admin" when ALL
// of the following hold:
//
//   - local auth is disabled (BINDERY_LOCAL_AUTH_ENABLED=false) — without it
//     there is no other path back into an admin-less instance;
//   - the DB currently has zero admin users — the lockout trap;
//   - the one-shot SettingOIDCFirstAdminPromoted guard has never been set —
//     so deleting every admin later does not silently re-promote.
//
// Any error reading the guard or counting admins is treated conservatively:
// the fallback does not fire and the configured default role is used.
func (h *OIDCHandler) resolveProvisionRole(ctx context.Context) string {
	role := h.oidcDefaultRole
	if !auth.ValidRole(role) {
		role = auth.RoleUser
	}
	if role == auth.RoleAdmin {
		return role // already admin; fallback would be a no-op
	}
	if h.localAuthEnabled {
		return role // local auth still offers a recovery path
	}
	admins, err := h.users.CountAdmins(ctx)
	if err != nil {
		slog.Warn("oidc: cannot count admins; skipping promote-first fallback", "error", err)
		return role
	}
	if admins != 0 {
		return role
	}
	// Atomically claim the promote-first slot. SetIfAbsent is an INSERT ON
	// CONFLICT DO NOTHING — exactly one concurrent first-time login wins; any
	// other simultaneous login that also saw admins == 0 loses here and falls
	// back to the default role. Without this, a TOCTOU race between the count
	// and the legacy Get+Set guard could promote two users to admin.
	won, err := h.settings.SetIfAbsent(ctx, SettingOIDCFirstAdminPromoted, "true")
	if err != nil {
		slog.Warn("oidc: cannot claim first-admin guard; skipping promote-first fallback", "error", err)
		return role
	}
	if !won {
		return role // another concurrent first-time login already claimed it
	}
	slog.Warn("oidc: promoting first OIDC user to admin — local auth disabled and no admin exists")
	return auth.RoleAdmin
}

// TestDiscovery probes <issuer>/.well-known/openid-configuration and returns
// the discovered metadata. The Settings UI exposes this as a "Test" button
// next to the issuer field so admins see DNS errors, TLS errors, 404s, and
// — most importantly — issuer-mismatch (where the IdP's discovered issuer
// differs from what the user entered, e.g. Authentik per-provider mode or
// Keycloak realm paths) before attempting a real login.
//
// On unreachable IdP / parse error / non-2xx, returns 200 with {ok:false,
// error:"..."} rather than HTTP-error so the UI can render the message
// inline; the request itself succeeded.
// POST /api/v1/auth/oidc/test-discovery
func (h *OIDCHandler) TestDiscovery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	issuer := strings.TrimSpace(req.Issuer)
	if issuer == "" {
		writeErr(w, http.StatusBadRequest, "issuer required")
		return
	}
	// SSRF guard: block loopback, link-local, and cloud-metadata destinations
	// so an admin (or anyone whose session leaks once) cannot use this admin
	// probe to fingerprint internal services or read AWS/Azure/DO metadata. The
	// default policy is LAN (RFC1918 still reachable for legitimate on-prem
	// IdPs); operators with stricter needs can keep the default, and operators
	// who intentionally point Bindery at a LAN IdP get the default behaviour
	// without further config. BINDERY_ALLOW_LAN_OIDC=true keeps the historical
	// behaviour where any URL the admin types is fetched verbatim, including
	// loopback, for users who run an OIDC provider on the Bindery host itself.
	var discoverOpts []oidc.DiscoverOption
	if !oidcAllowLAN() {
		policy := oidcDiscoveryPolicy()
		if err := httpsec.ValidateOutboundURL(issuer, policy); err != nil {
			// Mirror the handler's existing "report inline, don't surface as
			// HTTP error" contract: any failure that has the user-visible
			// shape of "we did not fetch the IdP" (unreachable, SSRF refusal,
			// scheme refusal) goes back as ok=false in the body so the Settings
			// UI can render the message next to the issuer field. The 400
			// branch is reserved for malformed input (e.g. empty issuer).
			writeOK(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		// Same policy is re-applied to every redirect hop inside Discover so an
		// attacker can't bounce the request from a public URL into a private one.
		discoverOpts = append(discoverOpts, oidc.DiscoverPolicy(policy))
	}
	doc, err := oidc.Discover(r.Context(), issuer, discoverOpts...)
	if err != nil {
		writeOK(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeOK(w, map[string]any{
		"ok":              true,
		"issuer_mismatch": strings.TrimRight(doc.Issuer, "/") != strings.TrimRight(issuer, "/"),
		"discovered":      doc,
	})
}

// GetRedirectBase returns the public-facing base URL Bindery will use as
// the prefix for OIDC callback URLs, resolved from the current request. The
// Settings UI uses this to render a live preview of the redirect URI so
// admins can copy-paste it into their IdP without constructing it manually —
// the #1 source of redirect_uri_mismatch errors.
// GET /api/v1/auth/oidc/redirect-base
func (h *OIDCHandler) GetRedirectBase(w http.ResponseWriter, r *http.Request) {
	writeOK(w, map[string]any{
		"base":          h.resolveBase(r),
		"callback_path": oidc.CallbackPath("{id}"),
		// configured is true when BINDERY_OIDC_REDIRECT_BASE_URL was explicitly
		// set. When false, the base URL is derived from request headers (forwarded
		// or Host) and the UI should warn that the value shown may differ from
		// what the IdP actually receives.
		"configured": h.baseConfigured,
	})
}

// providerWithStatus pairs the public config of a configured provider with
// its current runtime status (loaded vs failed-discovery). Status is decided
// from the in-memory manager state, not the DB — a provider configured in the
// DB but missing from the manager is "failed" and unusable for login until it
// recovers (see Manager.Start).
type providerWithStatus struct {
	oidc.ProviderPublicConfig
	// ClientSecretFromEnv is true when BINDERY_OIDC_<ID>_CLIENT_SECRET supplies
	// the secret. ClientSecretEnvVar names that variable. Neither carries the
	// value.
	ClientSecretFromEnv bool   `json:"client_secret_from_env"`
	ClientSecretEnvVar  string `json:"client_secret_env_var"`
	// ClientSecretIssuerBound is true when BINDERY_OIDC_<ID>_ISSUER fixes the
	// issuer the environment secret may be used with.
	ClientSecretIssuerBound  bool         `json:"client_secret_issuer_bound"`
	ClientSecretIssuerEnvVar string       `json:"client_secret_issuer_env_var"`
	Status                   *oidc.Status `json:"status,omitempty"`
}

// publicProvider is what GET /auth/oidc/providers shows a caller who is not an
// admin, which includes the signed out login page. It carries what the login
// buttons need (id, name, and whether discovery worked) plus the non-secret
// identifiers that already appear in the authorize redirect. It deliberately
// has no allowed_groups and no discovery error text or timestamp: the error is
// a raw lookup or connect failure that can name internal hosts and resolver
// addresses, and the group list describes the operator's directory.
type publicProvider struct {
	ID       string                `json:"id"`
	Name     string                `json:"name"`
	Issuer   string                `json:"issuer"`
	ClientID string                `json:"client_id"`
	Scopes   []string              `json:"scopes"`
	Status   *publicProviderStatus `json:"status,omitempty"`
}

type publicProviderStatus struct {
	State string `json:"state"`
}

// GetProviders returns the configured OIDC provider list with a per-provider
// runtime status block. The route is public so the login page can draw its
// buttons, so what a caller sees depends on who they are: an admin (session,
// API key, or an auth mode that admits them as the install's admin) gets the
// full view for the settings screen, everyone else gets publicProvider. Never
// any secret.
// GET /api/v1/auth/oidc/providers
func (h *OIDCHandler) GetProviders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s, _ := h.settings.Get(ctx, SettingOIDCProviders)
	if s == nil || s.Value == "" {
		writeOK(w, []any{})
		return
	}
	ps, err := oidc.ParseProviders(s.Value)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	// Reading the list (the login page does) nudges failed providers. It does
	// not wait for discovery, and it is single flight and rate limited.
	h.mgr.RetryFailed()
	if !h.callerIsAdmin(r) {
		out := make([]publicProvider, 0, len(ps))
		for _, p := range ps {
			pub := publicProvider{ID: p.ID, Name: p.Name, Issuer: p.Issuer, ClientID: p.ClientID, Scopes: p.Scopes}
			if st := h.mgr.Status(p.ID); st != nil {
				pub.Status = &publicProviderStatus{State: st.State}
			}
			out = append(out, pub)
		}
		writeOK(w, out)
		return
	}
	out := make([]providerWithStatus, 0, len(ps))
	for _, p := range ps {
		out = append(out, providerWithStatus{
			ProviderPublicConfig: p.Public(),
			ClientSecretFromEnv:  oidc.ClientSecretFromEnv(p.ID),
			ClientSecretEnvVar:   oidc.EnvClientSecretVar(p.ID),

			ClientSecretIssuerBound:  oidc.IssuerBound(p.ID),
			ClientSecretIssuerEnvVar: oidc.EnvIssuerVar(p.ID),
			Status:                   h.mgr.Status(p.ID),
		})
	}
	writeOK(w, out)
}

// callerIsAdmin reports whether the request acts as an admin on a route the
// auth middleware lets through before it resolves the API key or the mode
// grant. The role is stamped for a session or proxy identity; the mode grant
// (disabled, local-only) and a valid API key are checked here because the
// middleware returns early on public paths without stamping them.
func (h *OIDCHandler) callerIsAdmin(r *http.Request) bool {
	if requestHasAdminSemantics(r, h.settings) {
		return true
	}
	key := r.Header.Get("X-Api-Key")
	if key == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		key = r.URL.Query().Get("apikey")
	}
	if key == "" {
		return false
	}
	stored, _ := h.settings.Get(r.Context(), SettingAuthAPIKey)
	return stored != nil && stored.Value != "" && subtle.ConstantTimeCompare([]byte(key), []byte(stored.Value)) == 1
}

// SetProviders stores the OIDC providers config and reloads the manager.
// PUT /api/v1/auth/oidc/providers
func (h *OIDCHandler) SetProviders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Each entry is decoded twice: into the struct, and as raw keys, because
	// the struct cannot tell an omitted allowed_groups from an empty one.
	var rawItems []json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&rawItems); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	incoming := make([]oidc.ProviderConfig, len(rawItems))
	groupsSent := make([]bool, len(rawItems))
	for i, item := range rawItems {
		keys := map[string]json.RawMessage{}
		if err := json.Unmarshal(item, &incoming[i]); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body")
			return
		}
		if err := json.Unmarshal(item, &keys); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body")
			return
		}
		v, ok := keys["allowed_groups"]
		groupsSent[i] = ok && strings.TrimSpace(string(v)) != "null"
	}

	// Load existing providers so we can preserve secrets not re-submitted.
	var existing []oidc.ProviderConfig
	if s, _ := h.settings.Get(ctx, SettingOIDCProviders); s != nil && s.Value != "" {
		var perr error
		existing, perr = oidc.ParseProviders(s.Value)
		if perr != nil {
			slog.Warn("auth_oidc: parse providers", "error", perr)
		}
	}
	existingByID := make(map[string]oidc.ProviderConfig, len(existing))
	for _, e := range existing {
		existingByID[e.ID] = e
	}

	// A provider's secret may come from BINDERY_OIDC_<ID>_CLIENT_SECRET, so two
	// ids must never map to the same variable: otherwise a provider added
	// with a look-alike id and another issuer would be sent the real secret.
	// The payload replaces the whole set, so it is the final state to check.
	seenVars := make(map[string]string, len(incoming))
	for _, p := range incoming {
		if _, saved := existingByID[p.ID]; !saved && !oidcProviderIDRe.MatchString(p.ID) {
			writeErr(w, http.StatusBadRequest, "provider id must be 1 to 32 characters of a-z, 0-9, _ or -: "+sanitizeLog(p.ID))
			return
		}
		if !oidc.EnvClientSecretVarUsable(p.ID) {
			writeErr(w, http.StatusBadRequest, "provider id needs at least one letter or digit: "+sanitizeLog(p.ID))
			return
		}
		v := oidc.EnvClientSecretVar(p.ID)
		if other, dup := seenVars[v]; dup {
			writeErr(w, http.StatusBadRequest, "provider ids "+sanitizeLog(other)+" and "+sanitizeLog(p.ID)+" would share the client secret variable "+v+"; use ids that differ in letters or digits")
			return
		}
		seenVars[v] = p.ID
		// A secret bound to an issuer with BINDERY_OIDC_<ID>_ISSUER can only
		// ever be used against that issuer. Refuse any save, new provider or
		// edit, that points the id somewhere else, so the secret cannot be
		// redirected by an admin session.
		if !oidc.IssuerMatchesBound(p.ID, p.Issuer) {
			writeErr(w, http.StatusBadRequest, "issuer for provider "+sanitizeLog(p.ID)+" is fixed by "+oidc.EnvIssuerVar(p.ID)+"; change that variable to use another issuer")
			return
		}
	}

	// Merge: preserve existing secret when incoming secret is empty.
	merged := make([]oidc.ProviderConfig, 0, len(incoming))
	for i, p := range incoming {
		if prev, ok := existingByID[p.ID]; ok {
			// A saved provider sent back without its issuer or client id is
			// a client that rebuilt the array from partial data, which is how
			// the Settings screen once wiped every provider but the one it
			// touched. Refuse it rather than store a provider that can no
			// longer log anyone in. One already stored blank may still be
			// sent back blank.
			if (strings.TrimSpace(prev.Issuer) != "" && strings.TrimSpace(p.Issuer) == "") ||
				(strings.TrimSpace(prev.ClientID) != "" && strings.TrimSpace(p.ClientID) == "") {
				writeErr(w, http.StatusBadRequest, "issuer and client_id cannot be cleared on a saved provider: "+p.ID)
				return
			}
			// The stored secret was issued by the stored issuer. Never carry
			// it over to another one: a new issuer needs its own secret.
			if p.ClientSecret == "" && !oidc.ClientSecretFromEnv(p.ID) && strings.TrimSpace(p.Issuer) != strings.TrimSpace(prev.Issuer) {
				writeErr(w, http.StatusBadRequest, "client_secret required when the issuer changes: "+p.ID)
				return
			}
			// Fail closed on the login filter: a client that never saw the
			// groups (the provider list a non admin gets has none) must not
			// clear them by leaving the key out. Only an explicit [] clears.
			if !groupsSent[i] {
				p.AllowedGroups = prev.AllowedGroups
			}
		}
		if oidc.ClientSecretFromEnv(p.ID) {
			// The secret comes from the environment, so nothing the client
			// sent is stored. A value already in the database is left as it
			// is (the environment wins on read, and removing the variable
			// falls back to it); a new provider is stored with no secret.
			// If the issuer changed, that stored secret belongs to the old
			// issuer, so it is cleared rather than left to be used against
			// the new one once the variable goes away.
			prev, saved := existingByID[p.ID]
			if saved && strings.TrimSpace(p.Issuer) == strings.TrimSpace(prev.Issuer) {
				p.ClientSecret = prev.ClientSecret
			} else {
				p.ClientSecret = ""
			}
		} else if p.ClientSecret == "" {
			prev, ok := existingByID[p.ID]
			if !ok {
				writeErr(w, http.StatusBadRequest, "client_secret required for new provider: "+p.ID)
				return
			}
			p.ClientSecret = prev.ClientSecret
		}
		merged = append(merged, p)
	}

	raw, err := json.Marshal(merged) // #nosec G117 -- persisted server-side only, never returned via API (see ProviderPublicConfig split)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if err := h.settings.Set(ctx, SettingOIDCProviders, string(raw)); err != nil {
		writeServerError(w, r, err)
		return
	}
	// Reload async so the HTTP response isn't delayed by discovery. Anchor
	// on the lifetime ctx so the goroutine cancels cleanly on shutdown,
	// rather than letting the discovery roundtrip complete against a process
	// that's about to exit. The request ctx is intentionally dropped, since
	// it would cancel as soon as the HTTP response is written.
	reloadCtx := h.bgCtx()
	go func() {
		h.mgr.Reload(reloadCtx, merged)
	}()
	writeOK(w, map[string]any{"ok": true, "count": len(merged)})
}

// cookieSecure mirrors the issueSession() logic in auth.go: respect
// BINDERY_COOKIE_SECURE env var, fall back to detecting TLS/proxy.
// G402 is excluded project-wide in security.yml (gosec -exclude=G402) because
// the Secure attribute is intentionally conditional on deployment mode.
func cookieSecure(r *http.Request) bool {
	switch CookieSecureMode() {
	case "always":
		return true
	case "never":
		return false
	default:
		return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	}
}

// sanitizeLog strips CR/LF from user-controlled strings before they reach
// log sinks, preventing CRLF log-injection even in structured loggers.
func sanitizeLog(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "\n", " ")
}

// oidcAllowLAN reports whether the operator has opted out of the SSRF guard
// on the OIDC discovery probe via BINDERY_ALLOW_LAN_OIDC. Setting this to
// "1" or "true" (case-insensitive) restores the historical behaviour where
// any URL the admin types is fetched verbatim, including loopback and other
// destinations a hardened deploy would normally refuse. The escape hatch
// exists for users who run an OIDC provider on the Bindery host itself.
func oidcAllowLAN() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("BINDERY_ALLOW_LAN_OIDC")))
	return v == "1" || v == "true"
}

// oidcDiscoveryPolicy returns the SSRF policy applied to the OIDC discovery
// probe and to redirects followed by the discovery client. PolicyLAN is the
// default: it blocks loopback, link-local, and cloud-metadata, but allows
// RFC1918 destinations so an on-prem Keycloak/Authentik on a LAN IP keeps
// working. Stricter setups can run with the LAN-side IdP unreachable from
// the Bindery host.
func oidcDiscoveryPolicy() httpsec.Policy {
	return httpsec.PolicyLAN
}
