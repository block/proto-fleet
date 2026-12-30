package updater

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func (m *Manager) obtainReleaseFile(ctx context.Context, version, name, remoteURL, destination string, maxBytes int64) error {
	if m.cfg.ReleaseDir == "" {
		return m.download(ctx, remoteURL, destination, maxBytes)
	}
	// A configured directory is exclusive: missing or invalid local material
	// must never fall back to another source, including the public repository.
	if !filepath.IsLocal(version) || !isCanonicalRelease(version) {
		return fmt.Errorf("invalid local release version %q", version)
	}
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name {
		return fmt.Errorf("invalid local release filename %q", name)
	}

	// Open only the selected version. The parent may permit traversal but
	// not listing. Keep the artifact name out of the host directory walk.
	directory := filepath.Join(m.cfg.ReleaseDir, filepath.Base(version))
	if err := validateTrustedDirectoryChain(directory, "local release", "release directory", true, validateLocalReleaseAncestor); err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return fmt.Errorf("open local release directory: %w", err)
	}
	defer root.Close()
	return copyLocalRelease(ctx, root, name, destination, maxBytes)
}

// Unlike state and install paths, local release paths must not contain links.
func validateLocalReleaseAncestor(path string, info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("local release directory must not contain symlinks: %q", path)
	}
	return validateDaemonPathOwner(path, info)
}

// copyLocalRelease snapshots operator-controlled material into the protected
// updater state directory before checksum, extraction, and identity validation.
func copyLocalRelease(ctx context.Context, root *os.Root, name, destination string, maxBytes int64) error {
	source := filepath.Join(root.Name(), name)
	before, err := root.Lstat(name)
	if err != nil {
		return fmt.Errorf("inspect local release: %w", err)
	}
	if before.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("local release must not be a symlink: %q", source)
	}
	// os.Root may resolve in-root symlinks despite O_NOFOLLOW, so compare
	// the opened descriptor with the entry inspected above. O_NONBLOCK keeps
	// a special-file replacement from blocking before descriptor inspection.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open local release: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect local release: %w", err)
	}
	if !os.SameFile(before, info) {
		return fmt.Errorf("local release changed while opening: %q", source)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("local release must be a regular file not writable by group or others: %q", source)
	}
	if err := validateDaemonPathOwner(source, info); err != nil {
		return err
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("local release is larger than %d bytes", maxBytes)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("copy local release: %w", err)
	}
	snapshot, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create protected local release copy: %w", err)
	}
	defer snapshot.Close()
	written, err := io.Copy(snapshot, io.LimitReader(readerWithContext(ctx, file), maxBytes+1))
	if err != nil {
		return fmt.Errorf("copy local release: %w", err)
	}
	if written > maxBytes {
		return fmt.Errorf("local release exceeded %d bytes", maxBytes)
	}
	if err := snapshot.Sync(); err != nil {
		return fmt.Errorf("sync local release copy: %w", err)
	}
	return nil
}
