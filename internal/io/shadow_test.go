package io

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShadowFSStageDiffCommitRollback(t *testing.T) {
	dir := t.TempDir()
	origPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(origPath, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sfs, err := NewShadowFS(dir)
	if err != nil {
		t.Fatal(err)
	}

	if err := sfs.ProposeEdit("main.go", "func main() {}", "func main() { println(\"hi\") }"); err != nil {
		t.Fatal(err)
	}

	// Workspace file must remain untouched before Commit.
	diskBefore, _ := os.ReadFile(origPath)
	if string(diskBefore) != "package main\nfunc main() {}\n" {
		t.Fatalf("workspace modified before commit: %s", string(diskBefore))
	}

	diffs, err := sfs.Diff()
	if err != nil || len(diffs) != 1 {
		t.Fatalf("unexpected diff: %+v err=%v", diffs, err)
	}

	if _, err := sfs.Commit(); err != nil {
		t.Fatal(err)
	}
	diskAfter, _ := os.ReadFile(origPath)
	if string(diskAfter) != "package main\nfunc main() { println(\"hi\") }\n" {
		t.Fatalf("commit did not apply: %s", string(diskAfter))
	}

	if err := sfs.Rollback(); err != nil {
		t.Fatal(err)
	}
	diskRollback, _ := os.ReadFile(origPath)
	if string(diskRollback) != "package main\nfunc main() {}\n" {
		t.Fatalf("rollback failed: %s", string(diskRollback))
	}

	if err := sfs.ProposeWrite("extra.go", []byte("package main\n// needle\n")); err != nil {
		t.Fatal(err)
	}
	matches, err := sfs.SearchPattern("needle", ".", 10)
	if err != nil || len(matches) != 1 || matches[0].Path != "extra.go" {
		t.Fatalf("unexpected search matches: %+v err=%v", matches, err)
	}

	tmpDir, err := sfs.SnapshotToTemp()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	snapData, err := os.ReadFile(filepath.Join(tmpDir, "extra.go"))
	if err != nil || string(snapData) != "package main\n// needle\n" {
		t.Fatalf("snapshot missing staged file: %q err=%v", string(snapData), err)
	}
}
