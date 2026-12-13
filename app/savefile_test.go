package app

import (
	"os"
	"path/filepath"
	"testing"
)

// listDir names the entries of dir, to catch a temporary file left behind.
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func TestSaveFileFailedCopyKeepsExistingFile(t *testing.T) {
	out := t.TempDir()
	dst := filepath.Join(out, "invoice.pdf")
	if err := os.WriteFile(dst, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A directory opens but fails its first read, as a cache file might.
	if err := saveFile(t.TempDir(), dst); err == nil {
		t.Fatal("saveFile succeeded reading a directory")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "original" {
		t.Fatalf("existing file changed after failed save: %q, %v", got, err)
	}
	if names := listDir(t, out); len(names) != 1 {
		t.Fatalf("temporary file left behind: %v", names)
	}
}

func TestSaveFileFailedCopyLeavesNoNewFile(t *testing.T) {
	out := t.TempDir()
	dst := filepath.Join(out, "invoice.pdf")
	if err := saveFile(t.TempDir(), dst); err == nil {
		t.Fatal("saveFile succeeded reading a directory")
	}
	if names := listDir(t, out); len(names) != 0 {
		t.Fatalf("partial file left behind: %v", names)
	}
}

func TestSaveFileWritesNewAndExisting(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "cached")
	if err := os.WriteFile(src, []byte("%PDF new"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	fresh, existing := filepath.Join(out, "fresh.pdf"), filepath.Join(out, "existing.pdf")
	if err := os.WriteFile(existing, []byte("an older, longer file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []string{fresh, existing} {
		if err := saveFile(src, dst); err != nil {
			t.Fatalf("save %s: %v", filepath.Base(dst), err)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != "%PDF new" {
			t.Fatalf("%s = %q, %v", filepath.Base(dst), got, err)
		}
	}
	if names := listDir(t, out); len(names) != 2 {
		t.Fatalf("unexpected files: %v", names)
	}
}
