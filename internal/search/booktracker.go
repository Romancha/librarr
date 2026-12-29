package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/models"
	"github.com/JeremiahM37/librarr/internal/netutil"
	"github.com/PuerkitoBio/goquery"
)

var errBookTrackerAuthExpired = errors.New("BookTracker auth expired")

// BookTracker searches the BookTracker.org Russian book/audiobook tracker.
// It requires cookie-based authentication and HTML scraping.
type BookTracker struct {
	cfg        *config.Config
	authClient *http.Client
	tab        string // "main" or "audiobook"

	mu        sync.Mutex
	authGen   uint64
	loggedIn  bool
	loginTime time.Time
}

func newBookTrackerHTTPClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Timeout: 30 * time.Second,
		Jar:     jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("stopped after 5 redirects")
			}
			prev := via[len(via)-1].URL
			if _, err := netutil.ValidateSameOriginHTTPURL(req.URL.String(), prev.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
}

// NewBookTracker creates a new BookTracker searcher for the given tab.
func NewBookTracker(cfg *config.Config, _ *http.Client, tab string) *BookTracker {
	return &BookTracker{
		cfg:        cfg,
		authClient: newBookTrackerHTTPClient(),
		tab:        tab,
	}
}

func (b *BookTracker) Name() string {
	if b.tab == "audiobook" {
		return "booktracker_audiobook"
	}
	return "booktracker"
}

func (b *BookTracker) Label() string { return "BookTracker" }

func (b *BookTracker) Enabled() bool {
	return b.cfg.HasBookTracker()
}

// ResetAuth clears the cached BookTracker session and cookie jar so updated
// credentials or URLs take effect immediately without waiting on in-flight HTTP.
func (b *BookTracker) ResetAuth() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.authGen++
	b.loggedIn = false
	b.loginTime = time.Time{}
	b.authClient = newBookTrackerHTTPClient()
}

func (b *BookTracker) getAuthClient() *http.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.authClient
}

// HasBookTrackerSessionCookie checks whether cookies contain an authenticated
// phpBB/TorrentPier session cookie (excluding anonymous *_sid cookies).
func HasBookTrackerSessionCookie(cookies []*http.Cookie) bool {
	for _, c := range cookies {
		n := strings.ToLower(c.Name)
		if strings.Contains(n, "_data") || strings.Contains(n, "bb_t") ||
			strings.HasSuffix(n, "_u") || strings.HasSuffix(n, "_k") {
			if c.Value != "" && c.Value != "0" && c.Value != "a%3A0%3A%7B%7D" {
				return true
			}
		}
	}
	return false
}

func (b *BookTracker) SearchTab() string { return b.tab }

func (b *BookTracker) DownloadType() string { return "torrent" }

var (
	btTopicLinkRe = regexp.MustCompile(`viewtopic\.php\?(?:[^#]*&)?t=(\d+)`)
	btSizeRe      = regexp.MustCompile(`(\d+[\.,]?\d*)\s*(Г[Бб]|М[Бб]|К[Бб]|G[Bb]|M[Bb]|K[Bb])`)
	btSeedRe      = regexp.MustCompile(`(\d+)`)
	btFormatRe    = regexp.MustCompile(`(?i)\b(epub|pdf|fb2|mobi|djvu|azw3|mp3|m4b|m4a|ogg|flac|aac|opus)\b`)
	btBracketRe   = regexp.MustCompile(`[\[\(]([^\]\)]+)[\]\)]`)
	btBitrateRe   = regexp.MustCompile(`(?i)\b\d+\s*(?:kbps|кбит/с)\b`)
	btAuthorRe    = regexp.MustCompile(`^(.+?)\s*-\s*`)
)

func extractBookTrackerFormat(title string) string {
	// Prefer explicit format tokens inside bracketed/parenthesized release metadata
	// so titles like "Magnum Opus [FB2]" or "MP3 Guide [PDF]" pick the actual format.
	for _, m := range btBracketRe.FindAllStringSubmatch(title, -1) {
		if len(m) > 1 {
			if fm := btFormatRe.FindStringSubmatch(m[1]); len(fm) > 1 {
				return strings.ToLower(fm[1])
			}
		}
	}
	if m := btFormatRe.FindStringSubmatch(title); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	return ""
}

