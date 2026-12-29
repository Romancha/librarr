package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
)

// booktrackerSearchPage mirrors BookTracker's TorrentPier tracker.php output
// with both an ebook row and an audiobook row, plus a duplicate topic row.
const booktrackerSearchPage = `<html><body>
<table>
 <tr id="tor_98765">
   <td></td>
   <td></td>
   <td class="f-name-col"><a class="gen" href="tracker.php?f=610">Фэнтези (циклы)</a></td>
   <td><a class="tLink" href="./viewtopic.php?t=98765">Толстой - Анна Каренина [epub, 2.3 МБ]</a></td>
   <td>user</td>
   <td class="tor-size"><u>2411724</u><a href="./download.php?id=55555">2.3 MB</a></td>
   <td class="seedmed"><b>12</b></td>
   <td class="leechmed"><b>4</b></td>
   <td>100</td>
   <td><u>1700000000</u></td>
 </tr>
 <tr id="tor_88888">
   <td></td>
   <td></td>
   <td class="f-name-col"><a class="gen" href="tracker.php?f=1454">Зарубежная фантастика (Аудиокниги)</a></td>
   <td><a class="tLink" href="./viewtopic.php?t=88888">Ребекка Яррос - Четвёртое крыло [MP3, 128 kbps]</a></td>
   <td>user2</td>
   <td class="tor-size"><u>524288000</u><a href="./download.php?id=66666">500 MB</a></td>
   <td class="seedmed"><b>45</b></td>
   <td class="leechmed"><b>3</b></td>
   <td>250</td>
   <td><u>1700000001</u></td>
 </tr>
 <tr>
   <td>header row (no tLink, must be skipped)</td>
   <td class="seedmed">999</td>
 </tr>
 <tr id="tor_98765_dup">
   <td></td>
   <td></td>
   <td class="f-name-col"><a class="gen" href="tracker.php?f=610">Фэнтези</a></td>
   <td><a class="tLink" href="./viewtopic.php?t=98765">Duplicate topic</a></td>
   <td>user</td>
   <td class="tor-size"><u>1024</u><a href="./download.php?id=55555">1 KB</a></td>
   <td class="seedmed"><b>7</b></td>
   <td class="leechmed"><b>1</b></td>
 </tr>
</table>
</body></html>`

const booktrackerLegacySearchPage = `<html><body>
<table>
 <tr>
   <td><a class="topictitle" href="viewtopic.php?t=11111">Пушкин - Евгений Онегин [fb2, 1.5 МБ]</a></td>
   <td class="seedmed">9</td>
   <td>2</td>
 </tr>
</table>
</body></html>`

// Helper: BookTracker server that correctly sets an authenticated cookie
// (phpbb_data-like) on login, and serves results on search.
func newBookTrackerTestServer(t *testing.T, authCookie bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/login.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("login method = %s, want POST", r.Method)
		}
		if got := r.PostFormValue("login_username"); got != "u" {
			t.Errorf("login_username = %q, want u", got)
		}
		if got := r.PostFormValue("login_password"); got == "" {
			t.Error("login_password is empty")
		}
		if got := r.PostFormValue("username"); got != "" {
			t.Errorf("legacy username field unexpectedly sent: %q", got)
		}
		if got := r.PostFormValue("password"); got != "" {
			t.Error("legacy password field unexpectedly sent")
		}

		if authCookie {
			// Mimic a phpBB persistent-login cookie (value is a serialized blob).
			http.SetCookie(w, &http.Cookie{Name: "phpbb2mysql_data", Value: "a%3A2%3A%7Bi%3A0%3Bs%3A1%3A%221%22%3B%7D", Path: "/"})
		} else {
			// Only an anonymous session cookie, not a login-bearing one.
			http.SetCookie(w, &http.Cookie{Name: "phpbb2mysql_sid", Value: "anonsessid", Path: "/"})
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/tracker.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("nm") == "" {
			t.Errorf("expected non-empty nm query param on /tracker.php, got %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(booktrackerSearchPage))
	})
	return httptest.NewServer(mux)
}

func TestBookTrackerSearch(t *testing.T) {
	srv := newBookTrackerTestServer(t, true)
	defer srv.Close()

	cfg := &config.Config{
		BookTrackerURL:     srv.URL,
		BookTrackerUser:    "u",
		BookTrackerPass:    "p",
		BookTrackerEnabled: true,
		UserAgent:          "test",
	}
	s := NewBookTracker(cfg, &http.Client{Timeout: 5 * time.Second}, "main")

	if !s.Enabled() {
		t.Fatal("BookTracker should be enabled with all creds set")
	}
	if s.Name() != "booktracker" {
		t.Errorf("Name() = %q", s.Name())
	}

	results, err := s.Search(context.Background(), "анна")
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1 (duplicate topic ID must be dropped)", len(results))
	}
	r := results[0]
	if !strings.HasPrefix(r.Title, "Толстой") {
		t.Errorf("Title = %q", r.Title)
	}
	if r.Author != "Толстой" {
		t.Errorf("Author = %q, want Толстой (parsed from 'Author - Title' format)", r.Author)
	}
	if r.Format != "epub" {
		t.Errorf("Format = %q, want epub", r.Format)
	}
	if r.Seeders != 12 {
		t.Errorf("Seeders = %d, want 12 (from .seedmed cell)", r.Seeders)
	}
	if r.Leechers != 4 {
		t.Errorf("Leechers = %d, want 4 (from .leechmed cell)", r.Leechers)
	}
	if r.Size != 2411724 {
		t.Errorf("Size = %d, want 2411724", r.Size)
	}
	if !strings.HasSuffix(r.DownloadURL, "/download.php?id=55555") {
		t.Errorf("DownloadURL = %q, want suffix /download.php?id=55555", r.DownloadURL)
	}
	if !strings.HasSuffix(r.URL, "/viewtopic.php?t=98765") {
		t.Errorf("URL = %q", r.URL)
	}
}

