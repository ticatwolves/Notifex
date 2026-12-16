// Package clientip names the header CloudFront uses to carry the viewer's
// address (ADR-019 slice 6). A CloudFront Function sets it on every
// request, overwriting anything the client sent, and the ALB is reachable
// only from CloudFront, so the api can trust it without trusting
// CloudFront's address ranges as proxies. Trust is opt-in
// (TRUST_CLIENT_IP_HEADER): locally the header is just another
// client-supplied value.
package clientip

import (
	"net/netip"
	"strings"
)

// Header is the request header (and lower-cased, the gRPC metadata key).
const Header = "X-Notifex-Client-IP"

// MetadataKey is Header as gRPC metadata.
var MetadataKey = strings.ToLower(Header)

// Parse returns the address in a header value: one IP, no port, no list.
func Parse(v string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(v))
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}
