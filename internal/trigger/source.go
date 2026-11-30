package trigger

import "strings"

// clientSources are the official clients that may name themselves in the
// Notifex-Client header (ADR-018 §3).
var clientSources = map[string]bool{"sdk:go": true, "sdk:node": true, "sdk:python": true, "terraform": true}

// SourceFromClient maps a Notifex-Client header ("sdk:go/0.1.0") to a run
// source. Anything not on the allowlist, or no header, is fallback. The
// value is a label only: authorization never reads it.
func SourceFromClient(header, fallback string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(header), "/")
	if clientSources[name] {
		return name
	}
	return fallback
}
