package web

import "embed"

// Files holds the embedded web UI assets (never embed.go itself).
//
//go:embed *.html *.js *.css *.svg *.png *.webmanifest vendor/*
var Files embed.FS
