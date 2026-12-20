package tui

import (
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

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
