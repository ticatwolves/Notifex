package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPush(t *testing.T) {
	t.Parallel()
	in := Input{Payload: map[string]any{"id": "A1", "name": "Ada\r\nLovelace", "count": 3, "items": []any{"x", "y"}}}
	out, err := Push(ctx, PushTemplate{
		Title: "Order {{payload.id}}",
		Text:  "Hi {{payload.name}}, <b>{{payload.count}}</b> items",
		Data:  map[string]any{"order": "{{payload.id}}", "deep": map[string]any{"name": "{{payload.name}}", "n": 2}, "flag": true},
	}, in)
	require.NoError(t, err)
	assert.Equal(t, "Order A1", out.Title)
	assert.Equal(t, "Hi Ada  Lovelace, <b>3</b> items", out.Body, "plain text: control characters become spaces, no HTML escaping")
	assert.Equal(t, "A1", out.Data["order"])
	assert.Equal(t, "true", out.Data["flag"], "non-string values become JSON strings (FCM data is a string map)")
	var deep map[string]any
	require.NoError(t, json.Unmarshal([]byte(out.Data["deep"]), &deep))
	assert.Equal(t, "Ada\r\nLovelace", deep["name"], "data keeps values verbatim, JSON-encoded")

	// Title only is fine; text only is fine.
	_, err = Push(ctx, PushTemplate{Title: "Hello"}, in)
	require.NoError(t, err)
	_, err = Push(ctx, PushTemplate{Text: "Hello"}, in)
	require.NoError(t, err)
}

func TestPushValidation(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		t     PushTemplate
		field string
	}{
		"empty":            {PushTemplate{}, "text"},
		"bad syntax":       {PushTemplate{Title: "{{#if}}"}, "title"},
		"reserved aps":     {PushTemplate{Text: "x", Data: map[string]any{"aps": "y"}}, "data.aps"},
		"reserved google.": {PushTemplate{Text: "x", Data: map[string]any{"google.c.a": "y"}}, "data.google.c.a"},
		"reserved from":    {PushTemplate{Text: "x", Data: map[string]any{"From": "y"}}, "data.From"},
		"bad key":          {PushTemplate{Text: "x", Data: map[string]any{"a b": "y"}}, "data"},
		"bad leaf syntax":  {PushTemplate{Text: "x", Data: map[string]any{"k": "{{/each}}"}}, "data.k"},
	} {
		err := ValidatePush(c.t)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), c.field, name)
	}
}

func TestPushBudget(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 3000)
	in := Input{Payload: map[string]any{"big": big}}
	_, err := Push(ctx, PushTemplate{Title: "T", Text: "{{payload.big}}", Data: map[string]any{"a": "{{payload.big}}"}}, in)
	require.Error(t, err, "title + body + data over 4 KiB")
	assert.Contains(t, err.Error(), "limit")

	_, err = Push(ctx, PushTemplate{Title: "{{payload.missing}}"}, Input{Payload: map[string]any{}})
	require.Error(t, err, "rendered empty")
}
