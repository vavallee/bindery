// Package httpsec provides outbound-URL validation to prevent SSRF attacks.
package httpsec

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

// Policy controls which destinations are permitted for outbound requests.
type Policy int

const (
	// PolicyStrict blocks loopback, RFC1918, link-local, cloud-metadata, and
	// IPv6 ULA. Appropriate for webhooks that leave the local network.
	PolicyStrict Policy = iota

	// PolicyLAN blocks only loopback, link-local, and cloud-metadata.
	// RFC1918 addresses are allowed so homelabs can target LAN services
	// (indexers, download clients, ntfy).
	PolicyLAN

	// PolicyLANLoopback is PolicyLAN plus loopback (127.0.0.0/8, ::1). It is the
	// least restrictive policy and still blocks link-local and cloud metadata.
	// Use it ONLY for admin-configured infrastructure URLs the operator types
	// themselves (download clients, indexers, Prowlarr, the Calibre plugin / ABS
	// base URLs). Reaching a co-located service over loopback is the normal case
	// under `network_mode: host` or when the companion binds to 127.0.0.1, and
	// these endpoints are admin-only + CSRF-gated, so the loopback block bought
	// ~no security while breaking a legitimate topology. Never use this for URLs
	// influenced by untrusted input (cover/image proxy, webhooks) — those keep
	// PolicyStrict / PolicyLAN.
	PolicyLANLoopback

	// PolicyService is PolicyLANLoopback for admin-typed service URLs, with one
	// optional extra: when BINDERY_ALLOW_LINK_LOCAL_SERVICES is truthy it also
	// permits link-local (169.254/16, fe80::/10), for rootless Podman with
	// pasta, where the host is only reachable at 169.254.1.2 (#2036). Cloud
	// metadata addresses stay refused either way. Use it ONLY for the URLs an
	// operator types into a settings form (indexers, Prowlarr, download client
	// control endpoints, Audiobookshelf, Grimmory, the Calibre plugin). Data
	// chosen by a remote party (indexer download links, covers, webhooks) keeps
	// its own policy and never sees link-local.
	PolicyService
)

// LinkLocalServicesEnvVar is the opt-in that lets PolicyService reach
// link-local addresses.
const LinkLocalServicesEnvVar = "BINDERY_ALLOW_LINK_LOCAL_SERVICES"

// Resolver abstracts net.LookupIP so tests can inject a fake resolver without
// hitting real DNS.
type Resolver interface {
	LookupIP(host string) ([]net.IP, error)
}

// netResolver delegates to the standard library with a bounded context.
type netResolver struct{}

