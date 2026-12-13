package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestSourceRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git tidak ada")
	}
	quiet = true
	base := t.TempDir()
	src := filepath.Join(base, "proj")
	target := filepath.Join(base, "target", "proj")
	outDir := filepath.Join(base, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Source machine: LF everywhere.
	write(t, filepath.Join(src, ".gitignore"), "dist/\n*.secret\n.env\nconfig/local/\n")
	write(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() {}\n")
	write(t, filepath.Join(src, "same.txt"), "baris satu\nbaris dua\n")
	write(t, filepath.Join(src, "changed.txt"), "versi baru\nbaris dua\n")
	write(t, filepath.Join(src, "lf-target.txt"), "baru\n")
	write(t, filepath.Join(src, "logo.bin"), "\x00\x01\r\n\x02")
	write(t, filepath.Join(src, "bin", "tracked.sh"), "#!/bin/sh\n") // tracked: survives the build-dir rule
	big := strings.Repeat("v", 2<<20)
	write(t, filepath.Join(src, "assets", "intro.mp4"), big) // tracked, but too big
	write(t, filepath.Join(src, "assets", "small.png"), "kecil")
	gitRun(t, src, "init", "-q")
	gitRun(t, src, "add", ".")
	gitRun(t, src, "commit", "-q", "-m", "init")

	write(t, filepath.Join(src, "new-untracked.go"), "package main\n")
	write(t, filepath.Join(src, ".env"), "ROOT=1")                       // ignored, still carried
	write(t, filepath.Join(src, "config", "local", ".env.dev"), "DEV=1") // inside ignored dir, still carried
	write(t, filepath.Join(src, "config", "local", "big.dat"), "besar")
	write(t, filepath.Join(src, "dist", "app.js"), "built")
	write(t, filepath.Join(src, "key.secret"), "rahasia")
	write(t, filepath.Join(src, "target", "debug", "app"), "rust build")    // not in .gitignore
	write(t, filepath.Join(src, "obj", "Debug", "x.dll"), "dotnet build")   // not in .gitignore
	write(t, filepath.Join(src, "frontend", "node_modules", "p.js"), "dep") // not in .gitignore
	write(t, filepath.Join(src, "app.log"), "log")
	write(t, filepath.Join(src, "backend", ".env.big"), big) // .env never dropped for size

	// Target machine: an older checkout with Windows line endings, its own
	// history, dependencies and build output.
	write(t, filepath.Join(target, "same.txt"), "baris satu\r\nbaris dua\r\n")
	write(t, filepath.Join(target, "changed.txt"), "versi lama\r\nbaris dua\r\n")
	write(t, filepath.Join(target, "lf-target.txt"), "lama\n")
	write(t, filepath.Join(target, ".git", "config"), "[core] punya target")
	write(t, filepath.Join(target, "frontend", "node_modules", "MESIN-TUJUAN"), "x")
	write(t, filepath.Join(target, "dist", "MESIN-TUJUAN"), "x")
	write(t, filepath.Join(target, "hanya-di-tujuan.txt"), "x")
	write(t, filepath.Join(target, "assets", "intro.mp4"), "video lama di tujuan")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(target, "same.txt"), old, old); err != nil {
		t.Fatal(err)
	}

	if err := runPack(packOptions{Src: src, OutDir: outDir, Level: zstd.SpeedFastest, MaxSize: 1 << 20}); err != nil {
		t.Fatalf("pack: %v", err)
	}
	archives, _ := filepath.Glob(filepath.Join(outDir, "proj-*.tar.zst"))
	if len(archives) != 1 {
		t.Fatalf("mau 1 arsip, dapat %v", archives)
	}

	before := snapshot(t, target)
	if err := runRestore(restoreOptions{Archive: archives[0], Target: target, DryRun: true}); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if after := snapshot(t, target); after != before {
		t.Fatal("dry run mengubah folder tujuan")
	}

	if err := runRestore(restoreOptions{Archive: archives[0], Target: target}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	want := map[string]string{
		// Line endings only: untouched, still CRLF.
		"same.txt": "baris satu\r\nbaris dua\r\n",
		// Really changed: written, in the target's CRLF style.
		"changed.txt":           "versi baru\r\nbaris dua\r\n",
		"lf-target.txt":         "baru\n",
		"logo.bin":              "\x00\x01\r\n\x02",
		"main.go":               "package main\n\nfunc main() {}\n",
		"bin/tracked.sh":        "#!/bin/sh\n",
		"new-untracked.go":      "package main\n",
		".env":                  "ROOT=1",
		"config/local/.env.dev": "DEV=1",
		// The target's own things stay.
		".git/config":                        "[core] punya target",
		"frontend/node_modules/MESIN-TUJUAN": "x",
		"dist/MESIN-TUJUAN":                  "x",
		"hanya-di-tujuan.txt":                "x",
		"assets/small.png":                   "kecil",
		"backend/.env.big":                   big,
		// Too big to carry: the target's own copy is left alone.
		"assets/intro.mp4": "video lama di tujuan",
	}
	for rel, content := range want {
		b, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("hilang: %s", rel)
			continue
		}
		if string(b) != content {
			t.Errorf("%s = %q, mau %q", rel, b, content)
		}
	}
	for _, rel := range []string{
		"dist/app.js", "key.secret", "config/local/big.dat", "target", "obj",
		"frontend/node_modules/p.js", "app.log", ".git/HEAD",
	} {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel))); err == nil {
			t.Errorf("tidak boleh terbawa: %s", rel)
		}
	}
	if st, _ := os.Stat(filepath.Join(target, "same.txt")); !st.ModTime().Equal(old) {
		t.Error("same.txt ditulis ulang padahal hanya beda line ending")
	}
}

