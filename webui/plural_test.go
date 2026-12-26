package webui

import "testing"

func TestPluralTakesOneOnlyForOne(t *testing.T) {
	for n, want := range map[int]string{0: "images", 1: "image", 2: "images"} {
		if got := Plural(n, "image", "images"); got != want {
			t.Errorf("Plural(%d) = %q, want %q", n, got, want)
		}
	}
}
