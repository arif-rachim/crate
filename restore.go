package main

import (
	"archive/tar"
	"bufio"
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

	"github.com/klauspost/compress/zstd"
)

type restoreOptions struct {
	Archive  string
	Target   string
	Password []byte
	DryRun   bool
}

// guardTarget refuses the paths where a selective wipe would be a catastrophe.
// This is a hard refusal rather than a prompt: the tool has no interactive
// confirmation by design, so the guard has to be absolute.
func guardTarget(target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}

	if abs == filepath.VolumeName(abs)+string(filepath.Separator) || abs == "/" {
		return fmt.Errorf("menolak menulis ke root filesystem: %s", abs)
	}
	for _, env := range []string{"HOME", "USERPROFILE"} {
		if h := os.Getenv(env); h != "" {
			if hc, err := filepath.Abs(h); err == nil && filepath.Clean(hc) == abs {
				return fmt.Errorf("menolak menulis ke home directory: %s", abs)
			}
		}
	}
	trimmed := strings.Trim(strings.TrimPrefix(abs, filepath.VolumeName(abs)), string(filepath.Separator))
	if trimmed == "" || len(strings.Split(trimmed, string(filepath.Separator))) < 2 {
		return fmt.Errorf("folder tujuan terlalu dekat ke root, terlalu berisiko: %s", abs)
	}
	return nil
}

// openStream builds the reader chain for an archive: file -> [decrypt] -> zstd.
func openStream(path string, password []byte) (*tar.Reader, func() error, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	var src io.Reader = bufio.NewReaderSize(f, 1<<20)
	if password != nil {
		er, err := newEncReader(src, password)
		if err != nil {
			f.Close()
			return nil, nil, err
		}
		src = er
	}
	zr, err := zstd.NewReader(src)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	closer := func() error {
		zr.Close()
		return f.Close()
	}
	return tar.NewReader(zr), closer, nil
}

// readManifest streams just the first entry. The archive is opened a second
// time for the extraction pass, which keeps both passes simple streams.
func readManifest(path string, password []byte) (*Manifest, error) {
	tr, closer, err := openStream(path, password)
	if err != nil {
		return nil, err
	}
	defer closer()
	hdr, err := tr.Next()
	if err != nil {
		return nil, err
	}
	if hdr.Name != manifestName {
		return nil, nil // an archive from somewhere else; fall back to defaults
	}
	return decodeManifest(tr)
}

