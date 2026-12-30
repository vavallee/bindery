package main

import (
	"net"
	"net/http"
)

// unknownCountry is stored when no usable country is available: the request
// did not come through a trusted proxy, the header is missing, or its value is
// not a two-character code. It is also the value Cloudflare itself sends for
// "unknown".
const unknownCountry = "XX"

// clientCountry returns the country code for a ping. The IP address is never
// looked up here and never stored: Cloudflare resolves the client's country at
// its edge and passes it in CF-IPCountry, and this code reads only that
// header, a two-character code. The header is believed only when the TCP peer
// is inside the trusted proxy list (TRUSTED_PROXIES; the default is the private
// ranges, so a deployment that must not believe a request that skipped
// Cloudflare sets it explicitly), for the same reason realIP only believes
// X-Forwarded-For from those peers: from anyone else a client could write any
// country it liked, which only skews the counters.
func clientCountry(r *http.Request, trusted []*net.IPNet) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		peer = host
	}
	if !ipInNets(peer, trusted) {
		return unknownCountry
	}
	return normalizeCountry(r.Header.Get("CF-IPCountry"))
}

// normalizeCountry accepts an upper-case ISO 3166-1 alpha-2 code or one of
// Cloudflare's special values (XX unknown, T1 Tor) and maps anything else to
// unknownCountry. The value is stored as-is, so it is restricted to two
// characters from [A-Z0-9] with a letter first.
func normalizeCountry(v string) string {
	if len(v) != 2 {
		return unknownCountry
	}
	a, b := v[0], v[1]
	letter := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	if letter(a) && (letter(b) || digit(b)) {
		return v
	}
	return unknownCountry
}
