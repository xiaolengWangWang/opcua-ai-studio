package update

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestInstallExtractsAndCleansUpLicense(t *testing.T) {
	if !slices.Contains(Files, "LICENSE") {
		t.Fatalf("update.Files missing LICENSE: %v", Files)
	}

	dir := t.TempDir()
	exe := filepath.Join(dir, "OPCUAAIStudio.exe")
	if err := os.WriteFile(exe, []byte("old exe"), 0o600); err != nil {
		t.Fatal(err)
	}

	// First upgrade from an older installation that did not have LICENSE yet.
	v1Files := map[string]string{}
	for _, name := range Files {
		v1Files[name] = "v1 " + name
	}
	v1Files["LICENSE"] = "MIT License v1\n"
	pkg1 := filepath.Join(t.TempDir(), "v1.zip")
	if err := os.WriteFile(pkg1, pack(t, v1Files), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Install(pkg1, exe); err != nil {
		t.Fatalf("first install with LICENSE failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "LICENSE")); err != nil || string(got) != "MIT License v1\n" {
		t.Fatalf("LICENSE after first install = %q, err=%v", got, err)
	}
	Cleanup(exe)

	// Subsequent upgrade replaces existing LICENSE and cleans up LICENSE.old.
	v2Files := map[string]string{}
	for _, name := range Files {
		v2Files[name] = "v2 " + name
	}
	v2Files["LICENSE"] = "MIT License v2\n"
	pkg2 := filepath.Join(t.TempDir(), "v2.zip")
	if err := os.WriteFile(pkg2, pack(t, v2Files), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Install(pkg2, exe); err != nil {
		t.Fatalf("second install with LICENSE failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "LICENSE")); err != nil || string(got) != "MIT License v2\n" {
		t.Fatalf("LICENSE after second install = %q, err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "LICENSE.old")); err != nil || string(got) != "MIT License v1\n" {
		t.Fatalf("LICENSE.old = %q, err=%v", got, err)
	}
	Cleanup(exe)
	if _, err := os.Stat(filepath.Join(dir, "LICENSE.old")); !os.IsNotExist(err) {
		t.Fatalf("LICENSE.old was not cleaned up: %v", err)
	}

	// Archive missing LICENSE must be rejected without modifying existing files.
	missingLicense := map[string]string{}
	for _, name := range Files {
		if name != "LICENSE" {
			missingLicense[name] = "v3 " + name
		}
	}
	pkgMissing := filepath.Join(t.TempDir(), "missing-license.zip")
	if err := os.WriteFile(pkgMissing, pack(t, missingLicense), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Install(pkgMissing, exe); err == nil {
		t.Fatal("archive missing LICENSE was accepted")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "LICENSE")); err != nil || string(got) != "MIT License v2\n" {
		t.Fatalf("failed install altered LICENSE: %q, err=%v", got, err)
	}
}