func decodeManifest(r io.Reader) (*Manifest, error) {
	var m Manifest
	if err := jsonDecode(r, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// findPreserved walks the target and returns the directories whose class the
// archive left out. .git is never descended into: it is always removed, and it
// holds thousands of directories that can never be preserved.
func findPreserved(target string, classes map[Class]bool) ([]string, error) {
	var found []string
	var rec func(dir string) error
	rec = func(dir string) error {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil //nolint:nilerr // an unreadable dir just gets deleted
		}
		for _, e := range ents {
			if !e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if e.Name() == ".git" {
				continue
			}
			if cls := ClassifyDir(p, e.Name()); cls != ClassNone && classes[cls] {
				found = append(found, p)
				continue
			}
			if err := rec(p); err != nil {
				return err
			}
		}
		return nil
	}
	if err := rec(target); err != nil {
		return nil, err
	}
	sort.Strings(found)
	return found, nil
}

// wipe deletes everything in target except the preserved directories and the
// ancestors they need to stay reachable. The old .git goes with it, which is
// the point: the history always comes from the archive.
func wipe(target string, preserved []string, dryRun bool) (deleted []string, err error) {
	keep := map[string]bool{}
	ancestors := map[string]bool{}
	for _, p := range preserved {
		keep[p] = true
		for d := filepath.Dir(p); isInside(target, d) && d != target; d = filepath.Dir(d) {
			ancestors[d] = true
		}
	}

	var rec func(dir string) error
	rec = func(dir string) error {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range ents {
			p := filepath.Join(dir, e.Name())
			if keep[p] {
				continue
			}
			if e.IsDir() && ancestors[p] {
				if err := rec(p); err != nil {
					return err
				}
				continue
			}
			rel, _ := filepath.Rel(target, p)
			deleted = append(deleted, filepath.ToSlash(rel))
			if dryRun {
				continue
			}
			if err := removeAllForce(p); err != nil {
				return fmt.Errorf("gagal menghapus %s: %w", p, err)
			}
		}
		return nil
	}
	err = rec(target)
	return deleted, err
}

func runRestore(o restoreOptions) error {
	if _, err := os.Stat(o.Archive); err != nil {
		return fmt.Errorf("arsip tidak terbaca: %w", err)
	}
	if err := guardTarget(o.Target); err != nil {
		return err
	}
	target, err := filepath.Abs(o.Target)
	if err != nil {
		return err
	}
	archive, err := filepath.Abs(o.Archive)
	if err != nil {
		return err
	}

	Step("Membaca %s", filepath.Base(archive))
	man, err := readManifest(archive, o.Password)
	if err != nil {
		return err
	}
	if man != nil && man.Version > manifestVersion {
		return fmt.Errorf("arsip dibuat oleh crate yang lebih baru (manifest versi %d); perbarui crate di mesin ini dulu", man.Version)
	}
	if man.IsSource() {
		Info("dibuat %s di %s (%s), mode source", man.Created.Local().Format("2006-01-02 15:04"), man.Host, man.SourceOS)
		Info("%d file, %s", man.Files, humanBytes(man.Bytes))
		return runOverlay(o, man, target, archive)
	}
	classNames := []string{}
	if man != nil {
		classNames = man.ExcludedClasses
		Info("dibuat %s di %s (%s)", man.Created.Local().Format("2006-01-02 15:04"), man.Host, man.SourceOS)
		if man.Git != nil {
			Info("git: %s @ %s", man.Git.Branch, man.Git.Head)
		}
		Info("%d file, %s", man.Files, humanBytes(man.Bytes))
	} else {
		Warn("arsip tanpa manifest crate; memakai daftar bawaan")
		for _, c := range AllClasses {
			classNames = append(classNames, string(c))
		}
	}
	classes := classSet(classNames)

	targetExists := true
	if st, err := os.Stat(target); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		targetExists = false
	} else if !st.IsDir() {
		return fmt.Errorf("%s bukan folder", target)
	}

	var preserved, deleted []string
	if targetExists {
		// An archive sitting inside the folder about to be wiped would delete
		// itself mid-restore; the common case is scp-ing it next to the project.
		if isInside(target, archive) {
			tmp := filepath.Join(os.TempDir(), filepath.Base(archive))
			Info("arsip ada di dalam folder tujuan, disalin dulu ke %s", tmp)
			if !o.DryRun {
				if err := copyFile(archive, tmp); err != nil {
					return err
				}
				archive = tmp
			}
		}

		preserved, err = findPreserved(target, classes)
		if err != nil {
			return err
		}
		Step("Membersihkan %s", target)
		for _, p := range preserved {
			rel, _ := filepath.Rel(target, p)
			Ok("dipertahankan %s", filepath.ToSlash(rel))
		}
		if len(preserved) == 0 {
			Info("tidak ada venv/node_modules/bundle yang bisa dipertahankan di sini")
		}
		deleted, err = wipe(target, preserved, o.DryRun)
		if err != nil {
			return err
		}
		reportDeletions(deleted, o.DryRun)
	} else {
		Info("folder tujuan belum ada, akan dibuat")
		if !o.DryRun {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		}
	}

	if o.DryRun {
		Step("Dry run - tidak ada yang dihapus atau diekstrak")
		return nil
	}

	Step("Mengekstrak ke %s", target)
	n, err := extract(archive, target, o.Password)
	if err != nil {
		return err
	}
	Ok("%d entri diekstrak", n)

	if err := fixExecBits(target, man); err != nil {
		Warn("perbaikan exec-bit gagal: %v", err)
	}

	Step("Selesai")
	if man != nil && man.Git != nil {
		Ok("working tree di %s sekarang ada di %s @ %s", target, man.Git.Branch, man.Git.Head)
	}
	if len(preserved) > 0 {
		Info("%d folder dependensi dipertahankan dari mesin ini - kalau lockfile berubah,", len(preserved))
		Info("jalankan `uv sync` / `npm ci` sendiri.")
	}
	return nil
}

