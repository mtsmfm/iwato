package main

import (
	"os"

	"iwato/internal/app"
)

// Set by scripts/build-exe.sh and .github/workflows/e2e.yml (-ldflags -X main.*).
var (
	buildCommit   string
	buildTime     string
	buildRelease  string
	buildChannel  string
	buildRepo     string
	imageRegistry = app.DefaultImageRegistry
	imageTag      = app.DefaultImageTag
	imageDigests  string
)

func init() {
	app.SetBuildVars(app.BuildVars{
		Commit:        buildCommit,
		Time:          buildTime,
		Release:       buildRelease,
		Channel:       buildChannel,
		Repo:          buildRepo,
		ImageRegistry: imageRegistry,
		ImageTag:      imageTag,
		ImageDigests:  imageDigests,
	})
}

func main() { os.Exit(app.Main(os.Args[1:])) }
