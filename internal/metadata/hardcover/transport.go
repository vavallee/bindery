package hardcover

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/useragent"
)

// --- GraphQL transport ---

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

type gqlError struct {
	Message    string         `json:"message"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

// query sends one GraphQL request, paced and retried by the shared throttle.
//
// Every Hardcover call in this package funnels through here, which is why the
// rate-limit handling lives at this level rather than at the four call sites
// #2075 reported: search authors, search series, get series catalog and get
// book by ISBN are one defect, not four.
//
// Retries need no backoff of their own. A rejection calls throttle.penalize,
// which pushes the shared "next allowed" time out by the server's own hint, so
// the wait at the top of the next iteration already sleeps for exactly as long
// as Hardcover asked — and so does every other goroutine queued behind it,
// which a per-request backoff would not achieve.
func (c *Client) query(ctx context.Context, q string, vars map[string]any, out interface{}) error {
	if !selectsCachedTags(q) {
		return c.queryOnce(ctx, q, vars, out)
	}
	if c.tagsGate.skipping() {
		return c.queryOnce(ctx, withoutCachedTags(q), vars, out)
	}
	err := c.queryOnce(ctx, q, vars, out)
	if !isCachedTagsRejection(err) {
		return err
	}
	// Hardcover rejected cached_tags (removed, renamed, or the path argument
	// refused). Ask again without it, once, and leave it out for a day. The
	// books then carry no cached_tags, which toBook reads as "genres unknown".
	c.tagsGate.trip(err)
	return c.queryOnce(ctx, withoutCachedTags(q), vars, out)
}

// queryOnce sends q as given; query decides whether cached_tags is in it.
func (c *Client) queryOnce(ctx context.Context, q string, vars map[string]any, out interface{}) error {
	body, err := json.Marshal(gqlRequest{Query: q, Variables: vars})
	if err != nil {
		return err
	}

	var lastErr error
	// Pin credentials for the whole operation: response headers must update
	// the same token's hold that admitted the request, even during rotation.
	bound := c.WithToken(c.authorizationToken(ctx))
	c = bound
	for attempt := 0; attempt <= hardcoverMaxRetries; attempt++ {
		if err := c.CheckQuota(ctx); err != nil {
			return err
		}
		if err := c.pacer().wait(ctx); err != nil {
			if errors.Is(err, errThrottled) {
				if lastErr != nil {
					return lastErr
				}
				return rateLimited(err)
			}
			return err
		}

		if err := c.CheckQuota(ctx); err != nil {
			return err
		}
		status, header, raw, doErr := c.roundTrip(ctx, body)
		if err := c.dailyQuota.observe(ctx, c.token, header); err != nil {
			return err
		}
		if status == http.StatusTooManyRequests {
			if err := c.CheckQuota(ctx); err != nil {
				return err
			}
		}
		if doErr != nil {
			// A cancelled or expired context is never worth retrying, and
			// neither is the last attempt.
			if ctx.Err() != nil || attempt == hardcoverMaxRetries {
				return doErr
			}
			lastErr = doErr
			continue
		}

		if rejected := tokenRejectionError(status, raw); rejected != nil {
			// Every later call with this token would get the same answer, so
			// record it and let every caller stop instead of asking per row.
			return c.dailyQuota.rejectToken(ctx, c.token, rejected)
		}
		if status == http.StatusOK {
			// Hardcover accepted the token (whatever the GraphQL layer says
			// next), so a hold left by an earlier rejection is stale.
			if err := c.dailyQuota.clearRejected(ctx, c.token); err != nil {
				slog.Warn("clear Hardcover rejected token hold", "error", err)
			}
		}
		if status != http.StatusOK {
			statusErr := classifyHTTPError(status, raw)
			if status >= http.StatusInternalServerError {
				statusErr = serverUnavailable(statusErr)
			}
			if !isRetryableStatus(status) {
				return statusErr
			}
			hint, ok := parseRetryAfterHeader(header.Get("Retry-After"))
			if !ok {
				hint, _ = parseRetryHint(statusErr.Error())
			}
			c.pacer().penalize(hint)
			if status == http.StatusTooManyRequests {
				statusErr = rateLimited(statusErr)
			}
			if attempt == hardcoverMaxRetries {
				return statusErr
			}
			slog.Debug("hardcover rate limited, retrying",
				"status", status, "attempt", attempt+1, "hint", hint, "error", statusErr)
			lastErr = statusErr
			continue
		}

		// Classify the envelope before telling the pacer anything. GraphQL
		// reports application failures as a 200 with an errors array, and
		// succeed is the input to the rate control loop, not a transport
		// counter: feeding it a refusal decays pacing that earlier refusals
		// set up (#2791).
		var envelope struct {
			Errors []gqlError `json:"errors"`
		}
		if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Errors) > 0 {
			gqlErr := fmt.Errorf("GraphQL: %s", httpsec.RedactSecrets(formatGraphQLErrors(envelope.Errors)))
			if !isRateLimitGraphQL(envelope.Errors) {
				// Answered, but not healthy: neither a success nor a refusal.
				return &graphQLError{errs: envelope.Errors, msg: gqlErr.Error()}
			}
			// A refusal delivered as a 200 is still a refusal: penalise and
			// retry it exactly as a 429.
			hint, _ := parseRetryHint(gqlErr.Error())
			c.pacer().penalize(hint)
			gqlErr = rateLimited(gqlErr)
			if attempt == hardcoverMaxRetries {
				return gqlErr
			}
			slog.Debug("hardcover rate limited, retrying",
				"status", status, "attempt", attempt+1, "hint", hint, "error", gqlErr)
			lastErr = gqlErr
			continue
		}
		c.pacer().succeed()
		return json.Unmarshal(raw, out)
	}
	// Unreachable: the final iteration always returns. Kept so the compiler
	// does not have to prove it.
	return lastErr
}

// roundTrip performs one request and reads the response, returning the status,
// headers and body separately so query can decide what to do with them.
func (c *Client) roundTrip(ctx context.Context, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, graphqlURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", useragent.Get())
	if token := c.authorizationToken(ctx); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	limit := int64(hardcoverSuccessResponseBodyLimit)
	if resp.StatusCode != http.StatusOK {
		limit = hardcoverErrorResponseBodyLimit
	}
	// Deliberately NOT draining the remainder before close. The OpenLibrary
	// client does, so a retry can reuse the pooled connection, but here the
	// read caps are a security property with tests pinning the exact byte
	// count (an upstream error page is attacker-influenced and arbitrarily
	// large). Retries are seconds apart under the pacing above rather than
	// immediate, so redialling on the rare retry is the cheaper trade.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, raw, nil
}

// pacer returns the throttle this client shares with every other client for
// the same Hardcover account. Every constructor attaches defaultThrottle, so
// a nil throttle means a zero-value Client, which only in-package tests build;
// those run unpaced, and every throttle method is nil-safe to make that work
// without a branch at each call site. Deliberately NOT falling back to
// defaultThrottle here: doing so would let one test's rate-limit case pace
// every later test in the package through shared process state.
func (c *Client) pacer() *throttle {
	if c == nil {
		return nil
	}
	return c.throttle
}

func (c *Client) authorizationToken(ctx context.Context) string {
	if c.tokenSource != nil {
		if token := NormalizeAPIToken(c.tokenSource(ctx)); token != "" {
			return token
		}
	}
	return NormalizeAPIToken(c.token)
}

// hcErrorEnvelope is the JSON body Hardcover returns when its edge rejects a
// request before the GraphQL layer sees it, for example
// {"error":"invalid_token","error_description":"Invalid or expired token"} for
// a bad token, or a bare {"error":"ilike and related operations are not
// permitted on this server."} for a rejected query operator. Errors carries the
// GraphQL envelope for the rare non-200 that still answers in GraphQL's shape.
type hcErrorEnvelope struct {
	Error            string     `json:"error"`
	ErrorDescription string     `json:"error_description"`
	Message          string     `json:"message"`
	Errors           []gqlError `json:"errors"`
}

// detail picks the most specific human-readable text the envelope carries, in
// descending order of usefulness, sanitised for inclusion in an error message.
func (e hcErrorEnvelope) detail() string {
	for _, candidate := range []string{e.ErrorDescription, e.Message, e.Error} {
		if d := sanitizeErrorDetail(candidate); d != "" {
			return d
		}
	}
	if len(e.Errors) > 0 {
		return sanitizeErrorDetail(formatGraphQLErrors(e.Errors))
	}
	return ""
}

// classifyHTTPError turns a non-200 Hardcover response into something an
// operator can act on. Until #2128 the body was pasted into the message
// verbatim, so a Hardcover outage rendered its HTML error page into the
// Settings UI and read like a token problem. Three cases matter: the token was
// rejected, the body is a structured JSON error worth quoting, and everything
// else (HTML error page, plain text, empty), which is reported as an upstream
// failure without echoing a single byte of it.
func classifyHTTPError(status int, raw []byte) error {
	envelope, parsed := parseHardcoverError(raw)
	detail := envelope.detail()
	switch {
	case isTokenRejection(status, envelope, parsed):
		if detail != "" {
			return fmt.Errorf("token rejected (HTTP %d: %s)", status, detail)
		}
		return fmt.Errorf("token rejected (HTTP %d), check the Hardcover API token in Settings", status)
	case detail != "":
		return fmt.Errorf("HTTP %d: %s", status, detail)
	case parsed:
		return fmt.Errorf("HTTP %d (upstream returned a JSON error with no description, so this is a Hardcover-side failure rather than a token problem)", status)
	case len(bytes.TrimSpace(raw)) == 0:
		return fmt.Errorf("HTTP %d (upstream returned an empty response body, so this is a Hardcover-side failure rather than a token problem)", status)
	default:
		return fmt.Errorf("HTTP %d (upstream returned a non-JSON response, likely an error page, so this is a Hardcover-side failure rather than a token problem)", status)
	}
}

// tokenRejectionError returns the classified "token rejected" error when the
// response means Hardcover refused the credential itself, else nil. It is narrower than
// isTokenRejection on purpose: that classifier words an error for the user, this
// one starts a pause for every call, so it only takes the answers that no
// change to the query could fix. 401 counts. A 403 counts only when its body
// is an authentication failure (invalid_token, unauthorized, invalid_grant, or
// the "Unable to verify token" text), not insufficient_scope, access_denied or
// invalid_request, which can describe the one query. 5xx never counts.
func tokenRejectionError(status int, raw []byte) error {
	envelope, parsed := parseHardcoverError(raw)
	if !isTokenRejection(status, envelope, parsed) {
		return nil
	}
	if status == http.StatusUnauthorized && !parsed && len(bytes.TrimSpace(raw)) > 0 {
		// Hardcover answers a bad token with a JSON body (invalid_token). A 401
		// carrying an HTML or plain text page came from something in front of
		// it, a proxy or a CDN, which says nothing about the token. Pausing on
		// it would lock a valid token out for an hour, so it stays an ordinary
		// failed call.
		return nil
	}
	if status == http.StatusForbidden {
		switch strings.ToLower(strings.TrimSpace(envelope.Error)) {
		case "invalid_request", "access_denied", "insufficient_scope":
			return nil
		}
	}
	return classifyHTTPError(status, raw)
}

// parseHardcoverError decodes the error envelope, reporting whether the body
// was a JSON object at all. A truncated or non-JSON body (an HTML error page
// being the case that prompted #2128) reports false, and the caller then says
// what happened instead of quoting it.
func parseHardcoverError(raw []byte) (hcErrorEnvelope, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return hcErrorEnvelope{}, false
	}
	var envelope hcErrorEnvelope
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return hcErrorEnvelope{}, false
	}
	return envelope, true
}

// isTokenRejection reports whether the response blames the credential rather
// than the query or the server. 401 always does. 403 only counts when the body
// carries an auth error: Hardcover also answers 403 for query operators it
// refuses (see authorContributionFilter), which no token change fixes.
func isTokenRejection(status int, envelope hcErrorEnvelope, parsed bool) bool {
	if status == http.StatusUnauthorized {
		return true
	}
	if status != http.StatusForbidden || !parsed {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(envelope.Error)) {
	case "invalid_token", "invalid_request", "invalid_grant", "unauthorized", "access_denied", "insufficient_scope":
		return true
	}
	// Unknown 403 codes still count when the text names the credential *and*
	// rejects it, which is how Hardcover phrases an unauthenticated request
	// ({"error":"Unable to verify token"}). Naming the token is not enough on
	// its own: "Token bucket exhausted, retry after 30s" is a rate limit, and
	// telling the operator to reissue a working token would send them the
	// wrong way.
	detail := strings.ToLower(envelope.detail())
	if !strings.Contains(detail, "token") {
		return false
	}
	for _, rejection := range []string{"invalid", "expired", "unable to verify", "not associated", "unauthori", "forbidden", "revoked", "missing"} {
		if strings.Contains(detail, rejection) {
			return true
		}
	}
	return false
}

// sanitizeErrorDetail makes upstream text safe to quote back: secrets redacted,
// collapsed onto one line, angle brackets dropped so markup smuggled into a
// JSON field cannot reach the UI, and hard-capped.
func sanitizeErrorDetail(s string) string {
	s = strings.Join(strings.Fields(httpsec.RedactSecrets(s)), " ")
	s = strings.Map(func(r rune) rune {
		if r == '<' || r == '>' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > hardcoverErrorDetailLimit {
		s = strings.TrimSpace(strings.ToValidUTF8(s[:hardcoverErrorDetailLimit], "")) + "…"
	}
	return s
}

func formatGraphQLErrors(errors []gqlError) string {
	if len(errors) == 0 {
		return "unknown error"
	}
	parts := make([]string, 0, min(len(errors), 3))
	for _, gqlErr := range errors {
		msg := strings.TrimSpace(gqlErr.Message)
		if msg == "" {
			msg = "unknown error"
		}
		if code, ok := gqlErr.Extensions["code"].(string); ok && code != "" {
			msg += " (" + code + ")"
		}
		parts = append(parts, msg)
		if len(parts) == 3 {
			break
		}
	}
	return strings.Join(parts, "; ")
}
