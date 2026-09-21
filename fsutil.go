package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// removeAllForce deletes a tree, coping with read-only files.
//
// Git marks every object file in .git read-only. On Windows that attribute
// makes os.RemoveAll fail with a permission error, so on failure we clear the
// write protection across the tree and try once more. os.Chmod maps the write
// bit onto the Windows read-only attribute, so the same code works everywhere.
func removeAllForce(path string) error {
	err := os.RemoveAll(path)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
	return os.RemoveAll(path)
}

// dirStats walks a directory for reporting purposes only. It is deliberately
// never called on the default pack path, because walking a 2.8 GB wheel mirror
// just to print its size would defeat the point of pruning it.
func dirStats(path string) (files int, bytes int64) {
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // unreadable entries simply do not count
		}
		if fi, err := d.Info(); err == nil {
			files++
			bytes += fi.Size()
		}
		return nil
	})
	return
}

// safeJoin resolves a tar entry name inside root and refuses anything that
// would escape it (the "zip slip" class of bug), including absolute paths,
// drive letters and ../ traversal.
func safeJoin(root, name string) (string, error) {
	if name == "" {
		return "", errors.New("nama entri kosong")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, string(filepath.Separator)) {
		return "", fmt.Errorf("entri berpath absolut ditolak: %s", name)
	}
	if len(clean) > 1 && clean[1] == ':' {
		return "", fmt.Errorf("entri dengan drive letter ditolak: %s", name)
	}
	target := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("entri keluar dari folder tujuan ditolak: %s", name)
	}
	return target, nil
}

// copyFile is used to move an archive out of the directory that is about to be
// wiped.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// isInside reports whether path sits under dir.
func isInside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// uniquePath appends -2, -3 ... until the name is free, so two packs in the
// same minute do not clobber each other.
func uniquePath(dir, base, ext string) string {
	p := filepath.Join(dir, base+ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
	}
}
