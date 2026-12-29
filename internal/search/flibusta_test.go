package search

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
)

const flibustaOPDSFixture = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <title>Война и мир</title>
    <author><name>Лев Толстой</name></author>
    <id>urn:b:12345</id>
    <link rel="http://opds-spec.org/image" href="/covers/12345.jpg"/>
    <link rel="http://opds-spec.org/acquisition" href="/b/12345/epub" type="application/epub+zip"/>
    <link rel="http://opds-spec.org/acquisition" href="/b/12345/fb2" type="application/fb2+zip"/>
    <content>2.1 МБ</content>
  </entry>
  <entry>
    <title>Anna Karenina</title>
    <author><name>Leo Tolstoy</name></author>
    <id>urn:b:67890</id>
    <link rel="http://opds-spec.org/acquisition" href="http://example.com/abs/67890.epub" type="application/epub+zip"/>
  </entry>
</feed>`

func TestFlibustaSearch(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("searchTerm")
		w.Header().Set("Content-Type", "application/atom+xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(flibustaOPDSFixture))
	}))
	defer srv.Close()

	cfg := &config.Config{
		FlibustaURL:     srv.URL,
		FlibustaEnabled: true,
		UserAgent:       "test-agent",
	}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})

	if !f.Enabled() {
		t.Fatalf("Flibusta should be enabled")
	}

	results, err := f.Search(context.Background(), "война")
	if err != nil {
		t.Fatalf("Search returned error: %v", err)
	}
	if gotQuery != "война" {
		t.Errorf("server got query %q, want %q", gotQuery, "война")
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}

	// First entry: prefers EPUB over FB2, resolves relative URL against base.
	r0 := results[0]
	if r0.Source != "flibusta" {
		t.Errorf("Source = %q, want flibusta", r0.Source)
	}
	if r0.Title != "Война и мир" {
		t.Errorf("Title = %q, want 'Война и мир'", r0.Title)
	}
	if r0.Author != "Лев Толстой" {
		t.Errorf("Author = %q, want 'Лев Толстой'", r0.Author)
	}
	if r0.Format != "EPUB" {
		t.Errorf("Format = %q, want EPUB (should prefer epub over fb2)", r0.Format)
	}
	if !strings.HasPrefix(r0.DownloadURL, srv.URL) || !strings.HasSuffix(r0.DownloadURL, "/b/12345/epub") {
		t.Errorf("DownloadURL = %q, want absolute URL ending in /b/12345/epub", r0.DownloadURL)
	}
	if r0.SourceID != "flibusta-12345" {
		t.Errorf("SourceID = %q, want flibusta-12345", r0.SourceID)
	}

	// Second entry: absolute URL should pass through unchanged.
	r1 := results[1]
	if r1.DownloadURL != "http://example.com/abs/67890.epub" {
		t.Errorf("absolute DownloadURL mangled: %q", r1.DownloadURL)
	}
}

func TestFlibustaSearchHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := &config.Config{FlibustaURL: srv.URL, FlibustaEnabled: true, UserAgent: "test"}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})

	if _, err := f.Search(context.Background(), "x"); err == nil {
		t.Fatalf("expected error on HTTP 500, got nil")
	}
}

func TestFlibustaDisabled(t *testing.T) {
	cfg := &config.Config{FlibustaURL: "", FlibustaEnabled: false}
	f := NewFlibusta(cfg, &http.Client{})
	if f.Enabled() {
		t.Errorf("Enabled() true with empty URL; want false")
	}
}

func TestFlibustaAuthorFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		switch {
		case r.URL.Path == "/opds/search" && r.URL.Query().Get("searchType") == "books":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom"></feed>`))
		case r.URL.Path == "/opds/search" && r.URL.Query().Get("searchType") == "authors":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">
				<entry><title>Яррос Ребекка</title><link href="/opds/author/163152" type="application/atom+xml"/></entry>
			</feed>`))
		case r.URL.Path == "/opds/author/163152/alphabet":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">
				<entry>
					<title>Четвёртое крыло</title>
					<author><name>Яррос Ребекка</name></author>
					<link rel="http://opds-spec.org/acquisition" href="/b/77777/epub" type="application/epub+zip"/>
				</entry>
			</feed>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := &config.Config{FlibustaURL: srv.URL, FlibustaEnabled: true, UserAgent: "test"}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})

	results, err := f.Search(context.Background(), "Яррос")
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Четвёртое крыло" || results[0].Author != "Яррос Ребекка" {
		t.Fatalf("unexpected author fallback results: %+v", results)
	}
}

func TestFlibustaMissingBookIDLeavesSourceIDEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <title>Book One</title>
    <author><name>Author</name></author>
    <link rel="http://opds-spec.org/acquisition" href="/dl/one.epub" type="application/epub+zip"/>
  </entry>
  <entry>
    <title>Book Two</title>
    <author><name>Author</name></author>
    <link rel="http://opds-spec.org/acquisition" href="/dl/two.epub" type="application/epub+zip"/>
  </entry>
</feed>`))
	}))
	defer srv.Close()

	cfg := &config.Config{FlibustaURL: srv.URL, FlibustaEnabled: true, UserAgent: "test"}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})
	results, err := f.Search(context.Background(), "book")
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	for i, r := range results {
		if r.SourceID != "" {
			t.Errorf("results[%d].SourceID = %q, want empty string when book ID is missing", i, r.SourceID)
		}
	}
}

