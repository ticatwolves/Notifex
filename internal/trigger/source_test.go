package trigger

import "testing"

func TestSourceFromClient(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ header, want string }{
		{"", "rest"},
		{"sdk:go", "sdk:go"},
		{"sdk:go/0.1.0", "sdk:go"},
		{"sdk:node/1.2.3-beta.1", "sdk:node"},
		{" sdk:python/0.1.0 ", "sdk:python"},
		{"terraform/0.1.0", "terraform"},
		{"alert", "rest"},   // internal sources can't be claimed
		{"console", "rest"}, // nor can made-up ones
		{"grpc", "rest"},
		{"SDK:GO", "rest"},
		{"sdk:go/../../etc", "sdk:go"}, // only the name before "/" is used
		{"sdk:gox", "rest"},
	} {
		if got := SourceFromClient(tc.header, "rest"); got != tc.want {
			t.Errorf("SourceFromClient(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}
