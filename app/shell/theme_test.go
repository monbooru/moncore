package shell

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/monbooru/moncore/theme"
)

const lightSheet = ":root{color-scheme: light}"

func seedFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	art := fstest.MapFS{
		"static/main.css":          {Data: []byte(":root{color-scheme: dark}")},
		"static/light/theme.css":   {Data: []byte(lightSheet)},
		"static/light/favicon.png": {Data: []byte("light icon")},
		"static/light/logo.png":    {Data: []byte("light logo")},
	}
	f := newFixture(t, func(o *Options[testConfig]) { o.Themes = Themes{FS: art, Route: "/settings/theme"} })
	return f, filepath.Join(f.ThemesDir(), "light")
}

func seedHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestSeedThemesDirWritesTheExampleOnce(t *testing.T) {
	f, light := seedFixture(t)
	if body, err := os.ReadFile(filepath.Join(light, "theme.css")); err != nil || string(body) != lightSheet {
		t.Fatalf("seeded sheet %q %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(light, "logo.png")); err == nil {
		t.Error("the seeded copy carries a logo, which each app brings itself")
	}
	if err := os.RemoveAll(light); err != nil {
		t.Fatal(err)
	}
	f.seedThemesDir()
	if _, err := os.Stat(light); err == nil {
		t.Error("seeding rebuilt a copy that was deleted")
	}
}

func TestSeedThemesDirFillsInWhatTheCopyLacks(t *testing.T) {
	f, light := seedFixture(t)
	if err := os.Remove(filepath.Join(light, "theme.css")); err != nil {
		t.Fatal(err)
	}
	f.seedThemesDir()
	if body, err := os.ReadFile(filepath.Join(light, "theme.css")); err != nil || string(body) != lightSheet {
		t.Errorf("theme.css was not filled in: %q %v", body, err)
	}
}

func TestSeedThemesDirMovesAnUntouchedCopyToTheAppsLightArt(t *testing.T) {
	f, light := seedFixture(t)
	oldLogo, oldIcon, edited := "previous logo", "previous icon", "a logo of one's own"
	record := func(logo string) {
		for file, body := range map[string]string{
			"logo.png":    logo,
			"favicon.png": oldIcon,
			theme.SeedFile: seedHash([]byte(lightSheet)) + "  theme.css\n" + seedHash([]byte(oldIcon)) + "  favicon.png\n" +
				seedHash([]byte(oldLogo)) + "  logo.png\n",
		} {
			if err := os.WriteFile(filepath.Join(light, file), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.WithConfig(func(c *testConfig) error { c.Server.Theme = "light"; return nil }); err != nil {
		t.Fatal(err)
	}
	record(oldLogo)
	f.seedThemesDir()
	for _, file := range []string{"logo.png", "favicon.png"} {
		if _, err := os.Stat(filepath.Join(light, file)); err == nil {
			t.Errorf("the untouched copy kept the previous %s", file)
		}
	}
	if got := f.Themes.FaviconURL(f.Themes.Active()); !strings.HasPrefix(got, "/static/light/favicon.png") {
		t.Errorf("favicon url = %q, want the light art", got)
	}
	record(edited)
	f.seedThemesDir()
	if body, _ := os.ReadFile(filepath.Join(light, "logo.png")); string(body) != edited {
		t.Errorf("an edited logo was dropped: %q", body)
	}
	if got := f.Themes.LogoURL(f.Themes.Active()); got != "/theme.logo" {
		t.Errorf("logo url = %q, want the edited one", got)
	}
}