func (netResolver) LookupIP(host string) ([]net.IP, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// defaultResolver is the live resolver used in production.
var defaultResolver Resolver = netResolver{}

// linkLocalServicesAllowed reports whether the operator opted in to link-local
// service URLs. Read on every check so the dial guard and the save-time
// validation can never disagree.
func linkLocalServicesAllowed() bool { return envIsTruthy(LinkLocalServicesEnvVar) }

// LinkLocalServicesEnabled reports whether the operator turned the opt-in on.
func LinkLocalServicesEnabled() bool { return linkLocalServicesAllowed() }

// cloudMetadataHosts lists well-known metadata endpoints that must never be
// reachable from a webhook, regardless of policy.
var cloudMetadataHosts = map[string]bool{
	"metadata.google.internal": true,
}

// ErrNotAllowed matches (errors.Is) a refusal by the address policy, whether
// it comes from the check at validation or at connect time. A URL that does
// not parse and a failed DNS lookup are not refusals and do not match.
var ErrNotAllowed = errors.New("url not allowed by policy")

type notAllowed string

func (e notAllowed) Error() string { return string(e) }

// Is makes every policy refusal match ErrNotAllowed.
func (e notAllowed) Is(target error) bool { return target == ErrNotAllowed }

// ValidateOutboundURL returns an error if raw should not be fetched under
// policy. It rejects non-http/https schemes, cloud-metadata hostnames, and
// (depending on policy) private / loopback IP ranges. All A/AAAA records for
// the hostname are resolved and checked — this defeats DNS rebinding attacks
// where a hostname initially resolves to a public IP but later flips to a
// private one.
func ValidateOutboundURL(raw string, policy Policy) error {
	return validateWithResolver(raw, policy, defaultResolver)
}

func validateWithResolver(raw string, policy Policy, r Resolver) error {
	u, err := url.Parse(raw)
	if err != nil {
		// Redact before wrapping: fmt.Errorf formats the message now, so a
		// later RedactURLError on the result could not reach the URL inside.
		return fmt.Errorf("url not allowed: invalid url: %w", RedactURLError(err))
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return notAllowed("url not allowed: scheme must be http or https")
	}

	host := u.Hostname()
	if host == "" {
		return notAllowed("url not allowed: missing host")
	}

	// Reject cloud-metadata hostnames before attempting DNS resolution.
	if cloudMetadataHosts[strings.ToLower(host)] {
		return notAllowed("url not allowed: points to cloud metadata endpoint")
	}

	// If host is already an IP literal, validate it directly; otherwise resolve
	// all A/AAAA records (defeats DNS rebinding by checking every returned IP).
	if ip := net.ParseIP(host); ip != nil {
		return checkIP(ip, policy)
	}

	ips, err := r.LookupIP(host)
	if err != nil {
		// On lookup failure, reject rather than allow (fail-closed).
		return fmt.Errorf("url not allowed: dns lookup failed: %w", err)
	}
	for _, ip := range ips {
		if err := checkIP(ip, policy); err != nil {
			return err
		}
	}
	return nil
}

// testAllowLoopback opts the loopback check out of "always blocked" status,
// scoped by AllowLoopbackForTests. Never set in production — the call sites
// for outbound fetches (notifications, indexers, NZB fetch) all rely on
// loopback being rejected to prevent SSRF against the Bindery host itself.
var testAllowLoopback bool

// AllowLoopbackForTests permits loopback addresses through ValidateOutboundURL
// for the lifetime of the returned cleanup. Tests that need to point a
// guarded outbound call at an httptest.NewServer (which binds 127.0.0.1) use
// this; production code must never call it. Idiomatic use:
//
//	defer httpsec.AllowLoopbackForTests()()
//
// Not safe for t.Parallel: the flag is package-global. Sequential tests are
// fine, including subtests, since each call snapshots and restores.
func AllowLoopbackForTests() func() {
	prev := testAllowLoopback
	testAllowLoopback = true
	return func() { testAllowLoopback = prev }
}

// checkIP returns an error if ip is in a range forbidden by policy.
func checkIP(ip net.IP, policy Policy) error {
	// Unmap IPv4-mapped IPv6 (e.g. ::ffff:127.0.0.1 → 127.0.0.1) so the
	// IPv4 range checks below apply regardless of how the kernel returns them.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}

	// Always blocked: the unspecified address (0.0.0.0, ::). It is never a
	// valid destination, and on Linux a connect to 0.0.0.0 targets loopback —
	// so without this it bypasses the loopback block under every policy,
	// including PolicyStrict (image proxy / notifier) and PolicyLANLoopback.
	if ip.IsUnspecified() {
		return notAllowed("url not allowed: points to unspecified address")
	}

	// Loopback is blocked except under PolicyLANLoopback (admin-configured
	// infrastructure URLs, where reaching a co-located service over 127.0.0.1 is
	// the intended, normal case) or when explicitly allowed for tests via
	// AllowLoopbackForTests (never opt in from production code).
	if ip.IsLoopback() && policy != PolicyLANLoopback && policy != PolicyService && !testAllowLoopback {
		return notAllowed("url not allowed: points to loopback address")
	}

	// Blocked: link-local (169.254/16, fe80::/10). The one exception is the
	// admin-typed service class when the operator opted in; cloud metadata is
	// checked next and is never excused.
	if ip.IsLinkLocalUnicast() && (policy != PolicyService || !linkLocalServicesAllowed()) {
		if policy == PolicyService && !isCloudMetadata(ip) {
			return notAllowed("url not allowed: points to link-local address (set " + LinkLocalServicesEnvVar + "=1 to allow link-local service URLs, e.g. rootless Podman with pasta)")
		}
		return notAllowed("url not allowed: points to link-local address")
	}

	// Always blocked: cloud metadata IPs.
	if isCloudMetadata(ip) {
		return notAllowed("url not allowed: points to cloud metadata endpoint")
	}

	if policy == PolicyStrict {
		// NAT64 (64:ff9b::/96) and 6to4 (2002::/16) addresses embed an IPv4
		// address. A host that routes them reaches that IPv4 address, so the
		// embedded address is checked as if it had been written directly.
		if emb := embeddedIPv4(ip); emb != nil {
			if err := checkIP(emb, policy); err != nil {
				return err
			}
		}
		// Block RFC1918 private ranges.
		if isRFC1918(ip) {
			return notAllowed("url not allowed: points to private network")
		}
		// Block shared address space (100.64.0.0/10: CGNAT, Tailscale, the
		// Alibaba metadata address 100.100.100.200) and the reserved
		// benchmarking and IETF protocol ranges.
		if isReservedIPv4(ip) {
			return notAllowed("url not allowed: points to reserved address range")
		}
		// Block IPv6 ULA (fc00::/7).
		if isIPv6ULA(ip) {
			return notAllowed("url not allowed: points to private network")
		}
	}

	return nil
}

// isRFC1918 returns true for 10/8, 172.16/12, 192.168/16.
func isRFC1918(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	switch {
	case ip4[0] == 10:
		return true
	case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
		return true
	case ip4[0] == 192 && ip4[1] == 168:
		return true
	}
	return false
}

// isReservedIPv4 returns true for 100.64.0.0/10, 198.18.0.0/15 and
// 192.0.0.0/24, none of which are public destinations.
func isReservedIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	switch {
	case ip4[0] == 100 && ip4[1]&0xc0 == 64:
		return true
	case ip4[0] == 198 && ip4[1]&0xfe == 18:
		return true
	case ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0:
		return true
	}
	return false
}

