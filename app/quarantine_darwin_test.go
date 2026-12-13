package app

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCopiedAttachmentIsQuarantined(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "cached"), filepath.Join(dir, "invoice.pdf")
	if err := os.WriteFile(src, []byte("%PDF"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Getxattr(dst, "com.apple.quarantine", nil); err != nil {
		t.Errorf("no quarantine flag: %v", err)
	}
}

func TestSavedAttachmentIsQuarantined(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "cached")
	if err := os.WriteFile(src, []byte("%PDF"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh, existing := filepath.Join(dir, "new.pdf"), filepath.Join(dir, "old.pdf")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []string{fresh, existing} {
		if err := saveFile(src, dst); err != nil {
			t.Fatal(err)
		}
		if _, err := unix.Getxattr(dst, "com.apple.quarantine", nil); err != nil {
			t.Errorf("%s: no quarantine flag: %v", filepath.Base(dst), err)
		}
	}
}
