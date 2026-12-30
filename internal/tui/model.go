// Package tui is the Bubble Tea front end.
package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/adnair2024/term-manga/internal/download"
	"github.com/adnair2024/term-manga/internal/mangadex"
	"github.com/adnair2024/term-manga/internal/mangapill"
	"github.com/adnair2024/term-manga/internal/pipeline"
	"github.com/adnair2024/term-manga/internal/source"
)

type screen int

const (
	screenSearch screen = iota
	screenResults
	screenChapters
	screenDownload
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	cursorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("212")).Bold(true)
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	okStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	selectedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
)

// Messages.
type (
	searchDoneMsg struct {
		manga []source.Manga
		warn  error // a source that failed while others still answered
	}
	chaptersDoneMsg struct {
		chapters []source.Chapter
		external int
	}
	errMsg          struct{ err error }
	pageProgressMsg struct{ done, total int }
	stageMsg        struct{ name string }
	chapterDoneMsg  struct {
		number string
		err    error
	}
	mergeDoneMsg     struct{ errs []error }
	mergeProgressMsg struct{ done, total int }
)

type Model struct {
	sources []source.Source
	root    string

	screen  screen
	input   textinput.Model
	spin    spinner.Model
	bar     progress.Model
	loading bool
	err     error
	width   int
	height  int

	results   []source.Manga
	cursor    int
	resultIdx int // results row the chapter list was opened from
	manga     source.Manga

	chapters []source.Chapter
	selected map[int]bool
	jump     string          // chapter number being typed to jump to
	have     map[string]bool // chapter number -> .cbz already on disk

	// download state
	queue                 []source.Chapter
	qIdx                  int
	pageDone              int
	pageTot               int
	stage                 string
	convert               bool
	merge                 bool // convert per-volume merged EPUBs instead of one per chapter
	okChs                 []source.Chapter
	nOK                   int // chapters finished OK in this run
	nFail                 int // chapters that failed in this run
	mergeDone, mergeTotal int
	log                   []string
	progCh                chan tea.Msg
	cancel                context.CancelFunc
	finished              bool
	stopping              bool // esc was pressed; finish the current step and stop
}

func New() (Model, error) {
	root, err := download.Root()
	if err != nil {
		return Model{}, err
	}
	ti := textinput.New()
	ti.Placeholder = "search MangaDex and Mangapill..."
	ti.Focus()
	ti.CharLimit = 100
	ti.Width = 40

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return Model{
		sources: []source.Source{mangadex.New(), mangapill.New()},
		root:    root,
		input:   ti,
		spin:    sp,
		bar:     progress.New(progress.WithDefaultGradient(), progress.WithWidth(40)),
	}, nil
}

