package app

import "testing"

func TestImageRef(t *testing.T) {
	defer func(tag, d string) { imageTag, imageDigests = tag, d }(imageTag, imageDigests)
	if got := imageRef("iwato-sandbox"); got != "ghcr.io/mtsmfm/iwato-sandbox:edge" || !imageMoves() {
		t.Fatal("the default pulls edge:", got)
	}
	imageTag = ""
	if got := imageRef("iwato-gateway"); got != "ghcr.io/mtsmfm/iwato-gateway:"+version || imageMoves() {
		t.Fatal(got)
	}
	imageDigests = "iwato-gateway=sha256:aa,iwato-sandbox=sha256:bb"
	if got := imageRef("iwato-sandbox"); got != "ghcr.io/mtsmfm/iwato-sandbox:"+version+"@sha256:bb" {
		t.Fatal(got)
	}
	imageTag = "edge"
	if got := imageRef("iwato-gateway"); got != "ghcr.io/mtsmfm/iwato-gateway:edge@sha256:aa" || imageMoves() {
		t.Fatal(got)
	}
}

func TestSetBuildVarsUpdatesSandboxImage(t *testing.T) {
	prev := BuildVars{
		Commit: buildCommit, Time: buildTime, Release: buildRelease,
		Channel: buildChannel, Repo: buildRepo,
		ImageRegistry: imageRegistry, ImageTag: imageTag, ImageDigests: imageDigests,
	}
	t.Cleanup(func() { SetBuildVars(prev) })

	SetBuildVars(BuildVars{
		Commit: "abc1234", Time: "2026-12-27T00:00:00Z", Release: "1",
		Channel: "edge", Repo: "mtsmfm/iwato",
		ImageRegistry: "ghcr.io/mtsmfm", ImageTag: "edge",
		ImageDigests: "iwato-gateway=sha256:aa,iwato-sandbox=sha256:bb",
	})
	if got := sandboxImage(); got != "ghcr.io/mtsmfm/iwato-sandbox:edge@sha256:bb" {
		t.Fatalf("sandboxImage() = %q", got)
	}
	if imageMoves() {
		t.Fatal("pinned edge build must not report imageMoves")
	}
}
