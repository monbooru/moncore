package webui

import "testing"

func TestPluralTakesOneOnlyForOne(t *testing.T) {
	for n, want := range map[int]string{0: "images", 1: "image", 2: "images"} {
		if got := Plural(n, "image", "images"); got != want {
			t.Errorf("Plural(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestJoinAndReadsAsASentence(t *testing.T) {
	for want, names := range map[string][]string{"": nil, "a": {"a"}, "a and b": {"a", "b"}, "a, b and c": {"a", "b", "c"}} {
		if got := JoinAnd(names); got != want {
			t.Errorf("JoinAnd(%q) = %q, want %q", names, got, want)
		}
	}
}