func (m Model) Init() tea.Cmd { return tea.Batch(textinput.Blink, m.spin.Tick) }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case progress.FrameMsg:
		model, cmd := m.bar.Update(msg)
		m.bar = model.(progress.Model)
		return m, cmd

	case errMsg:
		m.loading, m.err = false, msg.err
		return m, nil

	case searchDoneMsg:
		m.loading = false
		m.results, m.cursor = msg.manga, 0
		if len(m.results) == 0 {
			m.err = fmt.Errorf("no results")
			return m, nil
		}
		m.screen, m.err = screenResults, msg.warn
		return m, nil

	case chaptersDoneMsg:
		m.loading = false
		m.chapters, m.cursor = msg.chapters, 0
		m.selected = map[int]bool{}
		m.refreshHave()
		if len(m.chapters) == 0 {
			if msg.external > 0 {
				m.err = fmt.Errorf("all %d English chapters are external links (e.g. MANGA Plus) and can't be downloaded; try another entry", msg.external)
			} else {
				m.err = fmt.Errorf("no English chapters found")
			}
			return m, nil
		}
		m.screen = screenChapters
		return m, nil

	case stageMsg:
		if !m.stopping {
			m.stage = msg.name
		}
		return m, waitProgress(m.progCh)

	case mergeProgressMsg:
		m.mergeDone, m.mergeTotal = msg.done, msg.total
		return m, waitProgress(m.progCh)

	case pageProgressMsg:
		if !m.stopping {
			m.stage = "downloading"
		}
		m.pageDone, m.pageTot = msg.done, msg.total
		cmd := m.bar.SetPercent(float64(msg.done) / float64(msg.total))
		return m, tea.Batch(cmd, waitProgress(m.progCh))

	case chapterDoneMsg:
		if m.stopping {
			// The chapter was cancelled (or had just finished); end the run
			// here and skip the merge.
			if msg.err != nil {
				m.log = append(m.log, dimStyle.Render("■ stopped at Ch. "+msg.number))
			} else {
				m.nOK++
				m.log = append(m.log, okStyle.Render("✓ Ch. "+msg.number))
			}
			m.finished = true
			return m, nil
		}
		if msg.err != nil {
			m.log = append(m.log, errStyle.Render("✗ Ch. "+msg.number+": "+msg.err.Error()))
			m.nFail++
		} else {
			m.nOK++
			m.log = append(m.log, okStyle.Render("✓ Ch. "+msg.number))
			m.okChs = append(m.okChs, m.queue[m.qIdx])
		}
		m.qIdx++
		if m.qIdx >= len(m.queue) {
			if m.merge && len(m.okChs) > 0 {
				m.pageDone, m.pageTot, m.stage = 0, 0, "merging"
				return m, m.mergeCmd()
			}
			m.finished = true
			return m, nil
		}
		m.pageDone, m.pageTot, m.stage = 0, 0, ""
		dl := m.downloadCmd()
		return m, tea.Batch(m.bar.SetPercent(0), dl)

	case mergeDoneMsg:
		m.mergeDone = m.mergeTotal
		for _, err := range msg.errs {
			m.log = append(m.log, errStyle.Render("✗ "+err.Error()))
		}
		switch {
		case m.stopping:
			m.log = append(m.log, dimStyle.Render("■ stopped before every volume was merged"))
		case len(msg.errs) == 0:
			m.log = append(m.log, okStyle.Render("✓ merged volumes imported to Calibre"))
		}
		m.finished = true
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	if m.screen == screenSearch {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	}
	if m.loading {
		return m, nil
	}

	switch m.screen {
	case screenSearch:
		switch key {
		case "enter":
			q := strings.TrimSpace(m.input.Value())
			if q == "" {
				return m, nil
			}
			m.loading, m.err = true, nil
			return m, m.searchCmd(q)
		case "esc":
			return m, tea.Quit
		}
		m.err = nil
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd

	case screenResults:
		switch key {
		case "up", "k":
			m.cursor = max(0, m.cursor-1)
		case "down", "j":
			m.cursor = min(len(m.results)-1, m.cursor+1)
		case "pgup":
			m.cursor = max(0, m.cursor-10)
		case "pgdown":
			m.cursor = min(len(m.results)-1, m.cursor+10)
		case "home", "g":
			m.cursor = 0
		case "end", "G":
			m.cursor = len(m.results) - 1
		case "enter":
			m.manga, m.resultIdx = m.results[m.cursor], m.cursor
			m.loading, m.err = true, nil
			return m, m.chaptersCmd(m.manga)
		case "esc", "q":
			m.screen, m.err = screenSearch, nil
		}

	case screenChapters:
		if m.typeJump(key) {
			return m, nil
		}
		switch key {
		case "up", "k":
			m.cursor = max(0, m.cursor-1)
		case "down", "j":
			m.cursor = min(len(m.chapters)-1, m.cursor+1)
		case "pgup":
			m.cursor = max(0, m.cursor-10)
		case "pgdown":
			m.cursor = min(len(m.chapters)-1, m.cursor+10)
		case "home", "g":
			m.cursor = 0
		case "end", "G":
			m.cursor = len(m.chapters) - 1
		case " ":
			// Delete rather than store false, so len(m.selected) stays the
			// number of selected chapters (the header and "a" rely on it).
			if m.selected[m.cursor] {
				delete(m.selected, m.cursor)
			} else {
				m.selected[m.cursor] = true
			}
		case "f": // select from the cursor to the last chapter
			for i := m.cursor; i < len(m.chapters); i++ {
				m.selected[i] = true
			}
		case "a":
			all := len(m.selected) == len(m.chapters)
			m.selected = map[int]bool{}
			if !all {
				for i := range m.chapters {
					m.selected[i] = true
				}
			}
		case "enter", "c", "m":
			m.convert, m.merge, m.okChs = key == "c" || key == "m", key == "m", nil
			m.nOK, m.nFail, m.mergeDone, m.mergeTotal = 0, 0, 0, 0
			for i, c := range m.chapters {
				if m.selected[i] {
					m.queue = append(m.queue, c)
				}
			}
			if len(m.queue) == 0 {
				m.queue = []source.Chapter{m.chapters[m.cursor]}
			}
			if m.convert {
				if err := pipeline.CheckTools(); err != nil {
					m.queue, m.err = nil, err
					return m, nil
				}
			}
			m.err, m.stopping = nil, false
			m.screen, m.qIdx, m.log, m.finished = screenDownload, 0, nil, false
			dl := m.downloadCmd()
			return m, dl
		case "esc", "q":
			// Return to the series that was opened, not the top of the list.
			m.screen, m.cursor, m.err = screenResults, m.resultIdx, nil
		}

	case screenDownload:
		if !m.finished && (key == "esc" || key == "q") && !m.stopping {
			// Cancel the chapter or volume in progress; its Done message
			// then ends the run instead of starting the next one.
			m.stopping, m.stage = true, "stopping"
			if m.cancel != nil {
				m.cancel()
			}
			return m, nil
		}
		if m.finished && (key == "esc" || key == "q" || key == "enter") {
			// The cursor is untouched while downloading, so keeping it returns
			// to the chapter the run started from instead of chapter 1.
			m.queue, m.screen = nil, screenChapters
			m.refreshHave()
		}
	}
	return m, nil
}