func TestReconcile(t *testing.T) {
	cases := []struct {
		name, old, in, out string
		same, eol          bool
	}{
		{"identik", "a\nb\n", "a\nb\n", "", true, false},
		{"hanya crlf", "a\r\nb\r\n", "a\nb\n", "", true, true},
		{"hanya lf di tujuan", "a\nb\n", "a\r\nb\r\n", "", true, true},
		{"berubah, tujuan crlf", "a\r\nb\r\n", "a\nc\n", "a\r\nc\r\n", false, false},
		{"berubah, tujuan lf", "a\nb\n", "a\r\nc\r\n", "a\nc\n", false, false},
		{"berubah, tujuan campur", "a\r\nb\n", "x\r\ny\n", "x\r\ny\n", false, false},
		{"spasi bukan line ending", "a \n", "a\n", "a\n", false, false},
		{"binary tidak dikonversi", "\x00a\r\n", "\x00a\n", "\x00a\n", false, false},
	}
	for _, c := range cases {
		out, same, eol := reconcile([]byte(c.old), []byte(c.in))
		if same != c.same || eol != c.eol || (!same && !bytes.Equal(out, []byte(c.out))) {
			t.Errorf("%s: dapat (%q, %v, %v), mau (%q, %v, %v)", c.name, out, same, eol, c.out, c.same, c.eol)
		}
	}
}

func TestParseSize(t *testing.T) {
	cases := map[string]int64{
		"1M": 1 << 20, "1mb": 1 << 20, "1MiB": 1 << 20, "500K": 500 << 10,
		"1.5M": 3 << 19, "2G": 2 << 30, "2048": 2048, "0": 0,
	}
	for in, want := range cases {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; mau %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "-1M", "1X"} {
		if _, err := parseSize(bad); err == nil {
			t.Errorf("parseSize(%q) mestinya error", bad)
		}
	}
}

func TestMaxSizeIgnoredInFull(t *testing.T) {
	quiet = true
	src := t.TempDir()
	write(t, filepath.Join(src, "video.mp4"), strings.Repeat("v", 2048))
	res, err := walkProject(packOptions{Src: src, Full: true, MaxSize: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.files) != 1 || len(res.large) != 0 {
		t.Errorf("mode full tidak boleh melewati file besar: files=%d large=%d", len(res.files), len(res.large))
	}
}