// embeddedIPv4 returns the IPv4 address carried by a NAT64 (64:ff9b::/96) or
// 6to4 (2002::/16) address, or nil for any other address.
func embeddedIPv4(ip net.IP) net.IP {
	if ip.To4() != nil {
		return nil
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return nil
	}
	if ip16[0] == 0x00 && ip16[1] == 0x64 && ip16[2] == 0xff && ip16[3] == 0x9b {
		zero := true
		for _, b := range ip16[4:12] {
			if b != 0 {
				zero = false
			}
		}
		if zero {
			return net.IPv4(ip16[12], ip16[13], ip16[14], ip16[15]).To4()
		}
	}
	if ip16[0] == 0x20 && ip16[1] == 0x02 {
		return net.IPv4(ip16[2], ip16[3], ip16[4], ip16[5]).To4()
	}
	return nil
}

// isCloudMetadata returns true for known cloud-metadata IP addresses:
// 169.254.169.254 (AWS/Azure/DO), 169.254.170.2 (AWS ECS task credentials)
// and fd00:ec2::254 (AWS IMDSv6).
func isCloudMetadata(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 169 && ip4[1] == 254 &&
			((ip4[2] == 169 && ip4[3] == 254) || (ip4[2] == 170 && ip4[3] == 2))
	}
	// fd00:ec2::254 in 16-byte form.
	ec2v6 := net.ParseIP("fd00:ec2::254")
	return ip.Equal(ec2v6)
}

// isIPv6ULA returns true for Unique Local Addresses in fc00::/7.
func isIPv6ULA(ip net.IP) bool {
	if ip.To4() != nil {
		return false // IPv4, handled separately
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return false
	}
	// fc00::/7 means the first 7 bits of the first byte are 1111110x.
	return ip16[0]&0xfe == 0xfc
}

// ValidateIP returns an error if ip is forbidden under policy. It applies the
// same rules as ValidateOutboundURL's per-IP checks (loopback, link-local,
// cloud-metadata, and RFC1918/ULA depending on policy). Callers that have
// already resolved a hostname to a net.IP — for example, a custom DialContext
// that intercepts the resolved address — can use this to enforce the policy at
// connection time without re-parsing a URL.
func ValidateIP(ip net.IP, policy Policy) error {
	return checkIP(ip, policy)
}

// redirectHopKey marks a dial that belongs to a followed redirect. A redirect
// target is chosen by the remote service's response, so it never gets the
// link-local allowance that only the admin-typed base URL has. RedirectGuard
// sets it on the follow-up request.
type redirectHopKey struct{}

// resolveIPAddr is the resolver NewDialContext uses. It is a package var only
// so a test can present a controlled pair of addresses: there is no way to make
// a real DNS name resolve to a chosen A/AAAA pair from a unit test. Never
// reassigned in production.
var resolveIPAddr = net.DefaultResolver.LookupIPAddr