// typeJump handles typing a chapter number on the chapter screen. Digits and
// "." build the number, backspace edits it, enter moves the cursor to the
// first chapter at or after it, and esc cancels. It reports whether the key
// was used, so enter and esc only download or go back when nothing is typed.
func (m *Model) typeJump(key string) bool {
	switch {
	case len(key) == 1 && (key[0] >= '0' && key[0] <= '9' || key == "." && m.jump != ""):
		if len(m.jump) < 8 {
			m.jump += key
		}
		return true
	case m.jump == "":
		return false
	case key == "backspace":
		m.jump = m.jump[:len(m.jump)-1]
	case key == "esc":
		m.jump = ""
	case key == "enter":
		if want, err := strconv.ParseFloat(m.jump, 64); err == nil {
			m.cursor = len(m.chapters) - 1
			for i, c := range m.chapters {
				if n, err := strconv.ParseFloat(c.Number, 64); err == nil && n >= want {
					m.cursor = i
					break
				}
			}
		}
		m.jump = ""
	default:
		// Any other key drops the number and does its usual job.
		m.jump = ""
		return false
	}
	return true
}

// refreshHave records which chapters of the current series are already
// downloaded.
func (m *Model) refreshHave() {
	m.have = make(map[string]bool, len(m.chapters))
	for _, c := range m.chapters {
		if _, err := os.Stat(download.ChapterPath(m.root, m.manga.Title, c.Number)); err == nil {
			m.have[c.Number] = true
		}
	}
}

// sourceFor returns the source a result came from.
func (m Model) sourceFor(name string) source.Source {
	for _, s := range m.sources {
		if s.Name() == name {
			return s
		}
	}
	return m.sources[0]
}

// searchCmd searches every source in parallel. A source that fails is skipped
// unless all of them fail.
func (m Model) searchCmd(q string) tea.Cmd {
	return func() tea.Msg {
		type res struct {
			manga []source.Manga
			err   error
		}
		out := make([]res, len(m.sources))
		var wg sync.WaitGroup
		for i, s := range m.sources {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out[i].manga, out[i].err = s.Search(context.Background(), q)
			}()
		}
		wg.Wait()
		var all []source.Manga
		var errs []string
		for i, r := range out {
			if r.err != nil {
				errs = append(errs, m.sources[i].Name()+": "+r.err.Error())
				continue
			}
			all = append(all, r.manga...)
		}
		if len(errs) == 0 {
			return searchDoneMsg{manga: all}
		}
		joined := strings.Join(errs, "; ")
		if len(all) == 0 {
			return errMsg{fmt.Errorf("%s", joined)}
		}
		// Say which source failed, or its series would just look missing.
		return searchDoneMsg{all, fmt.Errorf("%s (showing results from the other sources)", joined)}
	}
}

func (m Model) chaptersCmd(manga source.Manga) tea.Cmd {
	src := m.sourceFor(manga.Source)
	return func() tea.Msg {
		c, ext, err := src.Chapters(context.Background(), manga.ID)
		if err != nil {
			return errMsg{err}
		}
		return chaptersDoneMsg{c, ext}
	}
}

