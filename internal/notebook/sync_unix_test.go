//go:build darwin || linux || android

package notebook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSyncDirUnix(t *testing.T) {
	dir := t.TempDir()
	if err := syncDir(dir); err != nil {
		t.Fatalf("syncDir on existing temp dir failed: %v", err)
	}
	if err := syncDir(filepath.Join(dir, "does-not-exist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("syncDir on missing dir = %v, want os.ErrNotExist", err)
	}
}

func TestIsUnsupportedDirSyncError(t *testing.T) {
	if !isUnsupportedDirSyncError(syscall.EINVAL) {
		t.Fatal("expected EINVAL to be ignored as unsupported dir sync error")
	}
	if !isUnsupportedDirSyncError(syscall.ENOSYS) {
		t.Fatal("expected ENOSYS to be ignored as unsupported dir sync error")
	}
	if !isUnsupportedDirSyncError(syscall.EOPNOTSUPP) {
		t.Fatal("expected EOPNOTSUPP to be ignored as unsupported dir sync error")
	}
	if !isUnsupportedDirSyncError(syscall.ENOTSUP) {
		t.Fatal("expected ENOTSUP to be ignored as unsupported dir sync error")
	}
	if !isUnsupportedDirSyncError(fmt.Errorf("fsync dir: %w", syscall.EINVAL)) {
		t.Fatal("expected wrapped EINVAL to be ignored")
	}
	if !isUnsupportedDirSyncError(fmt.Errorf("fsync dir: %w", syscall.EOPNOTSUPP)) {
		t.Fatal("expected wrapped EOPNOTSUPP to be ignored")
	}
	if !isUnsupportedDirSyncError(fmt.Errorf("fsync dir: %w", syscall.ENOTSUP)) {
		t.Fatal("expected wrapped ENOTSUP to be ignored")
	}
	if isUnsupportedDirSyncError(syscall.EIO) {
		t.Fatal("EIO must not be ignored")
	}
	if isUnsupportedDirSyncError(syscall.ENOSPC) {
		t.Fatal("ENOSPC must not be ignored")
	}
	if isUnsupportedDirSyncError(nil) {
		t.Fatal("nil must not match unsupported dir sync error")
	}
}
