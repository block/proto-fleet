package updater

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/block/proto-fleet/server/internal/updaterapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalReleaseUsesExistingVerificationWithoutNetwork(t *testing.T) {
	for _, test := range []struct {
		name, version, repository, wantError string
		missing, corrupt                     bool
	}{
		{name: "valid", version: "v1.1.0"},
		{name: "missing", missing: true, wantError: "no such file"},
		{name: "corrupt", version: "v1.1.0", corrupt: true, wantError: "checksum verification failed"},
		{name: "wrong version", version: "v1.2.0", wantError: "version"},
		{name: "wrong repository", version: "v1.1.0", repository: "other-owner/fleet", wantError: "repository"},
	} {
		t.Run(test.name, func(t *testing.T) {
			installRoot := t.TempDir()
			writeCurrentDeployment(t, installRoot, "v1.0.0")
			releaseDir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			if !test.missing {
				bundle := releaseBundle(t, test.version)
				if test.repository != "" {
					bundle = releaseBundle(t, test.version, test.repository)
				}
				versionDir := filepath.Join(releaseDir, "v1.1.0")
				require.NoError(t, os.Mkdir(versionDir, 0o700))
				name := "proto-fleet-v1.1.0-amd64.tar.gz"
				checksum := fmt.Sprintf("%x  %s\n", sha256.Sum256(bundle), name)
				if test.corrupt {
					bundle = append(bundle, 'x')
				}
				require.NoError(t, os.WriteFile(filepath.Join(versionDir, name), bundle, 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(versionDir, name+".sha256"), []byte(checksum), 0o600))
			}
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			runner := &recordingRunner{}
			manager := newTestManagerWithConfig(t, installRoot, server, runner, func(cfg *Config) { cfg.ReleaseDir = releaseDir })
			_, err = manager.Trigger("v1.1.0")
			require.NoError(t, err)
			completed := waitForTerminal(t, manager)
			assert.Zero(t, requests.Load())
			if test.wantError == "" {
				require.Equal(t, updaterapi.PhaseSucceeded, completed.Phase, completed.Error)
			} else {
				require.Equal(t, updaterapi.PhaseFailed, completed.Phase)
				assert.Contains(t, completed.Error, test.wantError)
				assert.Empty(t, runner.Commands())
				assert.Equal(t, "v1.0.0", mustReadVersion(t, filepath.Join(installRoot, "deployment", "version.txt")))
			}
		})
	}
}

func TestLocalReleaseRejectsUnsafeSources(t *testing.T) {
	for _, kind := range []string{
		"file symlink", "relative file symlink", "directory symlink", "relative directory symlink",
		"ancestor symlink", "writable file", "writable directory", "sticky writable directory",
		"writable ancestor", "oversize", "canceled",
	} {
		t.Run(kind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			releases := filepath.Join(root, "releases")
			directory := filepath.Join(releases, "v1.1.0")
			require.NoError(t, os.MkdirAll(directory, 0o700))
			source := filepath.Join(directory, "bundle")
			require.NoError(t, os.WriteFile(source, []byte("bundle"), 0o600))
			ctx := context.Background()
			limit := int64(100)
			switch kind {
			case "file symlink":
				require.NoError(t, os.Rename(source, source+".real"))
				require.NoError(t, os.Symlink(source+".real", source))
			case "relative file symlink":
				require.NoError(t, os.Rename(source, source+".real"))
				require.NoError(t, os.Symlink(filepath.Base(source)+".real", source))
			case "directory symlink":
				require.NoError(t, os.Rename(directory, directory+".real"))
				require.NoError(t, os.Symlink(directory+".real", directory))
			case "relative directory symlink":
				require.NoError(t, os.Rename(directory, directory+".real"))
				require.NoError(t, os.Symlink(filepath.Base(directory)+".real", directory))
			case "ancestor symlink":
				require.NoError(t, os.Rename(releases, releases+".real"))
				require.NoError(t, os.Symlink(releases+".real", releases))
			case "writable file":
				require.NoError(t, os.Chmod(source, 0o666)) //nolint:gosec // Deliberately unsafe fixture must be rejected.
			case "writable directory":
				require.NoError(t, os.Chmod(directory, 0o777)) //nolint:gosec // Deliberately unsafe fixture must be rejected.
			case "sticky writable directory":
				require.NoError(t, os.Chmod(directory, os.ModeSticky|0o777))
			case "writable ancestor":
				require.NoError(t, os.Chmod(releases, 0o770)) //nolint:gosec // Deliberately unsafe fixture must be rejected.
			case "oversize":
				limit = 1
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			manager := &Manager{cfg: Config{ReleaseDir: releases}}
			destination := filepath.Join(root, "copy")
			err = manager.obtainReleaseFile(ctx, "v1.1.0", "bundle", "", destination, limit)
			require.Error(t, err)
			require.NoFileExists(t, destination)
		})
	}
}

func TestLocalReleaseRequiresVersionAndFileNames(t *testing.T) {
	releases, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	versionDir := filepath.Join(releases, "v1.1.0")
	require.NoError(t, os.Mkdir(versionDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(versionDir, "bundle"), []byte("data"), 0o600))
	manager := &Manager{cfg: Config{ReleaseDir: releases}}
	for _, test := range []struct{ version, name string }{
		{"./v1.1.0", "bundle"},
		{"v1.1.0", "./bundle"},
		{"v1.1.0", "nested/bundle"},
	} {
		t.Run(test.version+"-"+test.name, func(t *testing.T) {
			destination := filepath.Join(t.TempDir(), "copy")
			err := manager.obtainReleaseFile(t.Context(), test.version, test.name, "", destination, 100)
			require.ErrorContains(t, err, "invalid local release")
			require.NoFileExists(t, destination)
		})
	}
}

func TestLocalReleaseDoesNotRequireListingVersions(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	releases := filepath.Join(root, "releases")
	versionDir := filepath.Join(releases, "v1.1.0")
	require.NoError(t, os.MkdirAll(versionDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(versionDir, "bundle"), []byte("data"), 0o600))
	info, err := os.Stat(releases)
	require.NoError(t, err)
	original := info.Mode().Perm()
	require.NoError(t, os.Chmod(releases, original&0o100))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(releases, original)) })

	manager := &Manager{cfg: Config{ReleaseDir: releases}}
	destination := filepath.Join(root, "copy")
	require.NoError(t, manager.obtainReleaseFile(t.Context(), "v1.1.0", "bundle", "", destination, 100))
	assert.Equal(t, "data", mustReadFile(t, destination))
}

func TestLocalReleaseCopyIsProtectedAndIndependent(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	const version = "v1.1.0-rc.1"
	require.NoError(t, os.Mkdir(filepath.Join(root, version), 0o700))
	require.NoError(t, os.Chmod(root, os.ModeSticky|0o777))
	manager := &Manager{cfg: Config{ReleaseDir: root}}
	source := filepath.Join(root, version, "bundle")
	destination := filepath.Join(root, "copy")
	require.NoError(t, os.WriteFile(source, []byte("original"), 0o600))
	require.NoError(t, manager.obtainReleaseFile(t.Context(), version, "bundle", "", destination, 100))
	require.NoError(t, os.WriteFile(source, []byte("replaced"), 0o600))
	assert.Equal(t, "original", mustReadFile(t, destination))
	info, err := os.Stat(destination)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	// An existing protected artifact is never overwritten.
	require.Error(t, manager.obtainReleaseFile(t.Context(), version, "bundle", "", destination, 100))
	assert.Equal(t, "original", mustReadFile(t, destination))
}
