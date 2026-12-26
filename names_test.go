package moncore

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var appWords = regexp.MustCompile(`(?i)booru|monloader|monworker|galler(y|ies)`)

func TestNothingNamesAnApp(t *testing.T) {
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != "." && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") || d.Name() == "project") {
			return filepath.SkipDir
		}
		ext := filepath.Ext(p)
		if d.IsDir() || strings.HasSuffix(p, "_test.go") || !slices.Contains([]string{".go", ".html", ".css", ".js"}, ext) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(strings.ReplaceAll(string(b), "github.com/monbooru/", ""), "\n") {
			if w := appWords.FindString(line); w != "" {
				t.Errorf("%s:%d names %q", p, i+1, w)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
