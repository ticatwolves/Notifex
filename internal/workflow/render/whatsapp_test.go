package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWhatsApp(t *testing.T) {
	t.Parallel()
	in := Input{Payload: map[string]any{"name": "Ada\nLovelace\t", "id": "A1", "gap": "a          b"}}
	out, err := WhatsApp(ctx, WhatsAppTemplate{Name: "order_shipped", Language: "en_US",
		Parameters: []string{"{{payload.name}}", "#{{payload.id}}", "{{payload.gap}}", "<b>&</b>"}}, in)
	require.NoError(t, err)
	assert.Equal(t, "order_shipped", out.Name)
	assert.Equal(t, "en_US", out.Language)
	assert.Equal(t, []string{"Ada Lovelace", "#A1", "a    b", "<b>&</b>"}, out.Parameters,
		"no newlines or tabs, at most 4 spaces in a row, no HTML escaping (plain text)")

	_, err = WhatsApp(ctx, WhatsAppTemplate{Name: "t", Language: "en", Parameters: []string{"{{payload.missing}}"}}, Input{Payload: map[string]any{}})
	require.Error(t, err, "Meta rejects empty parameters")
	_, err = WhatsApp(ctx, WhatsAppTemplate{Name: "t", Language: "en", Parameters: []string{"{{payload.big}}"}},
		Input{Payload: map[string]any{"big": strings.Repeat("x", 1100)}})
	require.Error(t, err, "over 1024 bytes")
	_, err = WhatsApp(ctx, WhatsAppTemplate{Name: "no_params", Language: "pt_BR"}, Input{})
	require.NoError(t, err, "templates without parameters are fine")
}

func TestWhatsAppValidation(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		t     WhatsAppTemplate
		field string
	}{
		"uppercase name": {WhatsAppTemplate{Name: "Order", Language: "en"}, "template_name"},
		"no name":        {WhatsAppTemplate{Language: "en"}, "template_name"},
		"bad language":   {WhatsAppTemplate{Name: "t", Language: "english"}, "language"},
		"too many":       {WhatsAppTemplate{Name: "t", Language: "en", Parameters: make([]string, 21)}, "parameters"},
		"bad syntax":     {WhatsAppTemplate{Name: "t", Language: "en", Parameters: []string{"{{#if}}"}}, "parameters[0]"},
	} {
		err := ValidateWhatsApp(c.t)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), c.field, name)
	}
}
