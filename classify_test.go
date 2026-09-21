package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClassifyDir(t *testing.T) {
	root := t.TempDir()

	// A virtualenv that gives itself away only by its marker file.
	mkdir(t, root, "env")
	write(t, filepath.Join(root, "env", "pyvenv.cfg"), "home = /usr")
	// A virtualenv with neither the usual name nor pyvenv.cfg.
	mkdir(t, root, "py312/bin")
	write(t, filepath.Join(root, "py312", "bin", "activate"), "#!/bin/sh")
	// Look-alikes that must NOT be classified.
	mkdir(t, root, "environment")
	mkdir(t, root, "seven-eleven")
	mkdir(t, root, "src")
	mkdir(t, root, "bundler")

	cases := []struct {
		name string
		want Class
	}{
		{".venv", ClassVenv},
		{"venv", ClassVenv},
		{"venv-backup", ClassVenv},
		{"venv_lama", ClassVenv},
		{"VENV.old", ClassVenv},
		{"env", ClassVenv},   // by pyvenv.cfg
		{"py312", ClassVenv}, // by bin/activate
		{"node_modules", ClassNodeModules},
		{"node_modules_bak", ClassNodeModules},
		{"node_modules.old", ClassNodeModules},
		{"bundle", ClassBundle},
		{"bundle-backend", ClassBundle},
		{"frontend-bundle", ClassBundle},
		{"environment", ClassNone},  // contains "env" but not "venv"
		{"seven-eleven", ClassNone}, // contains "ven" but not "venv"
		{"bundler", ClassNone},      // not bundle-* nor *-bundle
		{"src", ClassNone},
	}
	for _, c := range cases {
		got := ClassifyDir(filepath.Join(root, c.name), c.name)
		if got != c.want {
			t.Errorf("ClassifyDir(%q) = %q, mau %q", c.name, got, c.want)
		}
	}
}

func TestIsJunkFile(t *testing.T) {
	cases := []struct {
		rel  string
		want bool
	}{
		{"x.pyc", true},
		{"backend/app/x.pyc", true},
		{"frontend/openapi-ts-error-1.log", true},
		{"old.7z", true}, // archive at the project root
		{"jai-school-0917-0830.tar.zst", true},
		{"docs/fixtures/sample.zip", false}, // a nested .zip is project content
		{"backend/app/main.py", false},
	}
	for _, c := range cases {
		if got := isJunkFile(c.rel, filepath.Base(c.rel)); got != c.want {
			t.Errorf("isJunkFile(%q) = %v, mau %v", c.rel, got, c.want)
		}
	}
}

func TestInsideGit(t *testing.T) {
	for _, rel := range []string{".git", ".git/logs", ".git/logs/HEAD", ".git/objects/ab/cd"} {
		if !insideGit(rel) {
			t.Errorf("insideGit(%q) = false", rel)
		}
	}
	for _, rel := range []string{"gitignore", "backend/.gitkeep", ".github/workflows"} {
		if insideGit(rel) {
			t.Errorf("insideGit(%q) = true", rel)
		}
	}
}

func TestGuardTarget(t *testing.T) {
	home := os.Getenv("HOME")
	bad := []string{"/", home}
	if home != "" {
		bad = append(bad, filepath.Dir(home)) // e.g. /home - one component
	}
	for _, p := range bad {
		if p == "" {
			continue
		}
		if err := guardTarget(p); err == nil {
			t.Errorf("guardTarget(%q) diterima, seharusnya ditolak", p)
		}
	}
	ok := filepath.Join(t.TempDir(), "proj")
	if err := guardTarget(ok); err != nil {
		t.Errorf("guardTarget(%q) ditolak: %v", ok, err)
	}
}

func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"../escape", "a/../../escape", "/etc/passwd"} {
		if _, err := safeJoin(root, bad); err == nil {
			t.Errorf("safeJoin menerima %q", bad)
		}
	}
	if _, err := safeJoin(root, "backend/app/main.py"); err != nil {
		t.Errorf("safeJoin menolak path wajar: %v", err)
	}
}

func mkdir(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
