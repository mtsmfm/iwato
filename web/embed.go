package web

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
)

//go:embed *.html *.js *.css *.svg *.png *.webmanifest vendor/*
var embedded embed.FS

// Files holds the embedded web UI assets (never embed.go itself).
// scripts/build-exe.sh embeds the text ones compressed, under their own names.
var Files = files{embedded}

type files struct{ fs.FS }

var gzipMagic = []byte{0x1f, 0x8b}

func (f files) Open(name string) (fs.File, error) {
	in, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := in.Stat()
	if err != nil || info.IsDir() {
		return in, err
	}
	defer in.Close()
	b, err := io.ReadAll(in)
	if err == nil && bytes.HasPrefix(b, gzipMagic) {
		var r *gzip.Reader
		if r, err = gzip.NewReader(bytes.NewReader(b)); err == nil {
			b, err = io.ReadAll(r)
		}
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return &file{bytes.NewReader(b), info}, nil
}

func (f files) ReadFile(name string) ([]byte, error) {
	in, err := f.Open(name)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	return io.ReadAll(in)
}

type file struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *file) Close() error               { return nil }
func (f *file) Stat() (fs.FileInfo, error) { return sized{f.info, f.Reader.Size()}, nil }

type sized struct {
	fs.FileInfo
	size int64
}

func (s sized) Size() int64 { return s.size }
