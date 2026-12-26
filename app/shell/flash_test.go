package shell

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestARefusalFollowsItsCaller(t *testing.T) {
	for _, c := range []struct {
		name    string
		refuse  func(w http.ResponseWriter, r *http.Request)
		htmx    bool
		code    int
		body    string
		trigger bool
	}{
		{"FlashStatus", func(w http.ResponseWriter, r *http.Request) { FlashStatus(w, http.StatusConflict, "stale") }, true, 409, `<div class="flash flash-err">stale</div>`, false},
		{"FlashHeaderErr", func(w http.ResponseWriter, r *http.Request) { FlashHeaderErr(w, http.StatusConflict, "stale") }, true, 409, `<div class="flash flash-err">stale</div>`, true},
		{"HXRefuse htmx", func(w http.ResponseWriter, r *http.Request) { HXRefuse(w, r, http.StatusConflict, "stale") }, true, 409, `<div class="flash flash-err">stale</div>`, true},
		{"HXRefuse form", func(w http.ResponseWriter, r *http.Request) { HXRefuse(w, r, http.StatusConflict, "stale") }, false, 409, "stale\n", false},
		{"HXErr htmx", func(w http.ResponseWriter, r *http.Request) { HXErr(w, r, "in place", "plain", http.StatusBadRequest) }, true, 200, `<div class="flash flash-err">in place</div>`, false},
		{"HXErr form", func(w http.ResponseWriter, r *http.Request) { HXErr(w, r, "in place", "plain", http.StatusBadRequest) }, false, 400, "plain\n", false},
		{"ExternalErr htmx", func(w http.ResponseWriter, r *http.Request) { ExternalErr(w, r, "<gone>", http.StatusNotFound) }, true, 200, `<div class="flash flash-err">&lt;gone&gt;</div>`, false},
		{"ExternalErr form", func(w http.ResponseWriter, r *http.Request) { ExternalErr(w, r, "gone", http.StatusNotFound) }, false, 404, "gone\n", false},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		if c.htmx {
			r.Header.Set("HX-Request", "true")
		}
		w := httptest.NewRecorder()
		c.refuse(w, r)
		trigger := w.Header().Get("HX-Trigger")
		if w.Code != c.code || w.Body.String() != c.body || (trigger != "") != c.trigger {
			t.Errorf("%s = %d %q, trigger %q", c.name, w.Code, w.Body.String(), trigger)
		}
		if c.trigger && trigger != `{"action-flash":{"kind":"err","text":"stale"}}` {
			t.Errorf("%s: trigger %q", c.name, trigger)
		}
	}
}

func TestTheFlashHeaderReachesThePageInASCII(t *testing.T) {
	w := httptest.NewRecorder()
	SetFlashHeader(w, "Th\u00e8me <caf\u00e9> \U0001f3a8", "", map[string]any{"token-saved": true})
	want := `{"action-flash":{"kind":"ok","text":"Th\u00e8me \u0026lt;caf\u00e9\u0026gt; \ud83c\udfa8"},"token-saved":true}`
	if got := w.Header().Get("HX-Trigger"); got != want || strings.ContainsFunc(got, func(r rune) bool { return r > 127 }) {
		t.Errorf("trigger = %s, want %s", got, want)
	}
}
