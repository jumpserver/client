package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUninstallReinstall(t *testing.T) {
	d := t.TempDir()
	policy, profile, helper := filepath.Join(d, "allow"), filepath.Join(d, "site"), filepath.Join(d, "helper")
	neighbor := filepath.Join(d, "unrelated")
	files := map[string]string{policy: "test-user ALL=(root) NOPASSWD:NOSETENV: " + helperPath + " serve\n", profile: "{}", helper: "program", neighbor: "keep"}
	for range 2 {
		for name, data := range files {
			if err := os.WriteFile(name, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := removeInstallation(policy, profile, helper); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{policy, profile, helper} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(name, err)
			}
		}
		if b, err := os.ReadFile(neighbor); err != nil || string(b) != "keep" {
			t.Fatal("other files changed")
		}
	}
}

func TestPreflightBeforeRemoval(t *testing.T) {
	for _, kind := range []string{"symlink", "policy", "writable", "directory", "parent-link"} {
		t.Run(kind, func(t *testing.T) {
			d := t.TempDir()
			p, s, h := filepath.Join(d, "sudo"), filepath.Join(d, "profile"), filepath.Join(d, "helper")
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			check(os.WriteFile(p, []byte("name ALL=(root) NOPASSWD:NOSETENV: "+helperPath+" serve\n"), 0600))
			check(os.WriteFile(s, []byte("{}"), 0600))
			switch kind {
			case "policy":
				check(os.WriteFile(p, []byte("custom\n"), 0600))
			case "symlink":
				check(os.Symlink(s, h))
			case "writable":
				check(os.Chmod(s, 0666))
			case "directory":
				check(os.Mkdir(h, 0700))
			case "parent-link":
				check(os.Symlink(d, h))
				h = filepath.Join(h, "profile")
			}
			if removeInstallation(p, s, h) == nil {
				t.Fatal("unsafe uninstall accepted")
			}
			for _, name := range []string{p, s} {
				_, err := os.Lstat(name)
				check(err)
			}
		})
	}
}

func TestExclusiveAndChangedInstallation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	lock, err := acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquire(path); err == nil {
		t.Fatal("uninstall could run during serving")
	}
	info, err := lock.Stat()
	if err != nil || !unchanged(path, info) {
		t.Fatal(err)
	}
	lock.Close()
	next, err := acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if unchanged(path, info) {
		t.Fatal("missed deletion")
	}
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if unchanged(path, info) {
		t.Fatal("missed replacement")
	}
}