func TestFlibustaAuthorFallback_MultiWordAndPaginationBeyond20(t *testing.T) {
	var authorSearchCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		q := r.URL.Query().Get("searchTerm")
		switch {
		case r.URL.Path == "/opds/search" && r.URL.Query().Get("searchType") == "books":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom"></feed>`))
		case r.URL.Path == "/opds/search" && r.URL.Query().Get("searchType") == "authors":
			authorSearchCalls.Add(1)
			if q == "Яррос" {
				// Use single quotes, absolute URL, and query string to verify regex robustness.
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">
					<entry><title>Яррос Ребекка</title><link type='application/atom+xml' href='https://flibusta.is/opds/author/163152?lang=ru'/></entry>
					<entry><title>Яррос Другой</title><link href="/opds/author/163153" type="application/atom+xml"/></entry>
				</feed>`))
				return
			}
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom"></feed>`))
		case r.URL.Path == "/opds/author/163152/alphabet":
			// Place the target book after 25 earlier alphabetical entries so pre-filter capping at 20 would miss it.
			var sb strings.Builder
			sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">`)
			for i := 1; i <= 25; i++ {
				fmt.Fprintf(&sb, `<entry><title>Абстрактная книга %02d</title><author><name>Яррос Ребекка</name></author><link rel="http://opds-spec.org/acquisition" href="/b/%d/epub" type="application/epub+zip"/></entry>`, i, 1000+i)
			}
			sb.WriteString(`<entry><title>Четвёртое крыло</title><author><name>Яррос Ребекка</name></author><link rel="http://opds-spec.org/acquisition" href="/b/77777/epub" type="application/epub+zip"/></entry>`)
			sb.WriteString(`</feed>`)
			_, _ = w.Write([]byte(sb.String()))
		case r.URL.Path == "/opds/author/163153/alphabet":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">
				<entry><title>Четвёртое крыло (разбор)</title><author><name>Яррос Другой</name></author><link rel="http://opds-spec.org/acquisition" href="/b/88888/epub" type="application/epub+zip"/></entry>
			</feed>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := &config.Config{FlibustaURL: srv.URL, FlibustaEnabled: true, UserAgent: "test"}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})

	results, err := f.Search(context.Background(), "Четвертое крыло Яррос")
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2 (interleaved from both authors, past index 20): %+v", len(results), results)
	}
	if results[0].SourceID != "flibusta-77777" || results[1].SourceID != "flibusta-88888" {
		t.Errorf("unexpected interleaved results: %+v", results)
	}
	if authorSearchCalls.Load() < 2 {
		t.Errorf("expected token fallback to probe authors, got %d calls", authorSearchCalls.Load())
	}
}

func TestFlibustaSkipsAuthorFallbackWhenBookSearchSucceeds(t *testing.T) {
	var authorCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("searchType") == "authors" {
			authorCalls.Add(1)
		}
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write([]byte(flibustaOPDSFixture))
	}))
	defer srv.Close()

	cfg := &config.Config{FlibustaURL: srv.URL, FlibustaEnabled: true, UserAgent: "test"}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})
	if _, err := f.Search(context.Background(), "война"); err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if authorCalls.Load() != 0 {
		t.Errorf("expected 0 author fallback calls when book search returns results, got %d", authorCalls.Load())
	}
}

func TestFlibustaAuthorFallbackPropagatesParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		if r.URL.Query().Get("searchType") == "books" {
			// Cancel parent context right as book search finishes empty.
			cancel()
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom"></feed>`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.Config{FlibustaURL: srv.URL, FlibustaEnabled: true, UserAgent: "test"}
	f := NewFlibusta(cfg, &http.Client{Timeout: 5 * time.Second})
	if _, err := f.Search(ctx, "Яррос"); err == nil {
		t.Fatal("expected context cancellation error, got nil")
	}
}
