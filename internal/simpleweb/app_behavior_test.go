package simpleweb_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"atrium/internal/simpleweb"
)

// TestAppJSBehaviorWithNode runs the offline Node harness against the embedded
// app.js. It exercises client state through a tiny fake DOM and WebSocket, and
// skips when Node is not installed (the gate does not require a browser).
func TestAppJSBehaviorWithNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node executable not found; skipping JS behavior harness")
	}
	appPath := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(appPath, simpleweb.AppJS(), 0o644); err != nil {
		t.Fatalf("write embedded app.js: %v", err)
	}
	harness, err := filepath.Abs(filepath.Join("testdata", "app_harness.js"))
	if err != nil {
		t.Fatalf("resolve harness path: %v", err)
	}
	out, err := exec.Command(node, harness, appPath).CombinedOutput()
	if err != nil {
		t.Fatalf("app.js behavior harness failed: %v\n%s", err, out)
	}
}
