package main

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// TestDockerE2E forwards `go test -ldflags "-X main.imageRegistry=..." -run ^TestDockerE2E$ .`
// (.github/workflows/e2e.yml) to internal/app, where the test lives.
func TestDockerE2E(t *testing.T) {
	if os.Getenv("IWATO_E2E_DOCKER") == "" {
		t.Skip("set IWATO_E2E_DOCKER=1 with a Docker engine")
	}
	ldflags := fmt.Sprintf("-X iwato/internal/app.imageRegistry=%s -X iwato/internal/app.imageTag=%s -X iwato/internal/app.imageDigests=%s",
		imageRegistry, imageTag, imageDigests)
	cmd := exec.Command("go", "test", "-count=1", "-ldflags", ldflags, "-run", "^TestDockerE2E$", "-v", "-timeout", "25m", "./internal/app")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
