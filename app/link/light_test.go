package link

import (
	"bytes"
	"html/template"
	"strings"
	"testing"
	"time"
)

func TestPairNoticeTextNamesOneRequestAndCountsSeveral(t *testing.T) {
	exp := time.Now().Add(5 * time.Minute)
	for _, c := range []struct {
		items []Item
		want  string
	}{
		{nil, ""},
		{[]Item{{App: "monedit", ExpiresAt: exp}}, "monedit wants to pair"},
		{[]Item{{App: "monedit", Repair: true, ExpiresAt: exp}}, "monedit wants to re-pair"},
		{[]Item{{App: "abcdefghijklmnopqrstuvwxyz", ExpiresAt: exp}}, "abcdefghijklm... wants to pair"},
		{[]Item{{App: "a", ExpiresAt: exp}, {App: "b", ExpiresAt: exp}, {App: "c", ExpiresAt: exp}}, "3 pairing requests"},
	} {
		if got := (Notice{Items: c.items}).Text(); got != c.want {
			t.Errorf("Text(%+v) = %q, want %q", c.items, got, c.want)
		}
	}
}

func TestPairNoticeKeyIgnoresOrderAndFollowsANewOffer(t *testing.T) {
	exp := time.Date(2026, 10, 24, 16, 42, 0, 0, time.Local)
	a, b := Item{App: "a", ExpiresAt: exp}, Item{App: "b", ExpiresAt: exp}
	if (Notice{Items: []Item{a, b}}).Key() != (Notice{Items: []Item{b, a}}).Key() {
		t.Error("the key depends on the store's order")
	}
	again := Item{App: "a", ExpiresAt: exp.Add(time.Second)}
	if (Notice{Items: []Item{a}}).Key() == (Notice{Items: []Item{again}}).Key() {
		t.Error("a repeat offer kept the key")
	}
	if (Notice{}).Key() != "" {
		t.Error("no request has a key")
	}
}

func TestPairNoticeTitleNamesTheSourceAndTheExpiry(t *testing.T) {
	exp := time.Date(2026, 10, 24, 16, 42, 0, 0, time.Local)
	n := Notice{Items: []Item{{App: "b", Source: "10.0.0.2", ExpiresAt: exp}, {App: "a", Version: "v1.2", Source: "10.0.0.1", ExpiresAt: exp}}}
	if got, want := n.Title(), "a v1.2 from 10.0.0.1, expires 16:42; b from 10.0.0.2, expires 16:42"; got != want {
		t.Errorf("Title = %q, want %q", got, want)
	}
}

func TestPairNoticeRendersHiddenWithNothingWaiting(t *testing.T) {
	tmpl := template.Must(template.New("").Funcs(template.FuncMap{"minutesLeft": MinutesLeft}).ParseFS(Templates, "notice.html"))
	render := func(n Notice) string {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, "link/notice", n); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	empty := render(Notice{Href: "/settings", OOB: true})
	if !strings.Contains(empty, `id="pair-notice"`) || !strings.Contains(empty, " hidden>") || strings.Contains(empty, "[!") {
		t.Errorf("empty notice = %s", empty)
	}
	if !strings.Contains(empty, `hx-swap-oob="true"`) {
		t.Errorf("an out-of-band notice has no swap marker: %s", empty)
	}
	one := render(Notice{Href: "/settings", Items: []Item{{App: "monedit", ExpiresAt: time.Now().Add(time.Minute)}}})
	for _, want := range []string{`href="/settings"`, `aria-label="monedit wants to pair"`, "[! monedit wants to pair]", "[! pair]", "[!]"} {
		if !strings.Contains(one, want) {
			t.Errorf("notice lacks %q: %s", want, one)
		}
	}
	if strings.Contains(one, "hidden") || strings.Contains(one, "hx-swap-oob") {
		t.Errorf("a page-render notice is hidden or out of band: %s", one)
	}
}

func TestMinutesLeftRoundsUpAndNeverReadsZero(t *testing.T) {
	for d, want := range map[time.Duration]string{4*time.Minute + 10*time.Second: "5 min", 20 * time.Second: "1 min", -time.Minute: "1 min"} {
		if got := MinutesLeft(time.Now().Add(d)); got != want {
			t.Errorf("MinutesLeft(+%s) = %q, want %q", d, got, want)
		}
	}
}

func TestThePairingTableNamesOneAppAndCountsSeveral(t *testing.T) {
	tmpl := template.Must(template.New("").Funcs(template.FuncMap{"minutesLeft": MinutesLeft}).ParseFS(Templates, "*.html"))
	render := func(p Requests) string {
		var buf strings.Builder
		if err := tmpl.ExecuteTemplate(&buf, "link/requests", p); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	one := render(Requests{Route: "/pair", Target: "box", Rows: []Row{{ID: "a1", App: "sender", Version: "1.2.0", Repair: true, Scopes: []string{"read", "write"}, ExpiresAt: time.Now().Add(5 * time.Minute)}}})
	for _, want := range []string{"sender wants to pair.", `<span class="field-hint">1.2.0</span>`, ">re-pair</span>", "read write",
		`hx-post="/pair/a1/approve" hx-target="#box"`, `hx-post="/pair/a1/deny"`} {
		if !strings.Contains(one, want) {
			t.Errorf("one request lacks %s:\n%s", want, one)
		}
	}
	if strings.Contains(one, "<th>Buttons</th>") || strings.Contains(one, "re-pair</strong>") {
		t.Errorf("a table without an extra column shows one:\n%s", one)
	}
	two := render(Requests{Extra: "Buttons", Rows: []Row{{App: "a", Cell: "<em>x</em>"}, {App: "b"}}})
	for _, want := range []string{"2 apps want to pair.", "<th>Buttons</th>", `<td data-label="Buttons"><em>x</em></td>`} {
		if !strings.Contains(two, want) {
			t.Errorf("two requests lack %s:\n%s", want, two)
		}
	}
}
