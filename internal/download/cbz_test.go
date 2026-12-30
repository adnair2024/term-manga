package download

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCBZ(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("img" + r.URL.Path)) }))
	defer srv.Close()
	dest := ChapterPath(t.TempDir(), "My: Series", "1.5")
	err := CBZ(context.Background(), dest, []string{srv.URL + "/a.png", srv.URL + "/b.jpg?t=1"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dest) != "My_ Series - Ch. 1.5.cbz" {
		t.Fatal(dest)
	}
	zr, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 2 || zr.File[0].Name != "0001.png" || zr.File[1].Name != "0002.jpg" {
		t.Fatalf("%v", zr.File)
	}
	if _, err := os.Stat(dest + ".part"); err == nil {
		t.Fatal("leftover .part")
	}
}

func TestCBZFailureLeavesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dest := filepath.Join(t.TempDir(), "x.cbz")
	if err := CBZ(ctx, dest, []string{srv.URL + "/a.png"}, "", nil); err == nil {
		t.Fatal("expected error")
	}
	for _, p := range []string{dest, dest + ".part"} {
		if _, err := os.Stat(p); err == nil {
			t.Fatal("left behind", p)
		}
	}
}

// While the first page is slow, workers must not fetch more than pageAhead pages.
func TestCBZBoundsPagesAhead(t *testing.T) {
	var served atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		if r.URL.Path == "/0.jpg" {
			<-release
		}
		w.Write([]byte("x"))
	}))
	defer srv.Close()
	var urls []string
	for i := 0; i < 60; i++ {
		urls = append(urls, srv.URL+"/"+strconv.Itoa(i)+".jpg")
	}
	done := make(chan error, 1)
	go func() { done <- CBZ(context.Background(), filepath.Join(t.TempDir(), "x.cbz"), urls, "", nil) }()
	time.Sleep(300 * time.Millisecond)
	if n := served.Load(); n > pageAhead {
		t.Fatalf("%d pages fetched while page 0 was pending, want <= %d", n, pageAhead)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPageExt(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n0000")
	cases := []struct {
		url  string
		data []byte
		want string
	}{
		{"https://x/a.png", nil, ".png"},
		{"https://x/b.jpeg?t=1", nil, ".jpeg"},
		{"https://x/c", png, ".png"},
		{"https://x/d?id=4", []byte("???"), ".jpg"},
	}
	for _, c := range cases {
		if got := pageExt(c.url, c.data); got != c.want {
			t.Errorf("pageExt(%q) = %q, want %q", c.url, got, c.want)
		}
	}
}

// A blocked image link that returns a 200 HTML page must fail the chapter
// instead of being saved as a page.
func TestCBZRejectsHTMLPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<!DOCTYPE html><html><body>Access denied</body></html>"))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dest := filepath.Join(t.TempDir(), "x.cbz")
	err := CBZ(ctx, dest, []string{srv.URL + "/a.jpg"}, "", nil)
	if err == nil || !strings.Contains(err.Error(), "HTML") {
		t.Fatalf("err = %v, want an HTML page error", err)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("wrote a .cbz from an HTML page")
	}
}

// A chapter with no pages must not leave an empty .cbz, because an existing
// .cbz is treated as downloaded and never fetched again.
func TestCBZRejectsNoPages(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "x.cbz")
	if err := CBZ(context.Background(), dest, nil, "", nil); err == nil {
		t.Fatal("expected an error for a chapter with no pages")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("wrote an empty .cbz")
	}
}

// A 404 page won't appear on a retry, so it must fail without the backoff
// delays (1s + 2s) that retries add.
func TestCBZDoesNotRetryNotFound(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	start := time.Now()
	err := CBZ(context.Background(), filepath.Join(t.TempDir(), "x.cbz"), []string{srv.URL + "/a.jpg"}, "", nil)
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v, want a 404 error", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("requested %d times, want 1", n)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v, want no retry delay", d)
	}
}

func TestRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cases := []struct{ env, want string }{
		{"", filepath.Join(home, "Manga")},
		{"/srv/manga", "/srv/manga"},
		{"~/Books/Manga", filepath.Join(home, "Books", "Manga")},
	}
	for _, c := range cases {
		t.Setenv("MANGA_DIR", c.env)
		got, err := Root()
		if err != nil || got != c.want {
			t.Errorf("MANGA_DIR=%q: got %q, %v; want %q", c.env, got, err, c.want)
		}
	}
}
