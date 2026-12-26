package shell

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"maps"
	"net/http"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/monbooru/moncore/logx"
)

func (s *Server[C]) RenderHTML(name string, data any) template.HTML {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		logx.Errorf("template %q: %v", name, err)
		return ""
	}
	return template.HTML(buf.String())
}

func (s *Server[C]) RenderTemplate(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Buffered so a failed execution can still send a clean 500.
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		logx.Errorf("template %q: %v", name, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	if _, err := buf.WriteTo(w); err != nil {
		logx.Warnf("template %q write: %v", name, err)
	}
}

// It does not branch on the request mode, so only htmx-only routes call it: a
// native form or a fetch would show the HTML.
func FlashStatus(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	WriteInlineFlash(w, "err", msg)
}

func FlashHeaderErr(w http.ResponseWriter, code int, msg string) {
	SetFlashHeader(w, msg, "err", nil)
	FlashStatus(w, code, msg)
}

func HXRefuse(w http.ResponseWriter, r *http.Request, code int, msg string) {
	if IsHTMXRequest(r) {
		FlashHeaderErr(w, code, msg)
		return
	}
	http.Error(w, msg, code)
}

func HXErr(w http.ResponseWriter, r *http.Request, htmxMsg, plainMsg string, code int) {
	if IsHTMXRequest(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		FlashStatus(w, http.StatusOK, htmxMsg)
		return
	}
	http.Error(w, plainMsg, code)
}

func ExternalErr(w http.ResponseWriter, r *http.Request, msg string, code int) {
	HXErr(w, r, msg, msg, code)
}

func SetSettingsChanged(w http.ResponseWriter, dialogID string, blocks ...string) {
	triggers := map[string]any{"settings-changed": map[string]any{"blocks": blocks}}
	if dialogID != "" {
		triggers["token-saved"] = map[string]any{"dialog": dialogID}
	}
	payload, _ := json.Marshal(triggers)
	w.Header().Set("HX-Trigger", string(payload))
}

func SetDialogSavedTrigger(w http.ResponseWriter, event, dialogID string) {
	payload, _ := json.Marshal(map[string]any{event: map[string]any{"dialog": dialogID}})
	w.Header().Set("HX-Trigger", string(payload))
}

func SetFlashHeader(w http.ResponseWriter, text, kind string, extras map[string]any) {
	// The client renders this through innerHTML, so the text is escaped here.
	SetFlashHTML(w, html.EscapeString(text), kind, extras)
}

func SetFlashHTML(w http.ResponseWriter, text, kind string, extras map[string]any) {
	kind = cmp.Or(kind, "ok")
	triggers := map[string]any{
		"action-flash": map[string]any{"text": text, "kind": kind},
	}
	maps.Copy(triggers, extras)
	if b, err := json.Marshal(triggers); err == nil {
		w.Header().Set("HX-Trigger", ASCIIJSON(b))
	}
}

// XHR hands a header to the page one byte per character, so UTF-8 would
// arrive as Latin-1 mojibake; a JSON \u escape arrives intact.
func ASCIIJSON(b []byte) string {
	var sb strings.Builder
	for _, r := range string(b) {
		switch {
		case r < utf8.RuneSelf:
			sb.WriteRune(r)
		case r > 0xFFFF:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&sb, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&sb, `\u%04x`, r)
		}
	}
	return sb.String()
}

func HXDone(w http.ResponseWriter, r *http.Request, flash, hxDest, fallback string) {
	if IsHTMXRequest(r) {
		SetFlashHeader(w, flash, "ok", nil)
		if hxDest == "" {
			w.Header().Set("HX-Refresh", "true")
		} else {
			w.Header().Set("HX-Redirect", hxDest)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, fallback, http.StatusSeeOther)
}

func HXRedirect(w http.ResponseWriter, r *http.Request, dest string) {
	if IsHTMXRequest(r) {
		w.Header().Set("HX-Redirect", dest)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

func WriteInlineFlash(w http.ResponseWriter, kind, text string) {
	kind = cmp.Or(kind, "ok")
	_, _ = w.Write([]byte(`<div class="flash flash-` + kind + `">` + html.EscapeString(text) + `</div>`))
}

// WriteInlineFlashHTML writes body as is: the caller escapes what goes into
// it.
func WriteInlineFlashHTML(w http.ResponseWriter, kind, body string) {
	kind = cmp.Or(kind, "ok")
	_, _ = w.Write([]byte(`<div class="flash flash-` + kind + `">` + body + `</div>`))
}

func WriteFlashOOB(w http.ResponseWriter, id, kind, text string) {
	body := ""
	if text != "" {
		kind = cmp.Or(kind, "ok")
		body = `<div class="flash flash-` + kind + `">` + html.EscapeString(text) + `</div>`
	}
	_, _ = w.Write([]byte(`<div id="` + id + `" hx-swap-oob="innerHTML">` + body + `</div>`))
}

func WriteActionFlash(w http.ResponseWriter, kind, text string) {
	WriteFlashOOB(w, "action-flash", kind, text)
}