// mergeCmd fuses the downloaded chapters into volumes with KCC and imports each
// into Calibre. Progress is reported through m.progCh, whose waiter is still armed.
func (m *Model) mergeCmd() tea.Cmd {
	series, root, progCh := m.manga.Title, m.root, m.progCh
	vols := pipeline.GroupVolumes(m.okChs, pipeline.MaxVolumeChapters)
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		var errs []error
		for i, v := range vols {
			if ctx.Err() != nil {
				break // stopped from the download screen
			}
			progCh <- mergeProgressMsg{i, len(vols)}
			progCh <- stageMsg{"merging " + v.Label}
			cbzs := make([]string, len(v.Chapters))
			for i, c := range v.Chapters {
				cbzs[i] = download.ChapterPath(root, series, c.Number)
			}
			title := series + " - " + v.Label
			out := pipeline.MergedPath(filepath.Dir(cbzs[0]), download.SafeName(series), download.SafeName(v.Label))
			if err := pipeline.ConvertMerged(ctx, cbzs, title, out); err != nil {
				if ctx.Err() != nil {
					break // a cancelled KCC run is not a failure
				}
				errs = append(errs, fmt.Errorf("%s: %w", v.Label, err))
				continue
			}
			progCh <- stageMsg{"importing " + v.Label}
			if err := pipeline.Ingest(ctx, out, title, series, strconv.FormatFloat(v.Index, 'f', -1, 64)); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", v.Label, err))
			}
		}
		return mergeDoneMsg{errs}
	}
}

// downloadCmd downloads the current queue entry. Page progress flows through
// m.progCh, which is created once per queue run.
func (m *Model) downloadCmd() tea.Cmd {
	first := m.qIdx == 0
	if first {
		// One fresh channel and one waiter per run; the waiter re-arms itself on
		// every progress message, so later chapters must not start another.
		m.progCh = make(chan tea.Msg, 16)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	ch := m.queue[m.qIdx]
	series, src, root, progCh := m.manga.Title, m.sourceFor(m.manga.Source), m.root, m.progCh
	convert := m.convert && !m.merge // merge mode converts once, after all downloads

	run := func() tea.Msg {
		defer cancel()
		dest := download.ChapterPath(root, series, ch.Number)
		if _, statErr := os.Stat(dest); statErr != nil {
			// Only ask the source for page URLs when we need them; MangaDex
			// rate-limits that endpoint.
			urls, err := src.PageURLs(ctx, ch.ID)
			if err != nil {
				return chapterDoneMsg{ch.Number, err}
			}
			err = download.CBZ(ctx, dest, urls, src.Referer(), func(done, total int) {
				select {
				case progCh <- pageProgressMsg{done, total}:
				default: // UI is behind; drop the update
				}
			})
			if err != nil {
				return chapterDoneMsg{ch.Number, err}
			}
		}
		if !convert {
			return chapterDoneMsg{ch.Number, nil}
		}
		title := fmt.Sprintf("%s - Ch. %s", series, ch.Number)
		progCh <- stageMsg{"converting"}
		epub, err := pipeline.Convert(ctx, dest, title)
		if err != nil {
			return chapterDoneMsg{ch.Number, err}
		}
		progCh <- stageMsg{"importing to Calibre"}
		return chapterDoneMsg{ch.Number, pipeline.Ingest(ctx, epub, title, series, ch.Number)}
	}
	if first {
		return tea.Batch(run, waitProgress(progCh))
	}
	return run
}

func waitProgress(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m Model) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Manga Pipeline") + "\n\n")

	switch m.screen {
	case screenSearch:
		b.WriteString(m.input.View() + "\n\n")
		if m.loading {
			b.WriteString(m.spin.View() + " searching...\n")
		}
		b.WriteString(m.help("enter search • esc quit"))

	case screenResults:
		b.WriteString(fmt.Sprintf("Results (%d)\n\n", len(m.results)))
		start, end := window(m.cursor, len(m.results), m.listHeight())
		for i := start; i < end; i++ {
			r := m.results[i]
			line := dimStyle.Render("["+r.Source+"] ") + r.Title
			if r.Year > 0 {
				line += dimStyle.Render(" (" + strconv.Itoa(r.Year) + ")")
			}
			b.WriteString(m.row(i == m.cursor, "", line))
		}
		if m.loading {
			b.WriteString("\n" + m.spin.View() + " loading chapters...\n")
		}
		b.WriteString("\n" + m.help("↑/↓ move • pgup/pgdn page • enter chapters • esc back"))

	case screenChapters:
		b.WriteString(fmt.Sprintf("%s — %d chapters, %d selected", m.manga.Title, len(m.chapters), len(m.selected)))
		if m.jump != "" {
			b.WriteString(cursorStyle.Render("  go to Ch. "+m.jump) + dimStyle.Render(" (enter jump • esc cancel)"))
		}
		b.WriteString("\n\n")
		start, end := window(m.cursor, len(m.chapters), m.listHeight())
		for i := start; i < end; i++ {
			c := m.chapters[i]
			mark := "[ ] "
			if m.selected[i] {
				mark = selectedStyle.Render("[x] ")
			}
			line := "Ch. " + c.Number
			if m.have[c.Number] {
				line += okStyle.Render(" ✓")
			}
			if c.Title != "" {
				line += dimStyle.Render(" " + c.Title)
			}
			b.WriteString(m.row(i == m.cursor, mark, line))
		}
		b.WriteString("\n" + m.help("0-9 go to chapter • space toggle • f select from here to end • a all • enter download • c per-chapter convert+Calibre • m merge into volumes+Calibre (cursor chapter if none selected) • esc back"))

	case screenDownload:
		fmt.Fprintf(&b, "%s\n\n", titleStyle.Render("Downloading "+m.manga.Title)+dimStyle.Render("  → "+m.root))
		b.WriteString(m.recentLog() + "\n")
		fmt.Fprintf(&b, "%s  %s\n\n", okStyle.Render(fmt.Sprintf("✓ %d", m.nOK)), failCount(m.nFail))
		total := len(m.queue)
		switch {
		case m.finished:
			done := okStyle.Render("Done.")
			if m.stopping {
				done = dimStyle.Render("Stopped.")
			}
			fmt.Fprintf(&b, "%s\n%s\n", m.bar.ViewAs(1), done+" "+dimStyle.Render("enter/esc back"))
		case m.qIdx >= len(m.queue):
			// Every chapter is downloaded; the merge/import stage is running.
			b.WriteString(dimStyle.Render(fmt.Sprintf("Volumes %d/%d", m.mergeDone, m.mergeTotal)) + "\n")
			b.WriteString(m.bar.ViewAs(ratio(m.mergeDone, m.mergeTotal)) + "\n\n")
			fmt.Fprintf(&b, "%s %s\n", m.spin.View(), m.stage)
		default:
			cur := m.queue[m.qIdx]
			fmt.Fprintf(&b, "%s\n%s\n\n", dimStyle.Render(fmt.Sprintf("Overall: chapter %d/%d", m.qIdx+1, total)),
				m.bar.ViewAs(ratio(m.qIdx, total)))
			fmt.Fprintf(&b, "%s Ch. %s  %s", m.spin.View(), cur.Number, m.stage)
			if m.stage == "downloading" || m.stage == "" {
				fmt.Fprintf(&b, "  page %d/%d\n%s", m.pageDone, m.pageTot, m.bar.View())
			}
		}
		if !m.finished && !m.stopping {
			b.WriteString("\n\n" + m.help("esc stop • ctrl+c quit"))
		}
	}

	if m.err != nil {
		b.WriteString("\n\n" + m.wrap(errStyle).Render("error: "+m.err.Error()))
	}
	return lipgloss.NewStyle().Padding(1, 2).Render(b.String()) + "\n"
}

