package moncore

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	module = "github.com/monbooru/moncore"
	wire   = "github.com/monbooru/monwire"
)

var layers = map[string]string{
	"apitoken": "kit",
	"desktop":  "kit",
	"fsx":      "kit",
	"httpx":    "kit",
	"logx":     "kit",
	"markup":   "kit",
	"pairing":  "kit",
	"session":  "kit",
	"theme":    "kit",
	"webui":    "kit",
}

var rank = map[string]int{"kit": 0, "app": 1, "library": 2}

var wireAllowed = []string{wire, wire + "/pair"}

var thirdParty = map[string][]string{
	"kit": {"golang.org/x/sys"},
	"app": {"golang.org/x/sys", "github.com/BurntSushi/toml", "golang.org/x/crypto"},
}

func TestImportsFollowTheArrows(t *testing.T) {
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && p != "." && (name == "testdata" || name == "templates" || name == "static" || name == "project" || strings.HasPrefix(name, ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		test := strings.HasSuffix(p, "_test.go")
		dir := path.Dir(filepath.ToSlash(p))
		if dir == "." {
			if !test {
				t.Errorf("%s: moncore's root holds tests only", p)
			}
			return nil
		}
		from, ok := layerOf(dir)
		if !ok {
			t.Errorf("%s: package %s has no line in layers", p, dir)
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range f.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			if why := refused(from, imp, test); why != "" {
				t.Errorf("%s imports %s: %s", p, imp, why)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func layerOf(dir string) (string, bool) {
	top, _, _ := strings.Cut(dir, "/")
	if top == "app" || top == "library" {
		return top, true
	}
	l, ok := layers[dir]
	return l, ok
}

func refused(from, imp string, test bool) string {
	first, _, _ := strings.Cut(imp, "/")
	switch {
	case !strings.Contains(first, "."):
		return ""
	case imp == wire || strings.HasPrefix(imp, wire+"/"):
		if test || slices.Contains(wireAllowed, imp) {
			return ""
		}
		return "moncore reads monwire's root and monwire/pair only"
	case strings.HasPrefix(imp, module+"/"):
		to, ok := layerOf(strings.TrimPrefix(imp, module+"/"))
		switch {
		case !ok:
			return "no such package in layers"
		case test && rank[to] <= rank[from]:
			return ""
		case from == "kit":
			return "a kit package imports no other package of moncore"
		case rank[to] > rank[from]:
			return "the arrows run monwire <- kit <- app <- library"
		}
		return ""
	}
	for _, m := range thirdParty[from] {
		if imp == m || strings.HasPrefix(imp, m+"/") {
			return ""
		}
	}
	return "moncore's " + from + " imports the standard library, monwire and " + strings.Join(thirdParty[from], ", ") + " only"
}