func isBookTrackerAudio(forumName, title, format string) bool {
	forumLower := strings.ToLower(forumName)
	if strings.Contains(forumLower, "аудио") ||
		strings.Contains(forumLower, "радиоспектакл") ||
		strings.Contains(forumLower, "audiobook") {
		return true
	}
	switch strings.ToLower(format) {
	case "mp3", "m4b", "m4a", "ogg", "flac", "aac", "opus":
		return true
	case "epub", "pdf", "fb2", "mobi", "djvu", "azw3":
		// Explicit ebook format outside an audio forum overrides title keywords
		// such as "Как записать аудиокнигу [EPUB]".
		return false
	}
	titleLower := strings.ToLower(title)
	return strings.Contains(titleLower, "аудиокниг") ||
		strings.Contains(titleLower, "аудиосериал") ||
		strings.Contains(titleLower, "аудиоспектакл") ||
		strings.Contains(titleLower, "радиоспектакл") ||
		strings.Contains(titleLower, "audiobook") ||
		btBitrateRe.MatchString(title)
}

func resolveBookTrackerURL(baseURL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	base, err := url.Parse(strings.TrimRight(baseURL, "/") + "/")
	if err != nil {
		return ""
	}
	rel, err := url.Parse(href)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(rel)
	// Upgrade same-host default-port http links to https when the configured
	// BookTracker URL uses https so authenticated downloads stay same-origin.
	if strings.EqualFold(base.Scheme, "https") &&
		strings.EqualFold(resolved.Scheme, "http") &&
		strings.EqualFold(resolved.Hostname(), base.Hostname()) &&
		(resolved.Port() == "" || resolved.Port() == "80") &&
		(base.Port() == "" || base.Port() == "443") {
		resolved.Scheme = "https"
		resolved.Host = base.Host
	}
	if _, err := netutil.ValidateSameOriginHTTPURL(resolved.String(), baseURL); err != nil {
		return ""
	}
	return resolved.String()
}