// wrap returns style limited to the space inside the view's padding, so long
// lines wrap instead of running off a narrow terminal.
func (m Model) wrap(style lipgloss.Style) lipgloss.Style {
	if m.width > 4 {
		return style.Width(m.width - 4)
	}
	return style
}

// help renders a key hint line, wrapped to the terminal width.
func (m Model) help(s string) string { return m.wrap(dimStyle).Render(s) }

// row renders one list line. It is cut to the terminal width, because a long
// chapter title that wrapped would push the list taller than the window.
func (m Model) row(active bool, prefix, text string) string {
	line := "  " + prefix + text
	if active {
		line = cursorStyle.Render("> ") + prefix + text
	}
	if m.width > 4 {
		line = lipgloss.NewStyle().MaxWidth(m.width - 4).Render(line)
	}
	return line + "\n"
}

func (m Model) listHeight() int {
	if m.height == 0 {
		return 15
	}
	return max(5, m.height-10)
}

// window returns the [start,end) slice of a list of n items that keeps cursor visible.
func window(cursor, n, h int) (int, int) {
	if n <= h {
		return 0, n
	}
	start := min(max(0, cursor-h/2), n-h)
	return start, start + h
}

func ratio(done, total int) float64 {
	if total <= 0 {
		return 0
	}
	return float64(done) / float64(total)
}

func failCount(n int) string {
	if n == 0 {
		return dimStyle.Render("✗ 0")
	}
	return errStyle.Render(fmt.Sprintf("✗ %d", n))
}

// recentLog returns the newest log lines that fit, with a note for the rest.
func (m Model) recentLog() string {
	room := 10
	if m.height > 0 {
		room = max(3, m.height-16)
	}
	lines := m.log
	var hidden int
	if len(lines) > room {
		hidden = len(lines) - room
		lines = lines[hidden:]
	}
	var b strings.Builder
	if hidden > 0 {
		b.WriteString(dimStyle.Render(fmt.Sprintf("… %d earlier", hidden)) + "\n")
	}
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	return b.String()
}
