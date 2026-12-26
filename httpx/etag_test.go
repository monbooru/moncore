package httpx

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSetFileETagTagsTheKeyAndTheMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 123)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	SetFileETag(rec, "default-7", path)
	if got, want := rec.Header().Get("ETag"), `"default-7-`+strconv.FormatInt(at.UnixNano(), 10)+`"`; got != want {
		t.Errorf("ETag = %s, want %s", got, want)
	}
	rec = httptest.NewRecorder()
	SetFileETag(rec, "default-7", filepath.Join(t.TempDir(), "gone"))
	if rec.Header().Get("ETag") != "" || rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("a missing file: %v", rec.Header())
	}
}
