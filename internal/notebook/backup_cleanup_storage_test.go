package notebook

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCleanupStaleTempFilesSweepsRestoreDirsAndBackupExportZips(t *testing.T) {
	storeDir := t.TempDir()
	fakeTmpDir := t.TempDir()
	origTempDir := osTempDirFn
	osTempDirFn = func() string { return fakeTmpDir }
	t.Cleanup(func() { osTempDirFn = origTempDir })

	store := NewStore(storeDir)

	staleRestoreDir := filepath.Join(storeDir, ".mgnote-restore-stale")
	staleRestoreFile := filepath.Join(staleRestoreDir, "index.json")
	freshRestoreDir := filepath.Join(storeDir, ".mgnote-restore-fresh")
	freshRestoreFile := filepath.Join(freshRestoreDir, "index.json")
	oldRecoveryDir := filepath.Join(storeDir, ".mgnote-old-20260101")
	oldRecoveryFile := filepath.Join(oldRecoveryDir, "index.json")
	rootQuarantineDir := filepath.Join(storeDir, ".quarantine")
	rootQuarantineFile := filepath.Join(rootQuarantineDir, "corrupt.json")
	drawQuarantineDir := filepath.Join(storeDir, "drawings", ".quarantine", "book-1")
	drawQuarantineFile := filepath.Join(drawQuarantineDir, "0001.json")

	for _, dir := range []string{staleRestoreDir, freshRestoreDir, oldRecoveryDir, rootQuarantineDir, drawQuarantineDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{staleRestoreFile, freshRestoreFile, oldRecoveryFile, rootQuarantineFile, drawQuarantineFile} {
		if err := os.WriteFile(f, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	staleBackupZip := filepath.Join(fakeTmpDir, "folio-backup-stale.zip")
	freshBackupZip := filepath.Join(fakeTmpDir, "folio-backup-fresh.zip")
	staleExportZip := filepath.Join(fakeTmpDir, "mgnote-export-stale.zip")
	freshExportZip := filepath.Join(fakeTmpDir, "mgnote-export-fresh.zip")
	unrelatedZip := filepath.Join(fakeTmpDir, "other-archive.zip")

	for _, f := range []string{staleBackupZip, freshBackupZip, staleExportZip, freshExportZip, unrelatedZip} {
		if err := os.WriteFile(f, []byte("zip"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Symlink targets outside the store/temp dir that must never be followed or deleted.
	externalDir := t.TempDir()
	externalDirFile := filepath.Join(externalDir, "keep.txt")
	if err := os.WriteFile(externalDirFile, []byte("precious"), 0600); err != nil {
		t.Fatal(err)
	}
	externalZip := filepath.Join(t.TempDir(), "precious.zip")
	if err := os.WriteFile(externalZip, []byte("precious-zip"), 0600); err != nil {
		t.Fatal(err)
	}
	symlinkRestore := filepath.Join(storeDir, ".mgnote-restore-symlink")
	symlinkBackupZip := filepath.Join(fakeTmpDir, "folio-backup-symlink.zip")
	symlinkSupported := runtime.GOOS != "windows"
	if symlinkSupported {
		if err := os.Symlink(externalDir, symlinkRestore); err != nil {
			symlinkSupported = false
		}
		if err := os.Symlink(externalZip, symlinkBackupZip); err != nil {
			symlinkSupported = false
		}
	}

	staleTime := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{
		staleRestoreFile, staleRestoreDir,
		oldRecoveryFile, oldRecoveryDir,
		rootQuarantineFile, rootQuarantineDir,
		drawQuarantineFile, drawQuarantineDir,
		staleBackupZip, staleExportZip, unrelatedZip,
	} {
		if err := os.Chtimes(p, staleTime, staleTime); err != nil {
			t.Fatal(err)
		}
	}

	store.CleanupStaleTempFiles(time.Hour)

	for _, removed := range []string{staleRestoreDir, staleBackupZip, staleExportZip} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected stale artifact %s removed, err=%v", removed, err)
		}
	}
	for _, kept := range []string{
		freshRestoreDir, freshRestoreFile,
		oldRecoveryDir, oldRecoveryFile,
		rootQuarantineDir, rootQuarantineFile,
		drawQuarantineDir, drawQuarantineFile,
		freshBackupZip, freshExportZip, unrelatedZip,
	} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s preserved, err=%v", kept, err)
		}
	}
	if symlinkSupported {
		if _, err := os.Stat(externalDirFile); err != nil {
			t.Fatalf("expected symlink target dir contents preserved, err=%v", err)
		}
		if _, err := os.Stat(externalZip); err != nil {
			t.Fatalf("expected symlink target file preserved, err=%v", err)
		}
		if _, err := os.Lstat(symlinkRestore); err != nil {
			t.Fatalf("expected symlink restore entry untouched, err=%v", err)
		}
		if _, err := os.Lstat(symlinkBackupZip); err != nil {
			t.Fatalf("expected symlink zip entry untouched, err=%v", err)
		}
	}
}

func TestStorageBytesIgnoresHiddenDirsAndTempFiles(t *testing.T) {
	// Use a hidden root directory name to verify Store.StorageBytes never skips s.dir itself.
	rootDir := filepath.Join(t.TempDir(), ".folio-store")
	store := NewStore(rootDir)
	if err := os.MkdirAll(filepath.Join(rootDir, "books"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootDir, "drawings", ".quarantine"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootDir, ".mgnote-restore-123"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootDir, ".mgnote-old-456"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootDir, ".quarantine"), 0700); err != nil {
		t.Fatal(err)
	}

	activeIndex := bytes.Repeat([]byte("a"), 1024)
	activeBook := bytes.Repeat([]byte("b"), 2048)
	if err := os.WriteFile(filepath.Join(rootDir, "index.json"), activeIndex, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "books", "b1.json"), activeBook, 0600); err != nil {
		t.Fatal(err)
	}

	hugeHidden := bytes.Repeat([]byte("x"), 64*1024)
	for _, hiddenPath := range []string{
		filepath.Join(rootDir, ".mgnote-restore-123", "dump.bin"),
		filepath.Join(rootDir, ".mgnote-old-456", "dump.bin"),
		filepath.Join(rootDir, ".quarantine", "dump.bin"),
		filepath.Join(rootDir, "drawings", ".quarantine", "dump.bin"),
		filepath.Join(rootDir, ".mgnote-tmp-1234"),
		filepath.Join(rootDir, "books", ".mgnote-shard-tmp"),
	} {
		if err := os.WriteFile(hiddenPath, hugeHidden, 0600); err != nil {
			t.Fatal(err)
		}
	}

	want := int64(len(activeIndex) + len(activeBook))
	if got := store.StorageBytes(); got != want {
		t.Fatalf("StorageBytes() = %d, want %d (active library only)", got, want)
	}

	origSpace := availableSpaceFn
	availableSpaceFn = func(string) (int64, error) {
		return minFreeSpaceReserve + want, nil
	}
	t.Cleanup(func() { availableSpaceFn = origSpace })

	if err := CheckAvailableSpace(rootDir, store.StorageBytes()); err != nil {
		t.Fatalf("CheckAvailableSpace failed despite enough space for active library: %v", err)
	}

	availableSpaceFn = func(string) (int64, error) {
		return minFreeSpaceReserve + want - 1, nil
	}
	if err := CheckAvailableSpace(rootDir, store.StorageBytes()); !errors.Is(err, errNoDiskSpace) {
		t.Fatalf("expected errNoDiskSpace when free space is 1 byte short of active library, got: %v", err)
	}
}
