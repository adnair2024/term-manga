package mangadex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChaptersDedupesSortsAndSkipsExternal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"total":4,"data":[
		 {"id":"b","attributes":{"chapter":"10","pages":5}},
		 {"id":"a","attributes":{"chapter":"2","pages":5}},
		 {"id":"dup","attributes":{"chapter":"2","pages":5}},
		 {"id":"ext","attributes":{"chapter":"3","pages":0,"externalUrl":"http://x"}}]}`))
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), BaseURL: srv.URL}
	got, ext, err := c.Chapters(context.Background(), "m")
	if err != nil {
		t.Fatal(err)
	}
	if ext != 1 || len(got) != 2 || got[0].Number != "2" || got[1].Number != "10" {
		t.Fatalf("got %+v", got)
	}
}

func TestPageURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"baseUrl":"https://cdn","chapter":{"hash":"h","data":["1.png","2.png"]}}`))
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), BaseURL: srv.URL}
	got, err := c.PageURLs(context.Background(), "x")
	if err != nil || strings.Join(got, ",") != "https://cdn/data/h/1.png,https://cdn/data/h/2.png" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestGetRetriesOn429(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"baseUrl":"https://cdn","chapter":{"hash":"h","data":["1.png"]}}`))
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), BaseURL: srv.URL}
	got, err := c.PageURLs(context.Background(), "x")
	if err != nil || len(got) != 1 || calls != 2 {
		t.Fatalf("%v %v calls=%d", got, err, calls)
	}
}

func TestGetRetriesOnGatewayError(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"baseUrl":"https://cdn","chapter":{"hash":"h","data":["1.png"]}}`))
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), BaseURL: srv.URL}
	got, err := c.PageURLs(context.Background(), "x")
	if err != nil || len(got) != 1 || calls != 2 {
		t.Fatalf("%v %v calls=%d", got, err, calls)
	}
}

// A 404 will not go away, so it must fail at once.
func TestGetDoesNotRetryNotFound(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), BaseURL: srv.URL}
	if _, err := c.PageURLs(context.Background(), "x"); err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d, want an error after 1 call", err, calls)
	}
}

func TestPickTitle(t *testing.T) {
	cases := []struct {
		name  string
		title map[string]string
		alts  []map[string]string
		want  string
	}{
		{"english", map[string]string{"en": "Frieren", "ja": "葬送のフリーレン"}, nil, "Frieren"},
		{"english alt", map[string]string{"ja": "x"}, []map[string]string{{"ja-ro": "Sousou no Frieren"}, {"en": "Frieren"}}, "Frieren"},
		{"romanized over kanji", map[string]string{"ja": "葬送のフリーレン", "ja-ro": "Sousou no Frieren"}, nil, "Sousou no Frieren"},
		{"romanized alt", map[string]string{"ja": "葬送のフリーレン"}, []map[string]string{{"ja-ro": "Sousou no Frieren"}}, "Sousou no Frieren"},
		{"fixed order", map[string]string{"zh": "b", "ja": "a"}, nil, "a"},
		{"nothing", nil, nil, "untitled"},
	}
	for _, c := range cases {
		for i := 0; i < 20; i++ { // map order varies run to run
			if got := pickTitle(c.title, c.alts); got != c.want {
				t.Fatalf("%s: got %q, want %q", c.name, got, c.want)
			}
		}
	}
}
