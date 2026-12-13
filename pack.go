package main

import (
	"archive/tar"
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

type packOptions struct {
	Src                string
	OutDir             string
	Level              zstd.EncoderLevel
	IncludeVenv        bool
	IncludeNodeModules bool
	IncludeBundles     bool
	Excludes           []string
	Password           []byte
	DryRun             bool
	// Full carries the whole working tree, .git included, and restore wipes
	// the target first. Without it only the source travels: what git tracks
	// plus untracked files it does not ignore, and every .env file.
	Full bool
	// MaxSize drops files larger than this many bytes in source mode; .env
	// files are exempt. 0 means no limit.
	MaxSize int64
}

type largeFile struct {
	rel  string
	size int64
}

type walkEntry struct {
	rel  string
	path string
	info fs.FileInfo
	link string // symlink target, empty otherwise
}

type skippedDir struct {
	rel   string
	path  string
	class Class
}

type walkResult struct {
	dirs     []walkEntry
	files    []walkEntry
	skipped  []skippedDir
	junk     int
	ignored  int
	large    []largeFile
	envFiles []string
	bytes    int64
}

// excludedClasses is the set of classes this pack leaves out. It goes into the
// manifest and drives what restore preserves on the other machine.
func (o packOptions) excludedClasses() []Class {
	var out []Class
	if !o.IncludeVenv {
		out = append(out, ClassVenv)
	}
	if !o.IncludeNodeModules {
		out = append(out, ClassNodeModules)
	}
	if !o.IncludeBundles {
		out = append(out, ClassBundle)
	}
	return out
}

func (o packOptions) skips(c Class) bool {
	switch c {
	case ClassVenv:
		return !o.IncludeVenv
	case ClassNodeModules:
		return !o.IncludeNodeModules
	case ClassBundle:
		return !o.IncludeBundles
	}
	return false
}

// walkProject collects everything that goes into the archive. Classified
// directories are pruned with fs.SkipDir, so their contents are never even
// listed - that is what keeps a 2.8 GB wheel mirror from costing anything.
func walkProject(o packOptions) (*walkResult, error) {
	if !o.Full {
		return walkSource(o)
	}
	res := &walkResult{}
	root := o.Src
	trackedFiles, trackedDirs := gitTrackedFiles(root)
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
		inGit := insideGit(rel)

		if d.IsDir() {
			if inGit {
				if info, ierr := d.Info(); ierr == nil {
					res.dirs = append(res.dirs, walkEntry{rel: rel, path: p, info: info})
				}
				return nil
			}
			if cls := ClassifyDir(p, name); cls != ClassNone && o.skips(cls) {
				if trackedDirs[rel] {
					Warn("%s dilewati sebagai %s padahal dilacak git; working tree di mesin tujuan akan terlihat kotor", rel, cls)
				}
				res.skipped = append(res.skipped, skippedDir{rel: rel, path: p, class: cls})
				return fs.SkipDir
			}
			// A junk directory that git tracks is not junk. Descend into it and
			// let the per-file rule decide, so tracked files survive and
			// untracked cache siblings do not.
			if isJunkDir(name) && !trackedDirs[rel] {
				res.junk++
				return fs.SkipDir
			}
			if matchExcludes(o.Excludes, rel, name) {
				Detail("exclude dir %s", rel)
				return fs.SkipDir
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			res.dirs = append(res.dirs, walkEntry{rel: rel, path: p, info: info})
			return nil
		}

		// .env files are carried deliberately: the whole point is a working
		// tree you can start on immediately, not a `git archive`.
		isEnv := strings.HasPrefix(name, ".env")
		if !inGit && !isEnv && !trackedFiles[rel] {
			if isJunkFile(rel, name) {
				res.junk++
				return nil
			}
		}
		if !inGit && matchExcludes(o.Excludes, rel, name) {
			Detail("exclude file %s", rel)
			return nil
		}

		res.addFile(p, rel, d, isEnv)
		return nil
	})
	return res, err
}

