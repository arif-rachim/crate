package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"golang.org/x/term"
)

var (
	quiet   bool
	verbose bool
)

const (
	cReset  = "\033[0m"
	cCyan   = "\033[36m"
	cGreen  = "\033[32m"
	cYellow = "\033[33m"
	cRed    = "\033[31m"
	cDim    = "\033[2m"
)

// useColor is decided once at startup. On Windows only the terminals that are
// known to handle VT sequences get colour; old conhost would print the escape
// codes literally.
var useColor = detectColor()

func detectColor() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return false
	}
	if runtime.GOOS == "windows" {
		return os.Getenv("WT_SESSION") != "" || os.Getenv("TERM") != "" || os.Getenv("ANSICON") != ""
	}
	return true
}

func paint(color, s string) string {
	if !useColor {
		return s
	}
	return color + s + cReset
}

// Step announces a new phase of work.
func Step(format string, a ...any) {
	if quiet {
		return
	}
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, paint(cCyan, "==> "+fmt.Sprintf(format, a...)))
}

func Ok(format string, a ...any) {
	if quiet {
		return
	}
	fmt.Fprintln(os.Stderr, "    "+paint(cGreen, fmt.Sprintf(format, a...)))
}

func Info(format string, a ...any) {
	if quiet {
		return
	}
	fmt.Fprintln(os.Stderr, "    "+fmt.Sprintf(format, a...))
}

// Detail only shows up under -v.
func Detail(format string, a ...any) {
	if quiet || !verbose {
		return
	}
	fmt.Fprintln(os.Stderr, "    "+paint(cDim, fmt.Sprintf(format, a...)))
}

func Warn(format string, a ...any) {
	fmt.Fprintln(os.Stderr, "    "+paint(cYellow, "PERINGATAN: "+fmt.Sprintf(format, a...)))
}

// Fail prints an error with optional hints and exits non-zero.
func Fail(msg string, hints ...string) {
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, paint(cRed, "ERROR: "+msg))
	for _, h := range hints {
		fmt.Fprintln(os.Stderr, "       "+paint(cYellow, h))
	}
	os.Exit(1)
}

// progress renders a single rewritten line while walking or streaming.
type progress struct {
	label string
	n     int
	bytes int64
	on    bool
}

func newProgress(label string) *progress {
	return &progress{label: label, on: !quiet && term.IsTerminal(int(os.Stderr.Fd()))}
}

func (p *progress) add(n int, b int64) {
	p.n += n
	p.bytes += b
	if p.on && p.n%200 == 0 {
		fmt.Fprintf(os.Stderr, "\r    %s %d file, %s", p.label, p.n, humanBytes(p.bytes))
	}
}

func (p *progress) done() {
	if p.on {
		fmt.Fprintf(os.Stderr, "\r%s\r", strings.Repeat(" ", 60))
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %sB", float64(n)/float64(div), "KMGTPE"[exp:exp+1])
}