// TestBookTrackerLoginRejectsAnonymousSession verifies the login check does
// not treat a plain anonymous phpBB session cookie as success. This used to
// accept "any cookie" which silently swallowed bad-credentials logins.
func TestBookTrackerLoginRejectsAnonymousSession(t *testing.T) {
	srv := newBookTrackerTestServer(t, false)
	defer srv.Close()

	cfg := &config.Config{
		BookTrackerURL:     srv.URL,
		BookTrackerUser:    "u",
		BookTrackerPass:    "wrong",
		BookTrackerEnabled: true,
		UserAgent:          "test",
	}
	s := NewBookTracker(cfg, &http.Client{Timeout: 5 * time.Second}, "main")

	_, err := s.Search(context.Background(), "x")
	if err == nil {
		t.Fatal("expected login failure when only an anonymous session cookie is present")
	}
	if !strings.Contains(err.Error(), "login") {
		t.Errorf("err = %v, want something referencing login", err)
	}
}

func TestBookTrackerDisabled(t *testing.T) {
	cfg := &config.Config{BookTrackerEnabled: true} // missing url/user/pass
	s := NewBookTracker(cfg, &http.Client{}, "main")
	if s.Enabled() {
		t.Errorf("Enabled() true without credentials; want false")
	}
}

func TestBookTrackerAudiobookTab(t *testing.T) {
	srv := newBookTrackerTestServer(t, true)
	defer srv.Close()

	cfg := &config.Config{
		BookTrackerURL: srv.URL, BookTrackerUser: "u", BookTrackerPass: "p",
		BookTrackerEnabled: true, UserAgent: "test",
	}
	s := NewBookTracker(cfg, &http.Client{Timeout: 5 * time.Second}, "audiobook")
	if s.Name() != "booktracker_audiobook" {
		t.Errorf("Name() = %q", s.Name())
	}
	results, err := s.Search(context.Background(), "четвёртое крыло")
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d audiobook results, want 1 (ebook rows must be filtered out)", len(results))
	}
	r := results[0]
	if r.MediaType != "audiobook" {
		t.Errorf("result MediaType = %q, want audiobook", r.MediaType)
	}
	if r.Format != "mp3" {
		t.Errorf("Format = %q, want mp3", r.Format)
	}
	if r.Seeders != 45 {
		t.Errorf("Seeders = %d, want 45", r.Seeders)
	}
	if !strings.HasSuffix(r.DownloadURL, "/download.php?id=66666") {
		t.Errorf("DownloadURL = %q, want /download.php?id=66666", r.DownloadURL)
	}
}

func TestBookTrackerLegacyMarkupAndSessionExpiryReauth(t *testing.T) {
	var loginCalls, searchCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/login.php") {
			loginCalls++
			http.SetCookie(w, &http.Cookie{Name: "bb_data", Value: "tok", Path: "/"})
			w.WriteHeader(http.StatusOK)
			return
		}
		searchCalls++
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if searchCalls == 1 {
			// Simulate TorrentPier returning HTTP 200 with a login form when session expired.
			_, _ = w.Write([]byte(`<html><body><form action="./login.php"><input name="login_username"/></form></body></html>`))
			return
		}
		_, _ = w.Write([]byte(booktrackerLegacySearchPage))
	}))
	defer srv.Close()

	cfg := &config.Config{
		BookTrackerURL: srv.URL, BookTrackerUser: "u", BookTrackerPass: "p",
		BookTrackerEnabled: true, UserAgent: "test",
	}
	s := NewBookTracker(cfg, &http.Client{Timeout: 5 * time.Second}, "main")
	results, err := s.Search(context.Background(), "онегин")
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if loginCalls != 2 || searchCalls != 2 {
		t.Fatalf("loginCalls=%d searchCalls=%d, want 2 and 2 after login-form reauth", loginCalls, searchCalls)
	}
	if len(results) != 1 || !strings.HasSuffix(results[0].DownloadURL, "/download.php?t=11111") {
		t.Fatalf("unexpected legacy results: %+v", results)
	}
}

func TestBookTrackerResetAuth_UsesUpdatedCredentials(t *testing.T) {
	var loginCalls int
	var lastUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/login.php") {
			_ = r.ParseForm()
			loginCalls++
			lastUser = r.FormValue("login_username")
			http.SetCookie(w, &http.Cookie{Name: "bb_data", Value: "user_" + lastUser, Path: "/"})
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(booktrackerSearchPage))
	}))
	defer srv.Close()

	cfg := &config.Config{
		BookTrackerURL: srv.URL, BookTrackerUser: "olduser", BookTrackerPass: "p",
		BookTrackerEnabled: true, UserAgent: "test",
	}
	s := NewBookTracker(cfg, &http.Client{Timeout: 5 * time.Second}, "main")
	if _, err := s.Search(context.Background(), "x"); err != nil {
		t.Fatalf("first Search: %v", err)
	}
	if loginCalls != 1 || lastUser != "olduser" {
		t.Fatalf("first login: calls=%d user=%q", loginCalls, lastUser)
	}

	cfg.Lock()
	cfg.BookTrackerUser = "newuser"
	cfg.Unlock()
	s.ResetAuth()

	if _, err := s.Search(context.Background(), "x"); err != nil {
		t.Fatalf("second Search after ResetAuth: %v", err)
	}
	if loginCalls != 2 || lastUser != "newuser" {
		t.Fatalf("second login after ResetAuth: calls=%d user=%q, want calls=2 user=newuser", loginCalls, lastUser)
	}
}
