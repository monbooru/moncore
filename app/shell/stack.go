package shell

import (
	"bytes"
	"io/fs"
	"time"
)

// Stack serves app over lib. A file of lib that pairs names is served with the
// app's file it names after it, as one file. It panics when one of those is
// missing, as an embedded one is not.
func Stack(lib, app fs.FS, pairs map[string]string) fs.FS {
	s := stack{lib: lib, app: app, files: map[string][]byte{}}
	for l, a := range pairs {
		head, err := fs.ReadFile(lib, l)
		if err != nil {
			panic(err)
		}
		tail, err := fs.ReadFile(app, a)
		if err != nil {
			panic(err)
		}
		s.files[l] = append(head, tail...)
	}
	return s
}

type stack struct {
	lib, app fs.FS
	files    map[string][]byte
}

func (s stack) Open(name string) (fs.File, error) {
	if b, ok := s.files[name]; ok {
		return &stackFile{bytes.NewReader(b), name, int64(len(b))}, nil
	}
	f, err := s.app.Open(name)
	if err == nil {
		return f, nil
	}
	return s.lib.Open(name)
}

type stackFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *stackFile) Stat() (fs.FileInfo, error) { return f, nil }
func (f *stackFile) Close() error               { return nil }
func (f *stackFile) Name() string               { return f.name }
func (f *stackFile) Size() int64                { return f.size }
func (f *stackFile) Mode() fs.FileMode          { return 0o444 }
func (f *stackFile) ModTime() time.Time         { return time.Time{} }
func (f *stackFile) IsDir() bool                { return false }
func (f *stackFile) Sys() any                   { return nil }
