package provider

import (
	"strings"
	"testing"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

func TestDeriveKey(t *testing.T) {
	base := notifex.TriggerInput{Workflow: "deploy", Recipients: []notifex.Recipient{{ID: "ops", Email: "ops@example.com"}},
		Payload: map[string]any{"service": "api", "version": "1.2.3"}, Channels: []string{"slack", "email"}}
	k := deriveKey(base)
	if !strings.HasPrefix(k, "tf:") || len(k) != 3+64 {
		t.Fatalf("key %q", k)
	}
	same := base
	same.Payload = map[string]any{"version": "1.2.3", "service": "api"} // key order
	same.Channels = []string{"email", "slack"}                          // channel order
	if deriveKey(same) != k {
		t.Error("map key order or channel order changed the key")
	}
	for name, change := range map[string]func(*notifex.TriggerInput){
		"workflow": func(in *notifex.TriggerInput) { in.Workflow = "deploy2" },
		"payload":  func(in *notifex.TriggerInput) { in.Payload = map[string]any{"service": "api", "version": "1.2.4"} },
		"recipient": func(in *notifex.TriggerInput) {
			in.Recipients = []notifex.Recipient{{ID: "ops", Email: "oncall@example.com"}}
		},
		"channels": func(in *notifex.TriggerInput) { in.Channels = []string{"email"} },
	} {
		in := base
		change(&in)
		if deriveKey(in) == k {
			t.Errorf("changing the %s kept the key", name)
		}
	}
}

func TestParsePayload(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{"a":1}`:   true,
		`{}`:        true,
		`[1]`:       false,
		`"s"`:       false,
		`null`:      false,
		`{"a":1}{}`: false,
		`{`:         false,
	} {
		_, err := parsePayload(raw)
		if (err == nil) != ok {
			t.Errorf("parsePayload(%s): err %v", raw, err)
		}
	}
	p, _ := parsePayload(`{"n": 12345678901234567890}`)
	if p["n"].(interface{ String() string }).String() != "12345678901234567890" {
		t.Error("large numbers must keep their digits (UseNumber)")
	}
}

func TestCheckPayload(t *testing.T) {
	schema := map[string]any{"type": "object", "required": []any{"service"}, "properties": map[string]any{
		"service": map[string]any{"type": "string"}, "replicas": map[string]any{"type": "integer", "minimum": 1}}}
	if err := checkPayload(schema, `{"service":"api","replicas":3}`); err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{
		`{"replicas":3}`:                   "missing property 'service'",
		`{"service":5}`:                    "/service",
		`{"service":"api","replicas":0}`:   "/replicas",
		`{"service":"api","replicas":1.5}`: "/replicas",
	} {
		err := checkPayload(schema, raw)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", raw, err, want)
		}
		if err != nil && (strings.Contains(err.Error(), "file://") || strings.Contains(err.Error(), "urn:")) {
			t.Errorf("schema location leaked: %v", err)
		}
	}
	// Remote references are never fetched.
	remote := map[string]any{"$ref": "https://example.com/schema.json"}
	if err := checkPayload(remote, `{}`); err == nil {
		t.Error("a remote $ref resolved")
	}
}
