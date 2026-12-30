// Package ct1sim builds the CT1 simulator and the Proto plugin for tests that
// join them to Fleet code. It is a leaf package, so any package can use it.
package ct1sim

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

var binaries struct {
	sync.Once
	simulator, pluginDir string
	err                  error
}

// Build builds the simulator and the Proto plugin once per test process. It
// returns the simulator binary and a directory that holds only the plugin.
func Build(t *testing.T) (simulator, pluginDir string) {
	t.Helper()
	b := &binaries
	b.Do(func() {
		_, source, _, ok := runtime.Caller(0)
		if !ok {
			b.err = fmt.Errorf("locate the repository")
			return
		}
		root := filepath.Join(filepath.Dir(source), "..", "..", "..", "..")
		dir, err := os.MkdirTemp("", "ct1-sim-*") //nolint:usetesting // Shared by every test in the process.
		if err != nil {
			b.err = err
			return
		}
		b.simulator, b.pluginDir = filepath.Join(dir, "fake-ct1"), filepath.Join(dir, "plugins")
		if b.err = os.Mkdir(b.pluginDir, 0o750); b.err != nil {
			return
		}
		for _, build := range []struct{ source, target, workspace string }{
			{"server/fake-ct1", b.simulator, "off"}, // The simulator is a separate module.
			{"plugin/proto", filepath.Join(b.pluginDir, "proto-plugin"), filepath.Join(root, "go.work")},
		} {
			cmd := exec.Command("go", "build", "-o", build.target, ".") //nolint:gosec // Fixed test inputs.
			cmd.Dir = filepath.Join(root, build.source)
			cmd.Env = append(os.Environ(), "GOWORK="+build.workspace)
			if output, err := cmd.CombinedOutput(); err != nil {
				b.err = fmt.Errorf("build %s: %w: %s", build.source, err, output)
				return
			}
		}
	})
	require.NoError(t, b.err)
	return b.simulator, b.pluginDir
}
