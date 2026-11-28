package render

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// MaxPushBytes bounds the rendered push payload (title, body and data):
// APNs and FCM both cap a message at 4 KiB (ADR-012 Phase 4 rows).
const MaxPushBytes = 4096

// PushTemplate is a push template: title and/or text, plus a data object
// whose string leaves are templates.
type PushTemplate struct {
	Title string
	Text  string
	Data  map[string]any
}

// PushOutput is a rendered push. Data values are strings (FCM data is a
// string map; non-string values are JSON-encoded).
type PushOutput struct {
	Title string
	Body  string
	Data  map[string]string
}

var pushKeyRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// reservedPushKey reports keys FCM or APNs reserve.
func reservedPushKey(k string) bool {
	switch strings.ToLower(k) {
	case "aps", "from", "notification", "message_type", "collapse_key":
		return true
	}
	l := strings.ToLower(k)
	return strings.HasPrefix(l, "google.") || strings.HasPrefix(l, "gcm.")
}

// ValidatePush checks a push template's syntax and structure (save time).
func ValidatePush(t PushTemplate) error {
	var errs []*Error
	if strings.TrimSpace(t.Title) == "" && strings.TrimSpace(t.Text) == "" {
		errs = append(errs, &Error{Field: "text", Msg: "push needs a title or text"})
	}
	for _, f := range []struct{ name, src string }{{"title", t.Title}, {"text", t.Text}} {
		if f.src == "" {
			continue
		}
		if _, err := field(f.name, f.src); err != nil {
			errs = append(errs, asErrors(err)...)
		}
	}
	if len(t.Data) > 50 {
		errs = append(errs, &Error{Field: "data", Msg: "at most 50 keys"})
	}
	for k, v := range t.Data {
		switch {
		case !pushKeyRE.MatchString(k):
			errs = append(errs, &Error{Field: "data", Msg: fmt.Sprintf("key %q must be 1-64 characters of letters, digits, _ . -", truncate(k, 70))})
		case reservedPushKey(k):
			errs = append(errs, &Error{Field: "data." + k, Msg: "is reserved by FCM or APNs"})
		default:
			if _, e := walk(v, "data."+k, 1, nil, nil, plainLeaf, k, false, nil); len(e) > 0 {
				errs = append(errs, e...)
			}
		}
	}
	if len(errs) > 0 {
		return Errors(errs)
	}
	return nil
}

func asErrors(err error) []*Error {
	switch e := err.(type) { //nolint:errorlint // render's own error types
	case *Error:
		return []*Error{e}
	case Errors:
		return e
	}
	return []*Error{{Field: "", Msg: err.Error()}}
}

// Push renders a push notification within the 4 KiB payload budget.
func Push(ctx context.Context, t PushTemplate, in Input) (PushOutput, error) {
	if err := ValidatePush(t); err != nil {
		return PushOutput{}, err
	}
	b, data := ctxOf(ctx), in.data()
	var out PushOutput
	for _, f := range []struct {
		name, src string
		dst       *string
	}{{"title", t.Title, &out.Title}, {"text", t.Text, &out.Body}} {
		if f.src == "" {
			continue
		}
		tt, _ := field(f.name, f.src)
		s, err := exec(f.name, tt, b, data, EscapeNone, MaxPushBytes)
		if err != nil {
			return PushOutput{}, err
		}
		*f.dst = strings.TrimSpace(stripControl(s))
	}
	if out.Title == "" && out.Body == "" {
		return PushOutput{}, &Error{Field: "text", Msg: "push rendered empty"}
	}
	if len(t.Data) > 0 {
		remain := MaxPushBytes
		r, errs := walk(t.Data, "data", 0, b, data, plainLeaf, "", true, &remain)
		if len(errs) > 0 {
			return PushOutput{}, Errors(errs)
		}
		m, _ := r.(map[string]any)
		out.Data = make(map[string]string, len(m))
		for k, v := range m {
			if s, ok := v.(string); ok {
				out.Data[k] = s
				continue
			}
			raw, err := json.Marshal(v)
			if err != nil {
				return PushOutput{}, &Error{Field: "data." + k, Msg: "not encodable"}
			}
			out.Data[k] = string(raw)
		}
	}
	raw, err := json.Marshal(map[string]any{"title": out.Title, "body": out.Body, "data": out.Data})
	if err != nil {
		return PushOutput{}, fmt.Errorf("render: push: %w", err)
	}
	if len(raw) > MaxPushBytes {
		return PushOutput{}, &Error{Field: "data", Msg: fmt.Sprintf("push payload is %d bytes; the limit is %d", len(raw), MaxPushBytes)}
	}
	return out, nil
}
