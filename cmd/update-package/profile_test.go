package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRepositoryTrustProfiles(t *testing.T) {
	root := "../../update-keys"
	for _, tc := range []struct{ profile, dir, digest string }{
		{"release", root, "5ab3f07bbe41cca16fdd8195288a2124ad0ac1354dfc32c32150544e52518e7d"},
		{"field", filepath.Join(root, "field"), "4a40ae4bfedfb1fd0d8375d34295de0c7e23fd31c592f82896055c3604ec07cb"},
	} {
		keys, err := profileKeys(tc.dir, tc.profile)
		if err != nil || len(keys) != 1 || keys[tc.profile+"-2026"] == nil {
			t.Fatalf("unexpected %s trust: %v", tc.profile, err)
		}
		data, err := os.ReadFile(filepath.Join(tc.dir, tc.profile+"-2026.pub"))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != tc.digest {
			t.Fatalf("review key fingerprint for %s: %v", tc.profile, err)
		}
		mixed := t.TempDir()
		if err := os.WriteFile(filepath.Join(mixed, "field-2026.pub"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mixed, "release-2026.pub"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := profileKeys(mixed, tc.profile); err == nil {
			t.Fatal("mixed keys accepted")
		}
	}
}
