package shell

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestStackServesTheAppsFileAfterTheLibrarys(t *testing.T) {
	lib := fstest.MapFS{"main.css": {Data: []byte("lib{}")}, "lib.png": {Data: []byte("L")}, "both.txt": {Data: []byte("lib")}}
	app := fstest.MapFS{"own.css": {Data: []byte("own{}")}, "logo.png": {Data: []byte("A")}, "both.txt": {Data: []byte("app")}}
	s := Stack(lib, app, map[string]string{"main.css": "own.css"})
	for name, want := range map[string]string{"main.css": "lib{}own{}", "own.css": "own{}", "logo.png": "A", "lib.png": "L", "both.txt": "app"} {
		b, err := fs.ReadFile(s, name)
		if err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", name, b, err, want)
		}
	}
	if _, err := s.Open("none"); err == nil {
		t.Error("a name in neither folder opened")
	}
	f, _ := s.Open("main.css")
	if st, _ := f.Stat(); st.Size() != int64(len("lib{}own{}")) || st.Name() != "main.css" {
		t.Errorf("stat = %d %s", st.Size(), st.Name())
	}
}
