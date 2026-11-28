package render

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// WhatsApp template limits (ADR-012 Phase 4 rows; Meta's parameter rules).
const (
	MaxWhatsAppParams     = 20
	MaxWhatsAppParamBytes = 1024
)

var (
	waTemplateName = regexp.MustCompile(`^[a-z0-9_]{1,512}$`)
	waLanguage     = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)
	waSpaces       = regexp.MustCompile(` {5,}`)
)

// WhatsAppTemplate names an approved Meta template; Parameters are the body
// parameters in order, each a template.
type WhatsAppTemplate struct {
	Name       string
	Language   string
	Parameters []string
}

// WhatsAppOutput is a rendered template message.
type WhatsAppOutput struct {
	Name       string
	Language   string
	Parameters []string
}

// ValidateWhatsApp checks a WhatsApp template (save time). Whether the
// parameter count matches the approved template is Meta's to check at send.
func ValidateWhatsApp(t WhatsAppTemplate) error {
	var errs []*Error
	if !waTemplateName.MatchString(t.Name) {
		errs = append(errs, &Error{Field: "template_name", Msg: "must be the approved template's name (lowercase letters, digits, _)"})
	}
	if !waLanguage.MatchString(t.Language) {
		errs = append(errs, &Error{Field: "language", Msg: "must be a template language code such as en or en_US"})
	}
	if len(t.Parameters) > MaxWhatsAppParams {
		errs = append(errs, &Error{Field: "parameters", Msg: fmt.Sprintf("at most %d parameters", MaxWhatsAppParams)})
	}
	for i, p := range t.Parameters {
		if _, err := field(fmt.Sprintf("parameters[%d]", i), p); err != nil {
			errs = append(errs, asErrors(err)...)
		}
	}
	if len(errs) > 0 {
		return Errors(errs)
	}
	return nil
}

// cleanWhatsAppParam applies Meta's parameter rules: no newlines or tabs,
// at most four consecutive spaces.
func cleanWhatsAppParam(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(waSpaces.ReplaceAllString(s, "    "))
}

// WhatsApp renders a template message.
func WhatsApp(ctx context.Context, t WhatsAppTemplate, in Input) (WhatsAppOutput, error) {
	if err := ValidateWhatsApp(t); err != nil {
		return WhatsAppOutput{}, err
	}
	b, data := ctxOf(ctx), in.data()
	out := WhatsAppOutput{Name: t.Name, Language: t.Language, Parameters: make([]string, len(t.Parameters))}
	for i, p := range t.Parameters {
		name := fmt.Sprintf("parameters[%d]", i)
		tt, _ := field(name, p)
		s, err := exec(name, tt, b, data, EscapeNone, MaxWhatsAppParamBytes*4)
		if err != nil {
			return WhatsAppOutput{}, err
		}
		s = cleanWhatsAppParam(s)
		switch {
		case s == "":
			return WhatsAppOutput{}, &Error{Field: name, Msg: "rendered empty (Meta rejects empty parameters)"}
		case len(s) > MaxWhatsAppParamBytes:
			return WhatsAppOutput{}, &Error{Field: name, Msg: fmt.Sprintf("longer than %d bytes", MaxWhatsAppParamBytes)}
		}
		out.Parameters[i] = s
	}
	return out, nil
}
