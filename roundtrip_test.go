package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// buildSource lays out a project that exercises every rule at once.
func buildSource(t *testing.T, root string) {
	t.Helper()
	write(t, filepath.Join(root, "main.go"), "package main")
	write(t, filepath.Join(root, "run.sh"), "#!/bin/sh\necho hi")
	if err := os.Chmod(filepath.Join(root, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Every .env must come along - that is the whole point of packing the
	// working tree instead of running git archive.
	write(t, filepath.Join(root, ".env"), "ROOT=1")
	write(t, filepath.Join(root, ".env.docker"), "DOCKER=1")
	write(t, filepath.Join(root, "backend", ".env"), "BACKEND=1")
	write(t, filepath.Join(root, "frontend", ".env"), "FRONTEND=1")

	write(t, filepath.Join(root, "frontend", "src", "app.ts"), "export {}")
	write(t, filepath.Join(root, "environment", "notes.txt"), "bukan venv")
	write(t, filepath.Join(root, "docs", "fixture.zip"), "zip palsu tapi konten project")

	// Carried history.
	write(t, filepath.Join(root, ".git", "config"), "[core]")
	write(t, filepath.Join(root, ".git", "logs", "HEAD"), "reflog")

	// All of these must be left out.
	write(t, filepath.Join(root, "backend", ".venv", "pyvenv.cfg"), "home = /usr")
	write(t, filepath.Join(root, "backend", ".venv", "lib", "big"), strings.Repeat("x", 100))
	write(t, filepath.Join(root, "frontend", "node_modules", "pkg", "index.js"), "module")
	write(t, filepath.Join(root, "node_modules_bak", "stale.js"), "stale")
	write(t, filepath.Join(root, "venv-backup", "anything"), "stale")
	write(t, filepath.Join(root, "env", "pyvenv.cfg"), "home = /usr")
	write(t, filepath.Join(root, "backend", "bundle-backend", "torch.whl"), "wheel")
	write(t, filepath.Join(root, "backend", "__pycache__", "x.pyc"), "pyc")
	write(t, filepath.Join(root, "backend", "logs", "app.log"), "log")
	write(t, filepath.Join(root, "tmp", "scratch.txt"), "scratch")
	write(t, filepath.Join(root, "old-archive.7z"), "arsip lama")
}

// buildTarget is the other machine: it already has dependencies installed and a
// stale checkout with its own history.
func buildTarget(t *testing.T, root string) {
	t.Helper()
	write(t, filepath.Join(root, "backend", ".venv", "pyvenv.cfg"), "home = /usr")
	write(t, filepath.Join(root, "backend", ".venv", "MESIN-TUJUAN"), "punya target")
	write(t, filepath.Join(root, "frontend", "node_modules", "MESIN-TUJUAN"), "punya target")
	write(t, filepath.Join(root, "backend", "bundle-backend", "MESIN-TUJUAN"), "punya target")
	write(t, filepath.Join(root, "SAMPAH-HARUS-HILANG.txt"), "sampah")
	write(t, filepath.Join(root, "backend", "kode-lama.py"), "lama")
	write(t, filepath.Join(root, ".git", "config"), "[core] riwayat-lama")
	write(t, filepath.Join(root, ".git", "OBJEK-LAMA"), "lama")
	// Git leaves its objects read-only; on Windows that used to defeat deletion.
	_ = os.Chmod(filepath.Join(root, ".git", "OBJEK-LAMA"), 0o444)
}

func TestRoundTripFull(t *testing.T) {
	quiet = true
	base := t.TempDir()
	src := filepath.Join(base, "jai-school")
	target := filepath.Join(base, "target", "jai-school")
	outDir := filepath.Join(base, "out")
	buildSource(t, src)
	buildTarget(t, target)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := runPack(packOptions{Src: src, OutDir: outDir, Level: zstd.SpeedFastest, Full: true}); err != nil {
		t.Fatalf("pack: %v", err)
	}
	archives, _ := filepath.Glob(filepath.Join(outDir, "jai-school-*.tar.zst"))
	if len(archives) != 1 {
		t.Fatalf("mau 1 arsip, dapat %v", archives)
	}
	archive := archives[0]

	// A dry run must change nothing at all.
	before := snapshot(t, target)
	if err := runRestore(restoreOptions{Archive: archive, Target: target, DryRun: true}); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if after := snapshot(t, target); after != before {
		t.Fatal("dry run mengubah folder tujuan")
	}

	if err := runRestore(restoreOptions{Archive: archive, Target: target}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	mustExist := []string{
		"main.go", "run.sh",
		".env", ".env.docker", "backend/.env", "frontend/.env",
		"frontend/src/app.ts", "environment/notes.txt", "docs/fixture.zip",
		".git/config", ".git/logs/HEAD",
		// Preserved from the target machine.
		"backend/.venv/MESIN-TUJUAN",
		"frontend/node_modules/MESIN-TUJUAN",
		"backend/bundle-backend/MESIN-TUJUAN",
	}
	for _, rel := range mustExist {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel))); err != nil {
			t.Errorf("hilang setelah restore: %s", rel)
		}
	}

	mustNotExist := []string{
		"SAMPAH-HARUS-HILANG.txt", "backend/kode-lama.py", ".git/OBJEK-LAMA",
		"node_modules_bak", "venv-backup", "env", "tmp", "old-archive.7z",
		"backend/__pycache__", "backend/logs",
		// The source venv/node_modules must never have been archived.
		"backend/.venv/lib", "frontend/node_modules/pkg",
	}
	for _, rel := range mustNotExist {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel))); err == nil {
			t.Errorf("masih ada setelah restore: %s", rel)
		}
	}

	// The history in place must be the one the archive carried.
	if b, _ := os.ReadFile(filepath.Join(target, ".git", "config")); string(b) != "[core]" {
		t.Errorf(".git/config bukan dari arsip: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "backend", ".env")); string(b) != "BACKEND=1" {
		t.Errorf("backend/.env salah isi: %q", b)
	}

	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(target, "run.sh"))
		if err != nil || st.Mode()&0o111 == 0 {
			t.Errorf("run.sh kehilangan exec-bit: %v", st.Mode())
		}
	}
}

