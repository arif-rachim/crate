// crate packs a project directory into a single portable archive and restores
// it onto another machine, leaving that machine's expensive-to-rebuild
// dependency directories (virtualenvs, node_modules, offline bundles) in place.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
)

var version = "dev"

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

var levels = map[string]zstd.EncoderLevel{
	"fast":   zstd.SpeedFastest,
	"normal": zstd.SpeedDefault,
	"better": zstd.SpeedBetterCompression,
	"max":    zstd.SpeedBestCompression,
}

func usage() {
	fmt.Fprintf(os.Stderr, `crate %s - pindahkan project antar mesin tanpa membawa dependensi

PENGGUNAAN
  crate [flag] <folder-project>            pack  -> <nama>-MMDD-HHMM.tar.zst
  crate [flag] <arsip> <folder-tujuan>     restore

Default-nya hanya source code yang dibawa: file yang dilacak git dan file
baru yang tidak di-ignore. .git, isi .gitignore, venv, node_modules dan hasil
build (dist, bin, obj, target, ...) ditinggal. File .env tetap ikut.

Restore arsip source menimpa di atas folder tujuan tanpa menghapus apa pun.
File yang isinya sama (termasuk yang hanya beda line ending CRLF/LF) tidak
disalin; file yang berubah ditulis dengan line ending file lama di tujuan.

Dengan --full, seluruh working tree ikut termasuk .git, dan restore
menghapus isi folder tujuan KECUALI folder dependensi yang tidak dibawa arsip.

FLAG
  -n, --dry-run          tampilkan rencananya, jangan ubah apa pun
      --full             bawa seluruh working tree termasuk .git
      --max-size UKURAN  mode source: lewati file lebih besar dari ini
                         (default 1M; 0 = tanpa batas; .env selalu ikut)
  -o, --out DIR          folder tempat arsip ditulis (default: folder saat ini)
  -l, --level LEVEL      fast | normal | better | max (default normal)
      --include-venv     ikutkan virtualenv
      --include-node-modules
                         ikutkan node_modules
      --include-bundles  ikutkan folder bundle-* offline
  -x, --exclude POLA     buang path/nama yang cocok (boleh diulang)
      --password         enkripsi/dekripsi arsip (diminta interaktif,
                         atau lewat environment CRATE_PASSWORD)
  -q, --quiet            hanya tampilkan error
  -v, --verbose          tampilkan rincian per file
      --version          tampilkan versi

CONTOH
  crate -n jai-school
  crate jai-school
  crate --full jai-school
  crate --include-bundles -l fast jai-school
  crate jai-school-0917-0830.tar.zst jai-school
`, version)
}

// parseArgs permutes flags and positional arguments so that both
// "crate -n jai-school" and "crate jai-school -n" work; Go's flag package stops
// at the first non-flag argument on its own.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

func main() {
	fs := flag.NewFlagSet("crate", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = usage

	var (
		dryRun     bool
		outDir     string
		level      string
		incVenv    bool
		incNM      bool
		incBundles bool
		excludes   stringList
		usePass    bool
		showVer    bool
		full       bool
		maxSize    string
	)
	boolVar := func(p *bool, names ...string) {
		for _, n := range names {
			fs.BoolVar(p, n, false, "")
		}
	}
	boolVar(&dryRun, "n", "dry-run")
	boolVar(&full, "full")
	boolVar(&incVenv, "include-venv")
	boolVar(&incNM, "include-node-modules")
	boolVar(&incBundles, "include-bundles")
	boolVar(&usePass, "password")
	boolVar(&quiet, "q", "quiet")
	boolVar(&verbose, "v", "verbose")
	boolVar(&showVer, "version")
	fs.StringVar(&outDir, "o", "", "")
	fs.StringVar(&outDir, "out", "", "")
	fs.StringVar(&level, "l", "", "")
	fs.StringVar(&level, "level", "", "")
	fs.StringVar(&maxSize, "max-size", "1M", "")
	fs.Var(&excludes, "x", "")
	fs.Var(&excludes, "exclude", "")

	args, err := parseArgs(fs, os.Args[1:])
	if err != nil {
		os.Exit(2)
	}
	if showVer {
		fmt.Println("crate", version)
		return
	}
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}

	if isArchive(args[0]) {
		if len(args) < 2 {
			Fail("mode restore butuh folder tujuan.",
				fmt.Sprintf("contoh: crate %s <folder-tujuan>", filepath.Base(args[0])))
		}
		var pw []byte
		if usePass || looksEncrypted(args[0]) {
			pw, err = readPassword(false)
			if err != nil {
				Fail(err.Error())
			}
		}
		if err := runRestore(restoreOptions{
			Archive:  args[0],
			Target:   args[1],
			Password: pw,
			DryRun:   dryRun,
		}); err != nil {
			Fail(err.Error())
		}
		return
	}

	// Pack.
	if outDir == "" {
		outDir, err = os.Getwd()
		if err != nil {
			Fail(err.Error())
		}
	}
	if st, err := os.Stat(outDir); err != nil || !st.IsDir() {
		Fail(fmt.Sprintf("folder output tidak ada: %s", outDir))
	}

	// Bundle contents are wheels and tarballs, already compressed. Spending a
	// high level on them only burns time, so lower the default when they are
	// included and the user did not ask for a specific level.
	if level == "" {
		if incBundles {
			level = "fast"
		} else {
			level = "normal"
		}
	}
	enc, ok := levels[level]
	if !ok {
		Fail(fmt.Sprintf("level %q tidak dikenal", level), "pilih salah satu: fast, normal, better, max")
	}

	maxBytes, err := parseSize(maxSize)
	if err != nil {
		Fail(err.Error())
	}

	src, err := filepath.Abs(args[0])
	if err != nil {
		Fail(err.Error())
	}
	var pw []byte
	if usePass {
		pw, err = readPassword(true)
		if err != nil {
			Fail(err.Error())
		}
	}

	if err := runPack(packOptions{
		Src:                src,
		OutDir:             outDir,
		Level:              enc,
		IncludeVenv:        incVenv,
		IncludeNodeModules: incNM,
		IncludeBundles:     incBundles,
		Excludes:           excludes,
		Password:           pw,
		DryRun:             dryRun,
		Full:               full,
		MaxSize:            maxBytes,
	}); err != nil {
		Fail(err.Error())
	}
}

// isArchive decides between pack and restore: an existing file with one of our
// extensions means restore.
func isArchive(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".tar.zst") || strings.HasSuffix(lower, ".tar.zst.enc")
}
