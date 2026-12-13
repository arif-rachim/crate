package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Classes that only appear in the report of a source pack: what was left out
// because git ignores it, or because it looks like build output.
const (
	ClassIgnored Class = "gitignore"
	ClassBuild   Class = "build"
)

// buildDirs are build and tool output directories. In source mode they are
// dropped when git does not track them, even if .gitignore forgot them, and
// they are the main line of defence for a folder that is not a git repository.
var buildDirs = map[string]bool{
	"dist":          true,
	"build":         true,
	"out":           true,
	"bin":           true, // .NET
	"obj":           true, // .NET
	"target":        true, // Rust, Maven
	"coverage":      true,
	".next":         true,
	".nuxt":         true,
	".svelte-kit":   true,
	".angular":      true,
	".turbo":        true,
	".parcel-cache": true,
	".gradle":       true,
	".cache":        true,
	".vs":           true,
}

func isBuildDir(name string) bool { return buildDirs[strings.ToLower(name)] }

// gitView is what git says about the working tree: which paths it tracks and
// which it ignores. Ignored directories come back collapsed (--directory), so
// a 50 000-file build tree costs one entry.
type gitView struct {
	tracked      map[string]bool
	trackedDirs  map[string]bool
	ignoredFiles map[string]bool
	ignoredDirs  map[string]bool
}

// loadGitView returns nil when git is missing or root is not inside a work
// tree; source mode then falls back to the built-in rules alone.
func loadGitView(root string) *gitView {
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	if out, err := gitOutput(root, "rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return nil
	}
	v := &gitView{
		tracked:      map[string]bool{},
		trackedDirs:  map[string]bool{},
		ignoredFiles: map[string]bool{},
		ignoredDirs:  map[string]bool{},
	}
	if files, dirs := gitTrackedFiles(root); files != nil {
		v.tracked, v.trackedDirs = files, dirs
	}
	cmd := exec.Command("git", "-C", root, "ls-files", "-z",
		"--others", "--ignored", "--exclude-standard", "--directory")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil
	}
	for _, p := range strings.Split(out.String(), "\x00") {
		switch {
		case p == "":
		case strings.HasSuffix(p, "/"):
			v.ignoredDirs[strings.TrimSuffix(p, "/")] = true
		default:
			v.ignoredFiles[p] = true
		}
	}
	return v
}

// walkSource collects only what a fresh clone plus the working-tree edits would
// hold: tracked files, untracked files git does not ignore, and every .env file
// as a reference, ignored or not. .git, ignored paths, dependency directories
// and build output stay behind.
func walkSource(o packOptions) (*walkResult, error) {
	res := &walkResult{}
	root := o.Src
	git := loadGitView(root)
	if git == nil {
		Warn("%s bukan repo git (atau git tidak terpasang): .gitignore tidak dipakai, hanya aturan bawaan", root)
	}
	tracked := func(rel string) bool { return git != nil && git.tracked[rel] }
	trackedDir := func(rel string) bool { return git != nil && git.trackedDirs[rel] }

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			Warn("lewati %s: %v", p, err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		name := d.Name()

		// The repository itself, and a submodule's .git file, never travel.
		if name == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			// A directory git tracks files in is source, whatever its name:
			// descend and let the per-file rules decide.
			if trackedDir(rel) {
				if matchExcludes(o.Excludes, rel, name) {
					Detail("exclude dir %s", rel)
					return fs.SkipDir
				}
				return nil
			}
			if cls := ClassifyDir(p, name); cls != ClassNone && o.skips(cls) {
				res.skipped = append(res.skipped, skippedDir{rel: rel, path: p, class: cls})
				return fs.SkipDir
			}
			if isJunkDir(name) {
				res.junk++
				return fs.SkipDir
			}
			if git != nil && git.ignoredDirs[rel] {
				res.skipped = append(res.skipped, skippedDir{rel: rel, path: p, class: ClassIgnored})
				res.collectEnv(p, rel)
				return fs.SkipDir
			}
			if isBuildDir(name) {
				res.skipped = append(res.skipped, skippedDir{rel: rel, path: p, class: ClassBuild})
				return fs.SkipDir
			}
			if matchExcludes(o.Excludes, rel, name) {
				Detail("exclude dir %s", rel)
				return fs.SkipDir
			}
			return nil
		}

		isEnv := isEnvFile(name)
		if matchExcludes(o.Excludes, rel, name) {
			Detail("exclude file %s", rel)
			return nil
		}
		if !tracked(rel) && !isEnv {
			if git != nil && git.ignoredFiles[rel] {
				res.ignored++
				return nil
			}
			if isJunkFile(rel, name) {
				res.junk++
				return nil
			}
		}
		if !isEnv && o.MaxSize > 0 {
			if info, ierr := d.Info(); ierr == nil && info.Mode().IsRegular() && info.Size() > o.MaxSize {
				res.large = append(res.large, largeFile{rel: rel, size: info.Size()})
				return nil
			}
		}
		res.addFile(p, rel, d, isEnv)
		return nil
	})
	return res, err
}

// parseSize reads a size such as 1M, 500K, 1.5MB, 2g or a plain byte count.
// Units are binary (1K = 1024 bytes). "0" disables the limit.
func parseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	t = strings.TrimSuffix(strings.TrimSuffix(t, "IB"), "B")
	mult := float64(1)
	if n := len(t); n > 0 {
		switch t[n-1] {
		case 'K':
			mult, t = 1<<10, t[:n-1]
		case 'M':
			mult, t = 1<<20, t[:n-1]
		case 'G':
			mult, t = 1<<30, t[:n-1]
		}
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("ukuran %q tidak dikenal; contoh: 1M, 500K, 2G, 0 untuk tanpa batas", s)
	}
	return int64(v * mult), nil
}

func isEnvFile(name string) bool { return strings.HasPrefix(name, ".env") }

// collectEnv picks the .env files out of a directory that is otherwise left
// behind - an ignored config/ folder, say. Dependency, junk and build
// directories inside it are not entered: a .env inside node_modules belongs to
// a package, not to the project.
func (res *walkResult) collectEnv(dir, relDir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p == dir {
				return nil
			}
			if name == ".git" || isJunkDir(name) || isBuildDir(name) || ClassifyDir(p, name) != ClassNone {
				return fs.SkipDir
			}
			return nil
		}
		if !isEnvFile(name) {
			return nil
		}
		sub, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return nil
		}
		res.addFile(p, relDir+"/"+filepath.ToSlash(sub), d, true)
		return nil
	})
}