// login authenticates to BookTracker and caches the session for 30 minutes.
// Network I/O runs without holding b.mu so ResetAuth() never blocks on a hung mirror.
func (b *BookTracker) login(ctx context.Context) error {
	b.mu.Lock()
	if b.loggedIn && time.Since(b.loginTime) < 30*time.Minute {
		b.mu.Unlock()
		return nil
	}
	gen := b.authGen
	client := b.authClient
	b.mu.Unlock()

	_, btURL, btUser, btPass := b.cfg.BookTrackerConfig()
	if btURL == "" || btUser == "" || btPass == "" {
		return fmt.Errorf("BookTracker not configured")
	}

	loginURL := strings.TrimRight(btURL, "/") + "/login.php"
	form := url.Values{
		"login_username": {btUser},
		"login_password": {btPass},
		"autologin":      {"1"},
		"login":          {"1"},
	}

	req, err := http.NewRequestWithContext(ctx, "POST", loginURL, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("BookTracker login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", b.cfg.UserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("BookTracker login request: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()

	if resp.StatusCode != 200 && resp.StatusCode != 302 {
		return fmt.Errorf("BookTracker login HTTP %d", resp.StatusCode)
	}

	// Verify we got an authenticated session cookie. phpBB sets
	// *_sid cookies for anonymous visitors too, so we require one of the
	// persistent-login cookies that only appear after a real login.
	// Known names: phpbb2mysql_data, phpbb3_data, bb_data, bb_t (autologin token).
	hasSession := false
	if parsedURL, parseErr := url.Parse(btURL); parseErr == nil && parsedURL != nil {
		hasSession = HasBookTrackerSessionCookie(client.Jar.Cookies(parsedURL))
	}
	if !hasSession && resp.Request != nil && resp.Request.URL != nil {
		hasSession = HasBookTrackerSessionCookie(client.Jar.Cookies(resp.Request.URL))
	}
	if !hasSession {
		return fmt.Errorf("BookTracker login failed: no authenticated session cookie received (check credentials)")
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.authGen != gen {
		return fmt.Errorf("BookTracker credentials changed during login")
	}
	b.loggedIn = true
	b.loginTime = time.Now()
	slog.Debug("BookTracker login successful")
	return nil
}

// reauth clears session state and re-authenticates.
func (b *BookTracker) reauth(ctx context.Context) error {
	b.mu.Lock()
	b.loggedIn = false
	b.mu.Unlock()
	return b.login(ctx)
}

func (b *BookTracker) Search(ctx context.Context, query string) ([]models.SearchResult, error) {
	if err := b.login(ctx); err != nil {
		return nil, fmt.Errorf("BookTracker login: %w", err)
	}

	results, err := b.doSearch(ctx, query)
	if err != nil {
		// On auth failure, try re-auth once.
		if errors.Is(err, errBookTrackerAuthExpired) {
			slog.Warn("BookTracker search got auth error, re-authenticating", "error", err)
			if reErr := b.reauth(ctx); reErr != nil {
				return nil, fmt.Errorf("BookTracker re-auth: %w", reErr)
			}
			return b.doSearch(ctx, query)
		}
		return nil, err
	}
	return results, nil
}

func (b *BookTracker) doSearch(ctx context.Context, query string) ([]models.SearchResult, error) {
	_, btURL, _, _ := b.cfg.BookTrackerConfig()
	baseURL := strings.TrimRight(btURL, "/")
	// BookTracker runs TorrentPier: torrent search lives at tracker.php with
	// query parameter "nm", sorted by seeders (o=10) descending (s=2).
	searchURL := fmt.Sprintf("%s/tracker.php?nm=%s&o=10&s=2&tm=-1&sns=-1",
		baseURL, url.QueryEscape(query))

	req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", b.cfg.UserAgent)

	resp, err := b.getAuthClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("BookTracker search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("BookTracker HTTP %d: %w", resp.StatusCode, errBookTrackerAuthExpired)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("BookTracker HTTP %d", resp.StatusCode)
	}
	if resp.Request != nil && resp.Request.URL != nil &&
		strings.HasSuffix(strings.ToLower(resp.Request.URL.Path), "/login.php") {
		return nil, fmt.Errorf("BookTracker redirected to login: %w", errBookTrackerAuthExpired)
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("BookTracker parse HTML: %w", err)
	}

	// TorrentPier returns HTTP 200 with a login form when the session expires.
	// Require absence of logout links and the tracker results table so a
	// legitimate 0-result search on skins with a hidden login modal does not
	// false-positive as expired auth.
	if doc.Find(`input[name="login_username"]`).Length() > 0 &&
		doc.Find(`a[href*="logout"]`).Length() == 0 &&
		doc.Find(`#tor-tbl, tr[id^="tor_"], a.tLink, a.topictitle`).Length() == 0 {
		return nil, fmt.Errorf("BookTracker login form returned: %w", errBookTrackerAuthExpired)
	}

	return b.parseSearchResults(doc, baseURL), nil
}

func (b *BookTracker) parseSearchResults(doc *goquery.Document, baseURL string) []models.SearchResult {
	sourceName := b.Name()
	mediaType := "ebook"
	if b.tab == "audiobook" {
		mediaType = "audiobook"
	}

	var results []models.SearchResult
	seenTopics := make(map[string]bool)

	// Prefer explicit TorrentPier torrent rows first; fall back to leaf <tr>
	// elements only so outer layout tables cannot match and consume the first row.
	rows := doc.Find(`tr[id^="tor_"]`)
	if rows.Length() == 0 {
		rows = doc.Find(`tr:has(a.tLink):not(:has(tr))`)
	}
	if rows.Length() == 0 {
		rows = doc.Find(`tr:has(a.topictitle):not(:has(tr))`)
	}

	rows.Each(func(i int, s *goquery.Selection) {
		if len(results) >= 20 {
			return
		}

		link := s.Find("a.tLink").First()
		if link.Length() == 0 {
			link = s.Find("a.topictitle").First()
		}
		href, exists := link.Attr("href")
		if !exists {
			return
		}

		// Extract topic ID.
		matches := btTopicLinkRe.FindStringSubmatch(href)
		if len(matches) < 2 {
			return
		}
		topicID := matches[1]

		if seenTopics[topicID] {
			return
		}
		seenTopics[topicID] = true

		title := strings.TrimSpace(link.Text())
		if title == "" {
			return
		}

		if IsSuspicious(title) {
			return
		}

		// Extract forum/category label to distinguish ebooks from audiobooks.
		forumName := strings.TrimSpace(
			s.Find(`a[href*="tracker.php?f="], a[href*="viewforum.php?f="], td.f-name-col a`).First().Text(),
		)

		// Extract format, preferring bracketed/parenthesized metadata over prose.
		format := extractBookTrackerFormat(title)

		isAudio := isBookTrackerAudio(forumName, title, format)
		if b.tab == "audiobook" && !isAudio {
			return
		}
		if b.tab != "audiobook" && isAudio {
			return
		}

		// Extract author from title (format: "Author - Title [details]").
		author := ""
		if m := btAuthorRe.FindStringSubmatch(title); len(m) > 1 {
			author = strings.TrimSpace(m[1])
		}

		// Extract size: prefer TorrentPier's exact byte count inside td.tor-size > u,
		// falling back to column 6 only when td.tor-size is absent, then row text.
		var sizeBytes int64
		var sizeHuman string
		uEl := s.Find("td.tor-size u").First()
		if uEl.Length() == 0 && s.Find("td.tor-size").Length() == 0 {
			uEl = s.Find("td:nth-child(6) > u").First()
		}
		if uEl.Length() > 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(uEl.Text()), 10, 64); err == nil && n > 0 {
				sizeBytes = n
				sizeHuman = HumanSize(n)
			}
		}
		if sizeHuman == "" {
			rowText := s.Text()
			if m := btSizeRe.FindStringSubmatch(rowText); len(m) > 1 {
				sizeHuman = m[1] + " " + m[2]
				sizeBytes = int64(parseSizeBytes(sizeHuman))
			}
		}

		// Extract seeders only from explicit seeder cells (never .leech, so
		// 0-seeder torrents cannot inherit leecher counts and bypass filtering).
		seeders := 0
		seedEl := s.Find("td.seedmed b, td.seedmed, .seedmed, .seed, b.seedmed, span.seedmed")
		if seedEl.Length() == 0 {
			seedEl = s.Find("td.seedLeach, td.leechseed")
		}
		if seedEl.Length() > 0 {
			seedText := strings.TrimSpace(seedEl.First().Text())
			if m := btSeedRe.FindStringSubmatch(seedText); len(m) > 1 {
				seeders, _ = strconv.Atoi(m[1])
			}
		}

		leechers := 0
		leechEl := s.Find("td.leechmed b, td.leechmed")
		if leechEl.Length() > 0 {
			leechText := strings.TrimSpace(leechEl.First().Text())
			if m := btSeedRe.FindStringSubmatch(leechText); len(m) > 1 {
				leechers, _ = strconv.Atoi(m[1])
			}
		}

		viewURL := resolveBookTrackerURL(baseURL, href)
		if viewURL == "" {
			viewURL = baseURL + "/viewtopic.php?t=" + topicID
		}
		downloadURL := ""
		if dlHref, ok := s.Find(`a.tr-dl, a.dl-stub, a[href*="download.php?"], a[href*="dl.php?"]`).First().Attr("href"); ok {
			downloadURL = resolveBookTrackerURL(baseURL, dlHref)
		}
		if downloadURL == "" {
			downloadURL = baseURL + "/download.php?t=" + topicID
		}

		results = append(results, models.SearchResult{
			Source:      sourceName,
			Title:       title,
			Author:      author,
			DownloadURL: downloadURL,
			URL:         viewURL,
			Seeders:     seeders,
			Leechers:    leechers,
			Size:        sizeBytes,
			SizeHuman:   sizeHuman,
			Format:      format,
			Indexer:     "BookTracker",
			MediaType:   mediaType,
		})
	})

	return results
}
