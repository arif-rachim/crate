package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Class is a kind of directory that is expensive to carry around and cheap to
// rebuild: it is left out of the archive, and preserved on the target when
// restoring.
type Class string

const (
	ClassNone        Class = ""
	ClassVenv        Class = "venv"
	ClassNodeModules Class = "node_modules"
	ClassBundle      Class = "bundle"
)

// AllClasses is the fallback set used when an archive carries no manifest.
var AllClasses = []Class{ClassVenv, ClassNodeModules, ClassBundle}

// ClassifyDir decides what a directory is, by name and by the marker files it
// contains. Marker detection is what makes this better than a hardcoded path
// list: a virtualenv is a virtualenv whatever it is called.
func ClassifyDir(path, name string) Class {
	lower := strings.ToLower(name)

	// node_modules, node_modules_bak, node_modules.old, .node_modules ...
	if strings.Contains(lower, "node_modules") {
		return ClassNodeModules
	}
	// .venv, venv, venv-backup, venv_lama ...
	if strings.Contains(lower, "venv") {
		return ClassVenv
	}
	// A virtualenv under any other name: env/, py312/, .direnv/ ...
	if fileExists(filepath.Join(path, "pyvenv.cfg")) {
		return ClassVenv
	}
	if fileExists(filepath.Join(path, "bin", "activate")) ||
		fileExists(filepath.Join(path, "Scripts", "activate.bat")) {
		return ClassVenv
	}
	// bundle-backend, bundle-frontend, frontend-bundle, bundle
	if lower == "bundle" || strings.HasPrefix(lower, "bundle-") || strings.HasSuffix(lower, "-bundle") {
		return ClassBundle
	}
	return ClassNone
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// junkDirs are dropped unconditionally: caches and per-machine leftovers that
// regenerate themselves.
var junkDirs = map[string]bool{
	"__pycache__":   true,
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	".idea":         true,
	".vscode":       true,
	"logs":          true,
	"tmp":           true,
}

// junkFiles are glob patterns matched against the file's base name, anywhere in
// the tree.
var junkFiles = []string{
	"*.pyc", "*.pyo", "*.log",
	".ds_store", "thumbs.db",
}

// junkRootFiles only apply at the top of the project. The point of the rule is
// that a previous archive left lying in the project root must not end up nested
// inside the next one - it is not a reason to drop a .zip that the project
// genuinely ships as a fixture or an asset.
var junkRootFiles = []string{
	"*.tar.zst", "*.tar.zst.enc", "*.7z", "*.zip",
}

func isJunkDir(name string) bool { return junkDirs[strings.ToLower(name)] }

func isJunkFile(rel, name string) bool {
	lower := strings.ToLower(name)
	for _, pat := range junkFiles {
		if ok, _ := filepath.Match(pat, lower); ok {
			return true
		}
	}
	if !strings.Contains(rel, "/") {
		for _, pat := range junkRootFiles {
			if ok, _ := filepath.Match(pat, lower); ok {
				return true
			}
		}
	}
	return false
}

// insideGit reports whether a path is the repository directory or lives inside
// it. Everything under .git is carried verbatim - no junk rules, no
// classification - because .git/logs holds the reflog and dropping it would
// quietly damage the history the archive exists to carry.
func insideGit(rel string) bool {
	return rel == ".git" || strings.HasPrefix(rel, ".git/")
}

// matchExcludes tests a user-supplied -x pattern against both the slash-joined
// path relative to the project root and the entry's own base name, so that both
// "docs/*.pdf" and "*.pdf" do what you would expect.
func matchExcludes(patterns []string, rel, name string) bool {
	for _, pat := range patterns {
		if ok, _ := filepath.Match(pat, rel); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, name); ok {
			return true
		}
		// A bare directory name excludes everything under it.
		if strings.HasPrefix(rel, strings.TrimSuffix(pat, "/")+"/") {
			return true
		}
	}
	return false
}

// classSet turns the manifest's list of excluded classes into a lookup.
func classSet(names []string) map[Class]bool {
	m := map[Class]bool{}
	for _, n := range names {
		m[Class(n)] = true
	}
	return m
}