func reportDeletions(deleted []string, dryRun bool) {
	verb := "dihapus"
	if dryRun {
		verb = "akan dihapus"
	}
	const maxShow = 40
	for i, d := range deleted {
		if i >= maxShow {
			Info("... dan %d item lagi", len(deleted)-maxShow)
			break
		}
		Detail("%s %s", verb, d)
	}
	Info("%d item %s", len(deleted), verb)
}

func extract(archive, target string, password []byte) (int, error) {
	tr, closer, err := openStream(archive, password)
	if err != nil {
		return 0, err
	}
	defer closer()

	type dirMeta struct {
		path string
		hdr  *tar.Header
	}
	var dirs []dirMeta
	count := 0
	prog := newProgress("mengekstrak")

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return count, err
		}
		if hdr.Name == manifestName {
			continue
		}
		path, err := safeJoin(target, hdr.Name)
		if err != nil {
			return count, err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return count, err
			}
			dirs = append(dirs, dirMeta{path: path, hdr: hdr})
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return count, err
			}
			_ = os.Remove(path)
			if err := os.Symlink(hdr.Linkname, path); err != nil {
				// Creating symlinks on Windows needs privileges; losing one is
				// better than aborting the whole restore.
				Warn("symlink %s tidak dibuat: %v", hdr.Name, err)
				continue
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return count, err
			}
			if err := writeFile(path, tr, fs.FileMode(hdr.Mode)&fs.ModePerm, hdr); err != nil {
				return count, err
			}
		default:
			Detail("lewati entri bertipe %c: %s", hdr.Typeflag, hdr.Name)
			continue
		}
		count++
		prog.add(1, hdr.Size)
	}
	prog.done()

	// Directory modes and times are applied last, after their contents stopped
	// touching them.
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Chmod(dirs[i].path, fs.FileMode(dirs[i].hdr.Mode)&fs.ModePerm)
		_ = os.Chtimes(dirs[i].path, dirs[i].hdr.ModTime, dirs[i].hdr.ModTime)
	}
	return count, nil
}

func writeFile(path string, r io.Reader, mode fs.FileMode, hdr *tar.Header) error {
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		// A leftover read-only file (git objects) needs its bit cleared first.
		if errors.Is(err, fs.ErrPermission) {
			_ = os.Chmod(path, 0o600)
			f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		}
		if err != nil {
			return err
		}
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return os.Chtimes(path, hdr.ModTime, hdr.ModTime)
}

// fixExecBits is the safety net for archives packed on Windows without git
// available, where the tar could not carry executable bits. On the normal path
// the modes in the tar are already right and this does nothing.
func fixExecBits(target string, man *Manifest) error {
	if runtime.GOOS == "windows" || man == nil || man.SourceOS != "windows" {
		return nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	modes := gitExecModes(target)
	if modes == nil {
		return nil
	}
	fixed := 0
	for rel := range modes {
		p := filepath.Join(target, filepath.FromSlash(rel))
		st, err := os.Stat(p)
		if err != nil || st.Mode()&0o111 != 0 {
			continue
		}
		if err := os.Chmod(p, st.Mode()|0o755); err == nil {
			fixed++
		}
	}
	if fixed > 0 {
		Ok("%d file executable dipulihkan dari index git", fixed)
	}
	return nil
}