// addFile records one file for the archive. Symlinks travel as symlinks;
// sockets, devices and the like are skipped.
func (res *walkResult) addFile(p, rel string, d fs.DirEntry, isEnv bool) {
	info, err := d.Info()
	if err != nil {
		return
	}
	e := walkEntry{rel: rel, path: p, info: info}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, lerr := os.Readlink(p)
		if lerr != nil {
			Warn("symlink %s tidak terbaca, dilewati", rel)
			return
		}
		e.link = target
	} else if !info.Mode().IsRegular() {
		Detail("lewati file non-reguler %s", rel)
		return
	} else {
		res.bytes += info.Size()
	}
	if isEnv {
		res.envFiles = append(res.envFiles, rel)
	}
	res.files = append(res.files, e)
}

func runPack(o packOptions) error {
	st, err := os.Stat(o.Src)
	if err != nil {
		return fmt.Errorf("folder project tidak terbaca: %w", err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s bukan folder", o.Src)
	}

	Step("Memindai %s", o.Src)
	res, err := walkProject(o)
	if err != nil {
		return err
	}

	sort.Slice(res.skipped, func(i, j int) bool { return res.skipped[i].rel < res.skipped[j].rel })
	reportSkips(res, o.DryRun || verbose)
	if o.Full {
		Info("mode full: .git dan seluruh working tree ikut")
		Info("%d file, %s akan masuk arsip (%d item sampah dilewati)", len(res.files), humanBytes(res.bytes), res.junk)
	} else {
		reportLarge(res, o.MaxSize)
		Info("mode source: hanya source code, tanpa .git dan tanpa yang di-ignore")
		Info("%d file, %s akan masuk arsip (%d file di-ignore, %d item sampah dilewati)",
			len(res.files), humanBytes(res.bytes), res.ignored, res.junk)
	}
	if len(res.envFiles) > 0 {
		Ok("%d file .env ikut terbawa: %s", len(res.envFiles), strings.Join(res.envFiles, ", "))
	} else {
		Warn("tidak ada file .env yang ditemukan di project ini")
	}

	base := filepath.Base(o.Src) + "-" + time.Now().Format("0102-1504")
	ext := ".tar.zst"
	if o.Password != nil {
		ext = ".tar.zst.enc"
	}
	out := uniquePath(o.OutDir, base, ext)

	excluded := make([]string, 0, len(res.skipped))
	for _, s := range res.skipped {
		excluded = append(excluded, s.rel)
	}
	mode := ModeSource
	if o.Full {
		mode = ModeFull
	}
	man := newManifest(o.Src, mode, o.excludedClasses(), excluded, len(res.files), res.bytes)
	for _, l := range res.large {
		man.SkippedLarge = append(man.SkippedLarge, l.rel)
	}

	if o.DryRun {
		Step("Dry run - tidak ada yang ditulis")
		Info("arsip yang akan dibuat: %s", out)
		if man.Git != nil {
			Info("git: %s @ %s (%s)", man.Git.Branch, man.Git.Head, gitCarriedNote(o.Full))
		}
		return nil
	}

	Step("Menulis %s", filepath.Base(out))
	if err := writeArchive(out, o, res, man); err != nil {
		os.Remove(out)
		return err
	}

	outInfo, err := os.Stat(out)
	if err != nil {
		return err
	}
	ratio := ""
	if res.bytes > 0 {
		ratio = fmt.Sprintf(" (%.0f%% dari %s)", float64(outInfo.Size())/float64(res.bytes)*100, humanBytes(res.bytes))
	}
	Ok("%s - %s%s", out, humanBytes(outInfo.Size()), ratio)
	if man.Git != nil {
		Ok("git: %s @ %s (%s)", man.Git.Branch, man.Git.Head, gitCarriedNote(o.Full))
	}
	Info("bongkar di mesin tujuan: crate %s <folder-tujuan>", filepath.Base(out))
	return nil
}

// reportLarge always lists the files dropped for their size, biggest first:
// unlike a cache directory, a large file may well be something you wanted.
func reportLarge(res *walkResult, limit int64) {
	if len(res.large) == 0 {
		return
	}
	sort.Slice(res.large, func(i, j int) bool { return res.large[i].size > res.large[j].size })
	var total int64
	for _, l := range res.large {
		total += l.size
	}
	Warn("%d file lebih besar dari %s dilewati (%s); pakai --max-size untuk mengubah batasnya:",
		len(res.large), humanBytes(limit), humanBytes(total))
	const maxShow = 40
	for i, l := range res.large {
		if i >= maxShow && !verbose {
			Info("  ... dan %d file lagi (-v untuk semua)", len(res.large)-maxShow)
			break
		}
		Info("  %-50s %s", l.rel, humanBytes(l.size))
	}
}

func gitCarriedNote(full bool) string {
	if full {
		return "riwayat ikut terbawa"
	}
	return "hanya dicatat, .git tidak ikut"
}

// reportSkips lists the pruned directories. Their sizes are only measured when
// the answer is the point of the run (--dry-run or -v); on a normal pack we
// refuse to walk them at all.
func reportSkips(res *walkResult, withSize bool) {
	if len(res.skipped) == 0 {
		return
	}
	for _, s := range res.skipped {
		if withSize {
			n, b := dirStats(s.path)
			Info("dilewati %-34s %-13s %s, %d file", s.rel, "["+string(s.class)+"]", humanBytes(b), n)
			continue
		}
		Info("dilewati %-34s [%s]", s.rel, s.class)
	}
}

func writeArchive(out string, o packOptions, res *walkResult, man *Manifest) error {
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()

	bw := bufio.NewWriterSize(f, 1<<20)

	var sink io.Writer = bw
	var enc *encWriter
	if o.Password != nil {
		enc, err = newEncWriter(bw, o.Password)
		if err != nil {
			return err
		}
		sink = enc
	}

	zw, err := zstd.NewWriter(sink,
		zstd.WithEncoderLevel(o.Level),
		zstd.WithEncoderConcurrency(runtime.NumCPU()))
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)

	// Executable bits are taken from the git index when packing on Windows,
	// where the filesystem cannot tell us.
	var execModes map[string]bool
	if runtime.GOOS == "windows" {
		execModes = gitExecModes(o.Src)
		if execModes != nil {
			Detail("%d file executable dipulihkan dari index git", len(execModes))
		}
	}

	if err := writeManifestEntry(tw, man); err != nil {
		return err
	}
	for _, d := range res.dirs {
		if err := writeEntry(tw, d, execModes); err != nil {
			return err
		}
	}
	prog := newProgress("mengarsipkan")
	for _, fl := range res.files {
		if err := writeEntry(tw, fl, execModes); err != nil {
			return err
		}
		prog.add(1, fl.info.Size())
	}
	prog.done()

	if err := tw.Close(); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if enc != nil {
		if err := enc.Close(); err != nil {
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

func writeManifestEntry(tw *tar.Writer, man *Manifest) error {
	body, err := man.encode()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:     manifestName,
		Mode:     0o644,
		Size:     int64(len(body)),
		ModTime:  man.Created,
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = tw.Write(body)
	return err
}

func writeEntry(tw *tar.Writer, e walkEntry, execModes map[string]bool) error {
	hdr, err := tar.FileInfoHeader(e.info, e.link)
	if err != nil {
		return err
	}
	hdr.Name = e.rel
	if e.info.IsDir() {
		hdr.Name += "/"
	}
	hdr.Format = tar.FormatPAX
	// Ownership is meaningless on the other machine and would only leak the
	// packing user's ids.
	hdr.Uid, hdr.Gid = 0, 0
	hdr.Uname, hdr.Gname = "", ""

	if runtime.GOOS == "windows" {
		// Windows reports 0666/0444; normalise so the archive carries sane
		// POSIX modes rather than whatever the FAT-era mapping produced.
		switch {
		case e.info.IsDir():
			hdr.Mode = 0o755
		case execModes[e.rel]:
			hdr.Mode = 0o755
		default:
			hdr.Mode = 0o644
		}
	}

	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if hdr.Typeflag != tar.TypeReg {
		return nil
	}
	src, err := os.Open(e.path)
	if err != nil {
		return err
	}
	defer src.Close()
	n, err := io.Copy(tw, src)
	if err != nil {
		return err
	}
	if n != hdr.Size {
		return fmt.Errorf("%s berubah ukuran saat diarsipkan", e.rel)
	}
	return nil
}