func TestRoundTripEncrypted(t *testing.T) {
	quiet = true
	base := t.TempDir()
	src := filepath.Join(base, "proj")
	target := filepath.Join(base, "out", "proj")
	write(t, filepath.Join(src, "a.txt"), "rahasia")
	write(t, filepath.Join(src, ".env"), "TOKEN=abc")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}

	pw := []byte("kata-sandi-rahasia")
	if err := runPack(packOptions{Src: src, OutDir: base, Level: zstd.SpeedFastest, Password: pw}); err != nil {
		t.Fatalf("pack: %v", err)
	}
	archives, _ := filepath.Glob(filepath.Join(base, "proj-*.tar.zst.enc"))
	if len(archives) != 1 {
		t.Fatalf("mau 1 arsip terenkripsi, dapat %v", archives)
	}
	if !looksEncrypted(archives[0]) {
		t.Fatal("arsip tidak dikenali sebagai terenkripsi")
	}
	// The plaintext must not be sitting in the file.
	raw, _ := os.ReadFile(archives[0])
	if strings.Contains(string(raw), "TOKEN=abc") {
		t.Fatal("isi .env terbaca polos di dalam arsip terenkripsi")
	}
	if err := runRestore(restoreOptions{Archive: archives[0], Target: target, Password: []byte("salah")}); err == nil {
		t.Fatal("password salah diterima")
	}
	if err := runRestore(restoreOptions{Archive: archives[0], Target: target, Password: pw}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(target, ".env")); string(b) != "TOKEN=abc" {
		t.Errorf(".env salah isi: %q", b)
	}
}

// snapshot renders the tree as a stable string so a dry run can be proven inert.
func snapshot(t *testing.T, root string) string {
	t.Helper()
	var sb strings.Builder
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		sb.WriteString(filepath.ToSlash(rel))
		if !fi.IsDir() {
			sb.WriteString(":" + fi.Mode().String())
		}
		sb.WriteString("\n")
		return nil
	})
	return sb.String()
}
