package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/adnair2024/term-manga/internal/tui"
	"github.com/adnair2024/term-manga/internal/version"
)

func main() {
	if code, done := parseFlags(os.Args[1:], os.Stdout, os.Stderr); done {
		os.Exit(code)
	}
	m, err := tui.New()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

const usage = `mangapipeline: search MangaDex and Mangapill, download chapters as .cbz,
convert them for a Kindle with KCC, and add them to Calibre.

Usage: mangapipeline [-version]

Run with no arguments to open the TUI. Keys are listed at the bottom of
each screen.

Environment:
  MANGA_DIR   where downloads go (default ~/Manga)

Flags:
`

// parseFlags handles -version and -help. done is true when the program should
// exit with code instead of starting the TUI.
func parseFlags(args []string, stdout, stderr io.Writer) (code int, done bool) {
	fs := flag.NewFlagSet("mangapipeline", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0, true
		}
		return 2, true
	}
	if *showVersion {
		fmt.Fprintln(stdout, "mangapipeline", version.Version)
		return 0, true
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q; search from inside the TUI\n", fs.Arg(0))
		return 2, true
	}
	return 0, false
}
