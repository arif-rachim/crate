package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// A source archive is laid over the target rather than replacing it: the
// target keeps its own .git, dependencies, build output and anything else the
// archive never carried. Nothing is deleted.
//
// Files are compared before they are written. A file whose content matches
// once line endings are ignored is left exactly as it is, so a Windows -> Linux
// trip does not churn every file to CRLF (or back). A file that really changed
// is written with the line endings the target's copy already uses.

type overlayResult struct {
	created  []string
	updated  []string
	same     int
	eolOnly  int
	modeOnly int
	conflict []string
	inArch   map[string]bool
}

func runOverlay(o restoreOptions, man *Manifest, target, archive string) error {
	if st, err := os.Stat(target); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		Info("folder tujuan belum ada, akan dibuat")
		if !o.DryRun {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		}
	} else if !st.IsDir() {
		return fmt.Errorf("%s bukan folder", target)
	}

	Step("Menimpa source di %s (tidak ada yang dihapus)", target)
	res, err := overlay(archive, target, o.Password, o.DryRun)
	if err != nil {
		return err
	}
	reportOverlay(res, o.DryRun)
	if n := len(man.SkippedLarge); n > 0 {
		Info("%d file besar tidak dibawa arsip; yang sudah ada di tujuan dibiarkan", n)
		for _, p := range man.SkippedLarge {
			res.inArch[p] = true // not stale: left out on purpose
		}
	}
	reportStale(target, res.inArch)

	if o.DryRun {
		Step("Dry run - tidak ada yang ditulis")
		return nil
	}
	if err := fixExecBits(target, man); err != nil {
		Warn("perbaikan exec-bit gagal: %v", err)
	}
	Step("Selesai")
	if man.Git != nil {
		Info("source dari %s @ %s; .git di %s tidak disentuh", man.Git.Branch, man.Git.Head, target)
	}
	return nil
}

func overlay(archive, target string, password []byte, dryRun bool) (*overlayResult, error) {
	tr, closer, err := openStream(archive, password)
	if err != nil {
		return nil, err
	}
	defer closer()

	res := &overlayResult{inArch: map[string]bool{}}
	prog := newProgress("membandingkan")
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return res, err
		}
		if hdr.Name == manifestName {
			continue
		}
		path, err := safeJoin(target, hdr.Name)
		if err != nil {
			return res, err
		}
		rel := strings.TrimSuffix(hdr.Name, "/")

		switch hdr.Typeflag {
		case tar.TypeDir:
			if !dryRun {
				if err := os.MkdirAll(path, 0o755); err != nil {
					return res, err
				}
			}
		case tar.TypeSymlink:
			res.inArch[rel] = true
			if cur, err := os.Readlink(path); err == nil && cur == hdr.Linkname {
				res.same++
				continue
			}
			if st, err := os.Lstat(path); err == nil && st.IsDir() {
				res.conflict = append(res.conflict, rel)
				continue
			}
			res.updated = append(res.updated, rel)
			if dryRun {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return res, err
			}
			_ = os.Remove(path)
			if err := os.Symlink(hdr.Linkname, path); err != nil {
				Warn("symlink %s tidak dibuat: %v", rel, err)
			}
		case tar.TypeReg:
			res.inArch[rel] = true
			data, err := io.ReadAll(tr)
			if err != nil {
				return res, err
			}
			if err := overlayFile(res, path, rel, data, hdr, dryRun); err != nil {
				return res, err
			}
			prog.add(1, hdr.Size)
		default:
			Detail("lewati entri bertipe %c: %s", hdr.Typeflag, hdr.Name)
		}
	}
	prog.done()
	return res, nil
}

func overlayFile(res *overlayResult, path, rel string, data []byte, hdr *tar.Header, dryRun bool) error {
	mode := fs.FileMode(hdr.Mode) & fs.ModePerm
	st, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res.created = append(res.created, rel)
	case err != nil:
		return err
	case st.IsDir():
		// Replacing a directory would mean deleting it; overlay never deletes.
		res.conflict = append(res.conflict, rel)
		return nil
	case !st.Mode().IsRegular():
		// A symlink or other oddity where the source has a plain file.
		res.updated = append(res.updated, rel)
		if !dryRun {
			_ = os.Remove(path)
		}
	default:
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, same, eolOnly := reconcile(old, data)
		if same {
			res.same++
			if eolOnly {
				res.eolOnly++
			}
			// Content is settled; only lend a missing exec bit, never take one
			// away (a Windows pack without git cannot know about exec bits).
			if runtime.GOOS != "windows" && mode&0o111 != 0 && st.Mode().Perm()&0o111 == 0 {
				res.modeOnly++
				if !dryRun {
					_ = os.Chmod(path, st.Mode().Perm()|mode&0o111)
				}
			}
			return nil
		}
		data = out
		res.updated = append(res.updated, rel)
	}
	if dryRun {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFile(path, bytes.NewReader(data), mode, hdr)
}

