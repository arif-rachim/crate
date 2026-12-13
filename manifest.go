package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const manifestName = ".crate-manifest.json"

// Archive modes. An archive without a mode predates source mode and is full.
const (
	ModeFull   = "full"
	ModeSource = "source"
)

// manifestVersion is bumped when an older crate would mishandle the archive.
// Version 2 introduced source archives, which must never be restored with the
// wipe-then-extract of a full archive.
const manifestVersion = 2

// GitInfo records where the working tree stood when it was packed, so a restore
// can say what it just put down.
type GitInfo struct {
	Branch string `json:"branch"`
	Head   string `json:"head"`
}

// Manifest is written as the first entry of the tar so that restore can read it
// by streaming a single entry instead of unpacking the whole archive.
type Manifest struct {
	Tool     string    `json:"tool"`
	Version  int       `json:"version"`
	Created  time.Time `json:"created"`
	Host     string    `json:"host"`
	SourceOS string    `json:"source_os"`
	Source   string    `json:"source"`
	Git      *GitInfo  `json:"git"`
	Mode     string    `json:"mode,omitempty"`

	// ExcludedClasses is the contract between the two sides: restore preserves
	// exactly the classes that pack left out. Pack with --include-bundles and
	// the archive carries the bundles, so restore will not keep stale ones.
	ExcludedClasses []string `json:"excluded_classes"`
	ExcludedDirs    []string `json:"excluded_dirs"`

	// SkippedLarge lists the files a source pack left out for their size, so
	// restore does not report the target's copies as stale.
	SkippedLarge []string `json:"skipped_large,omitempty"`

	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

func newManifest(src, mode string, classes []Class, excludedDirs []string, files int, bytes int64) *Manifest {
	host, _ := os.Hostname()
	names := make([]string, 0, len(classes))
	for _, c := range classes {
		names = append(names, string(c))
	}
	return &Manifest{
		Tool:            "crate",
		Version:         manifestVersion,
		Created:         time.Now().UTC(),
		Host:            host,
		SourceOS:        runtime.GOOS,
		Source:          src,
		Git:             gitInfo(src),
		Mode:            mode,
		ExcludedClasses: names,
		ExcludedDirs:    excludedDirs,
		Files:           files,
		Bytes:           bytes,
	}
}

// IsSource reports whether the archive carries only source and must be laid
// over the target instead of replacing it.
func (m *Manifest) IsSource() bool { return m != nil && m.Mode == ModeSource }

func (m *Manifest) encode() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// gitInfo returns nil when git is missing or the directory is not a repository;
// that is not an error, just less to report.
func gitInfo(dir string) *GitInfo {
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	branch, err := gitOutput(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil
	}
	head, err := gitOutput(dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return nil
	}
	return &GitInfo{Branch: branch, Head: head}
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// gitExecModes returns the set of paths git records with mode 100755.
//
// Windows filesystems have no executable bit, so packing there would otherwise
// flatten every script to 0644 and the shell scripts would arrive on Linux
// unrunnable. The git index is the authority on which files are meant to be
// executable, so we read it rather than guessing from the .sh extension.
func gitExecModes(dir string) map[string]bool {
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	cmd := exec.Command("git", "-C", dir, "ls-files", "--stage", "-z")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil
	}
	modes := map[string]bool{}
	for _, rec := range strings.Split(out.String(), "\x00") {
		if rec == "" {
			continue
		}
		// "<mode> <sha> <stage>\t<path>"
		tab := strings.IndexByte(rec, '\t')
		if tab < 0 || !strings.HasPrefix(rec, "100755 ") {
			continue
		}
		modes[rec[tab+1:]] = true
	}
	if len(modes) == 0 {
		return nil
	}
	return modes
}

func jsonDecode(r io.Reader, v any) error {
	return json.NewDecoder(r).Decode(v)
}

// gitTrackedFiles returns every path in the git index, plus each directory that
// leads to one.
//
// This is what keeps the junk rules honest: dropping a file that git tracks
// would hand the other machine a working tree that git immediately reports as
// modified. jai-school, for instance, tracks .idea/ - which the junk list would
// otherwise throw away.
func gitTrackedFiles(dir string) (files map[string]bool, dirs map[string]bool) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, nil
	}
	cmd := exec.Command("git", "-C", dir, "ls-files", "-z")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, nil
	}
	files = map[string]bool{}
	dirs = map[string]bool{}
	for _, p := range strings.Split(out.String(), "\x00") {
		if p == "" {
			continue
		}
		files[p] = true
		for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p, '/') {
			p = p[:i]
			if dirs[p] {
				break
			}
			dirs[p] = true
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	return files, dirs
}