// NewDialContext returns a DialContext function that wraps net.Dialer and
// re-validates every resolved IP against policy before completing the TCP
// connection. This prevents DNS-rebinding attacks where a hostname initially
// resolves to a public IP (passing ValidateOutboundURL at config time) but
// later flips to a private address after the DNS TTL expires.
//
// The returned function preserves the caller's context and is safe for
// concurrent use. Pass it to http.Transport.DialContext.
func NewDialContext(policy Policy) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		// A dial for a redirect hop drops the link-local allowance, so a
		// hostname that only resolves to link-local at connect time is refused
		// too. Loopback and LAN behave as before.
		policy := policy
		if policy == PolicyService && ctx.Value(redirectHopKey{}) != nil {
			policy = PolicyLANLoopback
		}
		// addr is "host:port" as provided by the HTTP transport.
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("dial: invalid address %q: %w", addr, err)
		}

		// If host is already an IP literal, validate it directly and dial.
		if ip := net.ParseIP(host); ip != nil {
			if err := checkIP(ip, policy); err != nil {
				return nil, fmt.Errorf("dial %s: %w", addr, err)
			}
			return dialer.DialContext(ctx, network, addr)
		}

		// Resolve the hostname so we can validate each returned IP before
		// handing control to the kernel's connect(2). This is the per-request
		// re-validation that defeats DNS rebinding: the OS may have cached an
		// old (allowed) IP while DNS now points at a private address.
		ips, err := resolveIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("dial: dns lookup %q: %w", host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("dial: no addresses for %q", host)
		}

		// Validate every resolved address. Fail-closed: if any IP is forbidden
		// we refuse the entire dial rather than trying only the allowed ones,
		// because an attacker might arrange for one A record to be public and
		// another to be the target address.
		for _, ia := range ips {
			if err := checkIP(ia.IP, policy); err != nil {
				return nil, fmt.Errorf("dial %s: resolved %s: %w", host, ia.IP, err)
			}
		}

		// All resolved addresses passed the policy, so try them in order until
		// one connects. net.Dialer does this itself — Happy Eyeballs included —
		// when it is handed a hostname, but resolving here to defeat DNS
		// rebinding takes that away, so the fallback has to be reintroduced
		// explicitly. Using ips[0] alone made an unreachable first address a
		// hard failure even when a working one was resolved beside it, which is
		// what a dual-stack host looks like from an IPv4-only container network:
		// the AAAA address is an immediate ENETUNREACH (#2156).
		//
		// Sequential, in the order the resolver returned. That order is already
		// RFC 6724-sorted, so the address the system considers best is still
		// tried first; this only stops the others from being ignored. An
		// address that blackholes rather than refusing still consumes the
		// caller's deadline before the next is tried — recovering the staggered
		// dial for that case needs Happy Eyeballs proper, which is a bigger
		// change than the bug warrants.
		var (
			lastErr   error
			attempted int
		)
		for _, ia := range ips {
			attempted++
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ia.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
			// A cancelled or expired context will fail every remaining address
			// the same way; stop rather than restating it once per address.
			if ctx.Err() != nil {
				break
			}
		}
		return nil, fmt.Errorf("dial %s: no address could be reached (tried %d of %d resolved): %w", host, attempted, len(ips), lastErr)
	}
}

// envIsTruthy reports whether envVar is set to "1" or "true" (case-insensitive).
func envIsTruthy(envVar string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(envVar)))
	return v == "1" || v == "true"
}

// PolicyFromEnv returns PolicyLAN if the given env variable is set to "1" or
// "true" (case-insensitive), otherwise returns def. This lets callers flip
// the strict default to LAN policy for users with on-LAN services.
//
// Example: PolicyFromEnv(PolicyStrict, "BINDERY_NOTIFICATIONS_ALLOW_PRIVATE")
func PolicyFromEnv(def Policy, envVar string) Policy {
	if envIsTruthy(envVar) {
		return PolicyLAN
	}
	return def
}

// DownloadFetchEnvVar is the opt-in that relaxes the SSRF policy used when
// Bindery fetches an indexer-provided download link (.torrent / .nzb).
const DownloadFetchEnvVar = "BINDERY_DOWNLOAD_ALLOW_LOOPBACK"

// DownloadFetchPolicy returns the SSRF policy for fetching indexer-provided
// download URLs. It defaults to PolicyLAN, which blocks loopback: unlike the
// admin-typed indexer/Prowlarr base URL, the download link is data chosen by
// the indexer's response, so a malicious indexer could otherwise point it at a
// service bound to Bindery's own 127.0.0.1.
//
// Setting BINDERY_DOWNLOAD_ALLOW_LOOPBACK=1 relaxes it to PolicyLANLoopback for
// operators who legitimately co-locate Prowlarr/an indexer on loopback (e.g.
// `network_mode: host` with the companion bound to 127.0.0.1, #1062). Link-local
// and cloud-metadata stay blocked regardless.
func DownloadFetchPolicy() Policy {
	if envIsTruthy(DownloadFetchEnvVar) {
		return PolicyLANLoopback
	}
	return PolicyLAN
}