// reconcile compares the target's copy of a file with the archive's. same is
// true when nothing needs writing; eolOnly says the bytes differed only in
// line endings. When the file did change, out is the archive's content
// converted to the line-ending style the target's copy uses.
func reconcile(old, incoming []byte) (out []byte, same, eolOnly bool) {
	if bytes.Equal(old, incoming) {
		return nil, true, false
	}
	if isBinary(old) || isBinary(incoming) {
		return incoming, false, false
	}
	if bytes.Equal(toLF(old), toLF(incoming)) {
		return nil, true, true
	}
	return matchEOL(incoming, old), false, false
}

// isBinary uses git's heuristic: a NUL byte in the first 8000 bytes.
func isBinary(b []byte) bool {
	if len(b) > 8000 {
		b = b[:8000]
	}
	return bytes.IndexByte(b, 0) >= 0
}

func toLF(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

// matchEOL rewrites b to the line endings ref uses: all CRLF or all LF. A
// reference with mixed endings, or with no line breaks at all, tells us
// nothing, and b is returned untouched.
func matchEOL(b, ref []byte) []byte {
	lf := bytes.Count(ref, []byte("\n"))
	crlf := bytes.Count(ref, []byte("\r\n"))
	switch {
	case lf == 0:
		return b
	case crlf == 0:
		return toLF(b)
	case crlf == lf:
		return bytes.ReplaceAll(toLF(b), []byte("\n"), []byte("\r\n"))
	default:
		return b
	}
}

func reportOverlay(res *overlayResult, dryRun bool) {
	created, updated := "baru", "diperbarui"
	if dryRun {
		created, updated = "akan dibuat", "akan diperbarui"
	}
	listFiles(created, res.created, dryRun)
	listFiles(updated, res.updated, dryRun)
	for _, c := range res.conflict {
		Warn("%s di tujuan adalah folder, sedangkan di arsip file - dilewati", c)
	}
	Ok("%d file %s, %d file %s", len(res.created), created, len(res.updated), updated)
	Ok("%d file sama, tidak disalin (%d di antaranya hanya beda line ending CRLF/LF)", res.same, res.eolOnly)
	if res.modeOnly > 0 {
		Info("%d file hanya diberi exec-bit", res.modeOnly)
	}
}

// listFiles shows the paths in a dry run, where they are the point, and only
// with -v otherwise.
func listFiles(verb string, paths []string, dryRun bool) {
	const maxShow = 40
	for i, p := range paths {
		if i >= maxShow {
			if dryRun {
				Info("... dan %d file lagi", len(paths)-maxShow)
			}
			break
		}
		if dryRun {
			Info("%s %s", verb, p)
		} else {
			Detail("%s %s", verb, p)
		}
	}
}

// reportStale names the files the target's git sees (tracked, or untracked and
// not ignored) that the archive did not carry - most likely deleted on the
// source machine. They are only reported: overlay never deletes.
func reportStale(target string, inArch map[string]bool) {
	if _, err := exec.LookPath("git"); err != nil {
		return
	}
	if out, err := gitOutput(target, "rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return
	}
	cmd := exec.Command("git", "-C", target, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return
	}
	var stale []string
	for _, p := range strings.Split(out.String(), "\x00") {
		if p == "" || inArch[p] || isJunkFile(p, filepath.Base(p)) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(target, filepath.FromSlash(p))); err != nil {
			continue
		}
		stale = append(stale, p)
	}
	if len(stale) == 0 {
		return
	}
	sort.Strings(stale)
	Warn("%d file di tujuan tidak ada di arsip (mungkin sudah dihapus di mesin asal) - dibiarkan:", len(stale))
	const maxShow = 20
	for i, p := range stale {
		if i >= maxShow {
			Info("... dan %d file lagi", len(stale)-maxShow)
			break
		}
		Info("  %s", p)
	}
}
