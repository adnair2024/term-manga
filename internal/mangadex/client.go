// Package mangadex is a minimal client for the MangaDex REST API.
package mangadex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/adnair2024/term-manga/internal/source"
	"github.com/adnair2024/term-manga/internal/version"
)

const baseURL = "https://api.mangadex.org"

// Client talks to api.mangadex.org.
type Client struct {
	HTTP    *http.Client
	BaseURL string
}

func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, BaseURL: baseURL}
}

type (
	Manga   = source.Manga
	Chapter = source.Chapter
)

// Name implements source.Source.
func (c *Client) Name() string { return "MangaDex" }

// Referer implements source.Source; MangaDex images need none.
func (c *Client) Referer() string { return "" }

// maxRetries is how many times a rate-limited (429) or gateway-error request
// is retried.
const maxRetries = 5

// retryDelay returns how long to wait after a 429. MangaDex sends the time the
// limit resets as a unix timestamp in X-RateLimit-Retry-After.
func retryDelay(h http.Header) time.Duration {
	d := 5 * time.Second
	if v := h.Get("X-RateLimit-Retry-After"); v != "" {
		if ts, err := strconv.ParseInt(v, 10, 64); err == nil {
			d = time.Until(time.Unix(ts, 0)) + 500*time.Millisecond
		}
	} else if v := h.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			d = time.Duration(secs) * time.Second
		}
	}
	return min(max(d, 0), 90*time.Second)
}

// retryable reports whether a response is worth retrying: a rate limit, or a
// gateway error from MangaDex's frontends, which come and go within seconds.
func retryable(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path+"?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", version.UserAgent)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return err
		}
		if retryable(resp.StatusCode) && attempt < maxRetries {
			wait := retryDelay(resp.Header)
			if resp.StatusCode != http.StatusTooManyRequests {
				// Gateway errors are brief outages; back off a little more each time.
				wait = time.Duration(attempt+1) * time.Second
			}
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("mangadex %s: %s", path, resp.Status)
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
}

// Search returns manga matching title, English-translated, safe and suggestive only.
func (c *Client) Search(ctx context.Context, title string) ([]Manga, error) {
	q := url.Values{}
	q.Set("title", title)
	q.Set("limit", "25")
	q.Set("order[relevance]", "desc")
	q.Add("contentRating[]", "safe")
	q.Add("contentRating[]", "suggestive")
	q.Add("availableTranslatedLanguage[]", "en")

	var res struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Title map[string]string   `json:"title"`
				AltT  []map[string]string `json:"altTitles"`
				Year  *int                `json:"year"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/manga", q, &res); err != nil {
		return nil, err
	}
	out := make([]Manga, 0, len(res.Data))
	for _, d := range res.Data {
		m := Manga{ID: d.ID, Title: pickTitle(d.Attributes.Title, d.Attributes.AltT), Source: c.Name()}
		if d.Attributes.Year != nil {
			m.Year = *d.Attributes.Year
		}
		out = append(out, m)
	}
	return out, nil
}

// pickTitle chooses the name to show for a series: English, then an English
// alternative, then romanized Japanese, Korean or Chinese, then whatever is
// left in a fixed order. Go map order is random, so picking "the first" entry
// could change the title, and the download folder, between runs.
func pickTitle(title map[string]string, alts []map[string]string) string {
	for _, lang := range []string{"en", "ja-ro", "ko-ro", "zh-ro"} {
		if t := title[lang]; t != "" {
			return t
		}
		for _, alt := range alts {
			if t := alt[lang]; t != "" {
				return t
			}
		}
	}
	keys := make([]string, 0, len(title))
	for k := range title {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if title[k] != "" {
			return title[k]
		}
	}
	return "untitled"
}

// Chapters returns all English chapters for a manga, sorted by chapter number,
// with duplicate chapter numbers (multiple scanlation groups) collapsed.
//
// The second return value counts chapters that exist but are only linked
// off-site (e.g. official publisher readers) and so cannot be downloaded.
func (c *Client) Chapters(ctx context.Context, mangaID string) ([]Chapter, int, error) {
	const pageSize = 100
	seen := map[string]bool{}
	var out []Chapter
	keys := map[string]float64{}
	external := 0
	for offset := 0; ; offset += pageSize {
		q := url.Values{}
		q.Set("limit", strconv.Itoa(pageSize))
		q.Set("offset", strconv.Itoa(offset))
		q.Set("order[chapter]", "asc")
		q.Add("translatedLanguage[]", "en")
		q.Add("contentRating[]", "safe")
		q.Add("contentRating[]", "suggestive")

		var res struct {
			Total int `json:"total"`
			Data  []struct {
				ID         string `json:"id"`
				Attributes struct {
					Chapter *string `json:"chapter"`
					Volume  *string `json:"volume"`
					Title   *string `json:"title"`
					Pages   int     `json:"pages"`
					// External chapters link off-site and have no hosted pages.
					ExternalURL *string `json:"externalUrl"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := c.get(ctx, "/manga/"+mangaID+"/feed", q, &res); err != nil {
			return nil, 0, err
		}
		for _, d := range res.Data {
			a := d.Attributes
			if a.ExternalURL != nil {
				external++
				continue
			}
			if a.Pages == 0 {
				continue
			}
			ch := Chapter{ID: d.ID, Pages: a.Pages}
			if a.Chapter != nil {
				ch.Number = *a.Chapter
			}
			if ch.Number == "" || seen[ch.Number] {
				continue // oneshots and duplicate uploads
			}
			seen[ch.Number] = true
			if a.Volume != nil {
				ch.Volume = *a.Volume
			}
			if a.Title != nil {
				ch.Title = *a.Title
			}
			keys[ch.ID], _ = strconv.ParseFloat(ch.Number, 64)
			out = append(out, ch)
		}
		if offset+pageSize >= res.Total {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return keys[out[i].ID] < keys[out[j].ID] })
	return out, external, nil
}

// PageURLs returns the image URLs for a chapter via the at-home server.
func (c *Client) PageURLs(ctx context.Context, chapterID string) ([]string, error) {
	var res struct {
		BaseURL string `json:"baseUrl"`
		Chapter struct {
			Hash string   `json:"hash"`
			Data []string `json:"data"`
		} `json:"chapter"`
	}
	if err := c.get(ctx, "/at-home/server/"+chapterID, url.Values{}, &res); err != nil {
		return nil, err
	}
	urls := make([]string, len(res.Chapter.Data))
	for i, f := range res.Chapter.Data {
		urls[i] = fmt.Sprintf("%s/data/%s/%s", res.BaseURL, res.Chapter.Hash, f)
	}
	return urls, nil
}
