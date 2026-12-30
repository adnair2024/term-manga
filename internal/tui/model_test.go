package tui

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/adnair2024/term-manga/internal/source"
)

// After the last chapter downloads in merge mode, qIdx == len(queue) while the
// merge runs. Rendering that state must not index past the queue.
func TestViewWhileMerging(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m.screen = screenDownload
	m.queue = []source.Chapter{{ID: "a", Number: "1"}}
	m.qIdx = len(m.queue)
	m.stage = "merging Vol. 1"
	m.mergeDone, m.mergeTotal = 3, 41
	if v := m.View(); !strings.Contains(v, "merging Vol. 1") {
		t.Fatalf("stage missing from view:\n%s", v)
	} else if !strings.Contains(v, "Volumes 3/41") {
		t.Fatalf("merge progress missing from view:\n%s", v)
	}
}

func TestRecentLogTrims(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		m.log = append(m.log, "line")
	}
	if got := strings.Count(m.recentLog(), "line"); got != 10 {
		t.Fatalf("showed %d lines, want 10", got)
	}
	if !strings.Contains(m.recentLog(), "90 earlier") {
		t.Fatal("missing hidden-count note")
	}
}

func chapterModel(t *testing.T, n int) Model {
	t.Helper()
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m.screen = screenChapters
	m.selected = map[int]bool{}
	for i := 1; i <= n; i++ {
		m.chapters = append(m.chapters, source.Chapter{ID: strconv.Itoa(i), Number: strconv.Itoa(i)})
	}
	return m
}

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		var msg tea.KeyMsg
		if k == " " {
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
		} else {
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

// Deselecting a chapter used to leave a false entry in the map, so the header
// still counted it and "a" thought everything was selected.
func TestDeselectUpdatesCount(t *testing.T) {
	m := press(chapterModel(t, 3), " ", " ")
	if len(m.selected) != 0 {
		t.Fatalf("%d selected after toggling twice, want 0", len(m.selected))
	}
	if v := m.View(); !strings.Contains(v, "0 selected") {
		t.Fatalf("header should say 0 selected:\n%s", v)
	}
	m = press(m, "a")
	if len(m.selected) != 3 {
		t.Fatalf("a selected %d chapters, want 3", len(m.selected))
	}
}

// Going back from a chapter list lands on the series that was opened.
func TestBackKeepsResultPosition(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m.screen = screenResults
	m.results = []source.Manga{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	m = press(m, "j", "j")
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.manga.ID != "c" {
		t.Fatalf("opened %q, want c", m.manga.ID)
	}
	// Pretend the chapters loaded and the user scrolled down the list.
	m.loading, m.screen, m.cursor = false, screenChapters, 7
	m = press(m, "q")
	if m.screen != screenResults || m.cursor != 2 {
		t.Fatalf("back to screen %d cursor %d, want results cursor 2", m.screen, m.cursor)
	}
}

// The chapter screen's key hints are long; on a narrow terminal they must wrap
// instead of running past the edge.
func TestHelpWrapsToWidth(t *testing.T) {
	m := chapterModel(t, 3)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	m = next.(Model)
	for _, line := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(line); w > 50 {
			t.Fatalf("line is %d cells wide on a 50-cell terminal: %q", w, line)
		}
	}
}

func TestJumpToEnds(t *testing.T) {
	m := press(chapterModel(t, 40), "G")
	if m.cursor != 39 {
		t.Fatalf("G moved to %d, want 39", m.cursor)
	}
	if m = press(m, "g"); m.cursor != 0 {
		t.Fatalf("g moved to %d, want 0", m.cursor)
	}
}

// Leaving a finished download returns to the chapter the run started from, so
// a long list doesn't snap back to chapter 1.
func TestBackFromDownloadKeepsChapterPosition(t *testing.T) {
	m := chapterModel(t, 40)
	m.cursor = 25
	m.screen, m.finished = screenDownload, true
	m.queue = []source.Chapter{m.chapters[25]}
	m = press(m, "q")
	if m.screen != screenChapters || m.cursor != 25 {
		t.Fatalf("back to screen %d cursor %d, want chapters cursor 25", m.screen, m.cursor)
	}
}

type fakeSource struct {
	name  string
	manga []source.Manga
	err   error
}

func (f fakeSource) Name() string { return f.name }
func (f fakeSource) Search(context.Context, string) ([]source.Manga, error) {
	return f.manga, f.err
}
func (f fakeSource) Chapters(context.Context, string) ([]source.Chapter, int, error) {
	return nil, 0, nil
}
func (f fakeSource) PageURLs(context.Context, string) ([]string, error) { return nil, nil }
func (f fakeSource) Referer() string                                    { return "" }

// When one source is down, its results are missing; the results screen has to
// say so instead of looking like the series doesn't exist there.
func TestSearchNamesFailedSource(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m.sources = []source.Source{
		fakeSource{name: "MangaDex", err: errors.New("503 Service Unavailable")},
		fakeSource{name: "Mangapill", manga: []source.Manga{{ID: "a", Title: "Yotsuba", Source: "Mangapill"}}},
	}
	next, _ := m.Update(m.searchCmd("yotsuba")())
	m = next.(Model)
	if m.screen != screenResults || len(m.results) != 1 {
		t.Fatalf("screen %d with %d results, want the Mangapill result", m.screen, len(m.results))
	}
	if v := m.View(); !strings.Contains(v, "MangaDex: 503") {
		t.Fatalf("view doesn't name the failed source:\n%s", v)
	}
}

// A long chapter title must be cut, not wrapped, so each chapter stays on one
// line and the list fits the window.
func TestLongTitlesStayOnOneLine(t *testing.T) {
	m := chapterModel(t, 3)
	m.chapters[1].Title = strings.Repeat("a very long chapter title ", 10)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	m = next.(Model)
	v := m.View()
	for _, line := range strings.Split(v, "\n") {
		if w := lipgloss.Width(line); w > 50 {
			t.Fatalf("line is %d cells wide on a 50-cell terminal: %q", w, line)
		}
	}
	for _, want := range []string{"Ch. 1", "Ch. 2 a very", "Ch. 3"} {
		if !strings.Contains(v, want) {
			t.Fatalf("missing %q:\n%s", want, v)
		}
	}
	if n := strings.Count(v, "a very long"); n != 1 {
		t.Fatalf("title spans %d lines, want 1", n)
	}
}

// esc on a running download cancels the current chapter, and the run ends
// there instead of moving on to the next chapter or the merge.
func TestEscStopsRun(t *testing.T) {
	m := chapterModel(t, 3)
	m.screen, m.merge = screenDownload, true
	m.queue = m.chapters
	cancelled := false
	m.cancel = func() { cancelled = true }
	if v := m.View(); !strings.Contains(v, "esc stop") {
		t.Fatalf("running view has no stop hint:\n%s", v)
	}
	m = press(m, "q")
	if !cancelled || !m.stopping || m.finished {
		t.Fatalf("cancelled=%v stopping=%v finished=%v after q", cancelled, m.stopping, m.finished)
	}
	next, cmd := m.Update(chapterDoneMsg{number: "1", err: context.Canceled})
	m = next.(Model)
	if !m.finished || cmd != nil {
		t.Fatalf("finished=%v cmd=%v, want the run to end with no next step", m.finished, cmd != nil)
	}
	if m.nFail != 0 {
		t.Fatalf("a stopped chapter counted as %d failures", m.nFail)
	}
	if v := m.View(); !strings.Contains(v, "Stopped.") || !strings.Contains(v, "stopped at Ch. 1") {
		t.Fatalf("view doesn't show the stop:\n%s", v)
	}
	// Back to the list, and a new run starts clean.
	m = press(m, "q")
	if m.screen != screenChapters {
		t.Fatalf("screen %d, want chapters", m.screen)
	}
}

func typeKeys(m Model, keys ...tea.KeyMsg) Model {
	for _, k := range keys {
		next, _ := m.Update(k)
		m = next.(Model)
	}
	return m
}

// Typing a chapter number and pressing enter moves to it instead of starting
// a download.
func TestTypeChapterNumberToJump(t *testing.T) {
	m := chapterModel(t, 300)
	m.chapters[149].Number = "149.5" // between 149 and 151; 150 is missing
	m = press(m, "1", "5", "0")
	if v := m.View(); !strings.Contains(v, "go to Ch. 150") {
		t.Fatalf("typed number not shown:\n%s", v)
	}
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.screen != screenChapters || len(m.queue) != 0 {
		t.Fatal("enter started a download while a number was typed")
	}
	if got := m.chapters[m.cursor].Number; got != "151" {
		t.Fatalf("jumped to Ch. %s, want 151 (first at or after 150)", got)
	}
	// Backspace edits; esc cancels without leaving the list.
	m = press(m, "2", "9")
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.jump != "2" {
		t.Fatalf("after backspace jump = %q, want 2", m.jump)
	}
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.jump != "" || m.screen != screenChapters {
		t.Fatalf("esc left jump %q on screen %d", m.jump, m.screen)
	}
	// Past the last chapter lands on the last one.
	m = press(m, "9", "9", "9")
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.cursor != 299 {
		t.Fatalf("cursor %d, want the last chapter", m.cursor)
	}
}

// Searching both sources can return 50 results, so the results list pages
// like the chapter list does.
func TestResultsPageKeys(t *testing.T) {
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m.screen = screenResults
	for i := 0; i < 15; i++ {
		m.results = append(m.results, source.Manga{ID: strconv.Itoa(i)})
	}
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyPgDown})
	if m.cursor != 10 {
		t.Fatalf("pgdn moved to %d, want 10", m.cursor)
	}
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyPgDown})
	if m.cursor != 14 {
		t.Fatalf("pgdn moved to %d, want the last result", m.cursor)
	}
	m = typeKeys(m, tea.KeyMsg{Type: tea.KeyPgUp}, tea.KeyMsg{Type: tea.KeyPgUp})
	if m.cursor != 0 {
		t.Fatalf("pgup moved to %d, want 0", m.cursor)
	}
}
