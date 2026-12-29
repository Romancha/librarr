package search

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/models"
)

// Flibusta searches the Flibusta OPDS catalog for Russian-language books.
type Flibusta struct {
	cfg    *config.Config
	client *http.Client
}

// NewFlibusta creates a new Flibusta OPDS searcher.
func NewFlibusta(cfg *config.Config, client *http.Client) *Flibusta {
	return &Flibusta{cfg: cfg, client: client}
}

func (f *Flibusta) Name() string         { return "flibusta" }
func (f *Flibusta) Label() string        { return "Flibusta" }
func (f *Flibusta) Enabled() bool        { return f.cfg.HasFlibusta() }
func (f *Flibusta) SearchTab() string    { return "main" }
func (f *Flibusta) DownloadType() string { return "direct" }

var (
	flEntryRe    = regexp.MustCompile(`(?s)<entry>(.*?)</entry>`)
	flTitleRe    = regexp.MustCompile(`(?s)<title[^>]*>(.*?)</title>`)
	flAuthorRe   = regexp.MustCompile(`(?s)<author[^>]*>.*?<name>(.*?)</name>`)
	flLinkRe     = regexp.MustCompile(`<link[^>]*rel="http://opds-spec\.org/acquisition"[^>]*href="([^"]+)"[^>]*type="([^"]+)"[^>]*/?>`)
	flLinkRe2    = regexp.MustCompile(`<link[^>]*type="([^"]+)"[^>]*href="([^"]+)"[^>]*rel="http://opds-spec\.org/acquisition"[^>]*/?>`)
	flCoverRe    = regexp.MustCompile(`<link[^>]*rel="http://opds-spec\.org/image"[^>]*href="([^"]+)"`)
	flCoverRe2   = regexp.MustCompile(`<link[^>]*href="([^"]+)"[^>]*rel="http://opds-spec\.org/image"`)
	flTagRe      = regexp.MustCompile(`<[^>]+>`)
	flContentRe  = regexp.MustCompile(`(?s)<content[^>]*>(.*?)</content>`)
	flSizeRe     = regexp.MustCompile(`(\d+[\.\d]*\s*[КKМMG]?[iI]?[БBb]?)`)
	flBookIDRe   = regexp.MustCompile(`(?:/b/|urn:b:)(\d+)`)
	flAuthorIDRe = regexp.MustCompile(`<link[^>]*\bhref=["'][^"']*/opds/author/(\d+)(?:[/?#][^"']*)?["']`)
)

// formatPriority defines the preferred download format order.
var formatPriority = map[string]int{
	"application/epub+zip":           1,
	"application/epub":               2,
	"application/fb2+zip":            3,
	"application/fb2":                4,
	"application/x-mobipocket-ebook": 5,
	"application/pdf":                6,
	"text/html":                      7,
	"text/plain":                     8,
}

const (
	flibustaMaxOPDSBytes       = 4 << 20
	flibustaMaxResults         = 20
	flibustaAuthorFallbackTime = 10 * time.Second
)

func (f *Flibusta) fetchOPDS(ctx context.Context, targetURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)

	resp, err := f.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("flibusta request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("flibusta HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, flibustaMaxOPDSBytes))
	if err != nil {
		return "", fmt.Errorf("flibusta read body: %w", err)
	}
	if len(body) == flibustaMaxOPDSBytes {
		slog.Debug("flibusta OPDS response hit size cap", "url", targetURL, "bytes", flibustaMaxOPDSBytes)
	}
	return string(body), nil
}

func (f *Flibusta) Search(ctx context.Context, query string) ([]models.SearchResult, error) {
	_, flibustaURL := f.cfg.FlibustaConfig()
	baseURL := config.NormalizeFlibustaBaseURL(flibustaURL)
	searchURL := fmt.Sprintf("%s/opds/search?searchType=books&searchTerm=%s",
		baseURL, url.QueryEscape(query))

	content, err := f.fetchOPDS(ctx, searchURL)
	if err != nil {
		return nil, err
	}

	results := f.parseOPDSBooks(content, flibustaMaxResults)
	if len(results) == 0 {
		// Flibusta's searchType=books matches book titles only. Fall back to
		// author search so author and "author + title" queries still return matches.
		authorResults, fbErr := f.searchByAuthor(ctx, baseURL, query)
		if fbErr != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		results = authorResults
	}

	slog.Debug("flibusta search complete", "query", query, "results", len(results))
	return results, nil
}

func (f *Flibusta) lookupAuthorIDs(ctx context.Context, baseURL, term string) ([]string, error) {
	authorsURL := fmt.Sprintf("%s/opds/search?searchType=authors&searchTerm=%s",
		baseURL, url.QueryEscape(term))
	content, err := f.fetchOPDS(ctx, authorsURL)
	if err != nil {
		return nil, err
	}

	seenAuthors := make(map[string]bool)
	var authorIDs []string
	for _, m := range flAuthorIDRe.FindAllStringSubmatch(content, -1) {
		if len(m) < 2 || seenAuthors[m[1]] {
			continue
		}
		seenAuthors[m[1]] = true
		authorIDs = append(authorIDs, m[1])
		if len(authorIDs) >= 2 {
			break
		}
	}
	return authorIDs, nil
}

func (f *Flibusta) searchByAuthor(ctx context.Context, baseURL, query string) ([]models.SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fbCtx, cancel := context.WithTimeout(ctx, flibustaAuthorFallbackTime)
	defer cancel()

	authorIDs, err := f.lookupAuthorIDs(fbCtx, baseURL, query)
	if err != nil {
		if fbCtx.Err() == nil {
			slog.Warn("flibusta author fallback failed", "query", query, "error", err)
		}
		return nil, err
	}

	// For combined "Author Title" / "Title Author" queries, full-query author
	// search returns 0. Probe first and last non-short word as author surname.
	if len(authorIDs) == 0 {
		words := strings.Fields(query)
		if len(words) >= 2 {
			candidates := []string{words[0], words[len(words)-1]}
			seenCand := make(map[string]bool, 2)
			for _, tok := range candidates {
				if fbCtx.Err() != nil {
					break
				}
				norm := normalizeSearchText(tok)
				if utf8.RuneCountInString(norm) < 3 || seenCand[norm] {
					continue
				}
				seenCand[norm] = true
				ids, tokErr := f.lookupAuthorIDs(fbCtx, baseURL, tok)
				if tokErr != nil {
					if fbCtx.Err() == nil {
						slog.Warn("flibusta author token lookup failed", "token", tok, "error", tokErr)
					}
					continue
				}
				if len(ids) > 0 {
					authorIDs = ids
					break
				}
			}
		}
	}

	if len(authorIDs) == 0 {
		return nil, fbCtx.Err()
	}

	// Fetch matched authors' book feeds concurrently within the bounded sub-context.
	perAuthor := make([][]models.SearchResult, len(authorIDs))
	var wg sync.WaitGroup
	for idx, id := range authorIDs {
		wg.Add(1)
		go func(i int, authorID string) {
			defer wg.Done()
			if fbCtx.Err() != nil {
				return
			}
			booksURL := fmt.Sprintf("%s/opds/author/%s/alphabet", baseURL, authorID)
			feed, fetchErr := f.fetchOPDS(fbCtx, booksURL)
			if fetchErr != nil {
				if fbCtx.Err() == nil {
					slog.Warn("flibusta author books fetch failed", "author_id", authorID, "error", fetchErr)
				}
				return
			}
			// Filter against query before capping so prolific authors' relevant
			// titles later in the alphabet are not dropped by the 20-item limit.
			var matched []models.SearchResult
			for _, book := range f.parseOPDSBooks(feed, 0) {
				if resultRelevant(book.Title, book.Author, query) {
					matched = append(matched, book)
				}
			}
			perAuthor[i] = matched
		}(idx, id)
	}
	wg.Wait()

	// Interleave across matched authors so the first author cannot starve the second.
	seenBooks := make(map[string]bool)
	var results []models.SearchResult
	for round := 0; len(results) < flibustaMaxResults; round++ {
		progressed := false
		for _, list := range perAuthor {
			if round >= len(list) {
				continue
			}
			progressed = true
			book := list[round]
			key := flibustaBookKey(book)
			if seenBooks[key] {
				continue
			}
			seenBooks[key] = true
			results = append(results, book)
			if len(results) >= flibustaMaxResults {
				break
			}
		}
		if !progressed {
			break
		}
	}
	return results, fbCtx.Err()
}

func flibustaBookKey(book models.SearchResult) string {
	if book.SourceID != "" {
		return "id:" + book.SourceID
	}
	if book.DownloadURL != "" {
		return "dl:" + book.DownloadURL
	}
	return "ta:" + normalizeSearchText(book.Title) + "\x00" + normalizeSearchText(book.Author)
}

func (f *Flibusta) parseOPDSBooks(content string, maxResults int) []models.SearchResult {
	entries := flEntryRe.FindAllStringSubmatch(content, -1)

	var results []models.SearchResult
	for _, entry := range entries {
		if maxResults > 0 && len(results) >= maxResults {
			break
		}
		entryText := entry[1]

		// Title
		titleMatch := flTitleRe.FindStringSubmatch(entryText)
		if titleMatch == nil {
			continue
		}
		title := strings.TrimSpace(flTagRe.ReplaceAllString(titleMatch[1], ""))
		if title == "" {
			continue
		}

		// Author
		author := ""
		if authorMatch := flAuthorRe.FindStringSubmatch(entryText); authorMatch != nil {
			author = strings.TrimSpace(flTagRe.ReplaceAllString(authorMatch[1], ""))
		}

		// Book ID from entry (needed for SourceID and download links).
		bookID := ""
		if idMatch := flBookIDRe.FindStringSubmatch(entryText); idMatch != nil {
			bookID = idMatch[1]
		}

		// Cover URL.
		coverURL := ""
		if coverMatch := flCoverRe.FindStringSubmatch(entryText); coverMatch != nil {
			coverURL = f.resolveURL(coverMatch[1])
		} else if coverMatch := flCoverRe2.FindStringSubmatch(entryText); coverMatch != nil {
			coverURL = f.resolveURL(coverMatch[1])
		}

		// Find best download link (prefer epub).
		bestHref, bestFormat := f.bestAcquisitionLink(entryText, bookID)

		// Extract size from <content> if available.
		sizeHuman := ""
		if contentMatch := flContentRe.FindStringSubmatch(entryText); contentMatch != nil {
			sizeMatch := flSizeRe.FindStringSubmatch(flTagRe.ReplaceAllString(contentMatch[1], " "))
			if sizeMatch != nil {
				sizeHuman = sizeMatch[1]
			}
		}

		// Derive format from MIME type.
		format := formatFromMIME(bestFormat)

		sourceID := ""
		if bookID != "" {
			sourceID = fmt.Sprintf("flibusta-%s", bookID)
		}

		results = append(results, models.SearchResult{
			Source:      "flibusta",
			Title:       title,
			Author:      author,
			SourceID:    sourceID,
			CoverURL:    coverURL,
			URL:         bestHref,
			DownloadURL: bestHref,
			SizeHuman:   sizeHuman,
			Format:      format,
		})
	}

	return results
}

// bestAcquisitionLink finds the best download link from OPDS acquisition links.
// Prefers epub, then fb2, then mobi, then other formats.
func (f *Flibusta) bestAcquisitionLink(entryText, bookID string) (href, mime string) {
	type link struct {
		href string
		mime string
	}
	var links []link

	// Match pattern: href before type
	for _, m := range flLinkRe.FindAllStringSubmatch(entryText, -1) {
		if len(m) >= 3 {
			links = append(links, link{href: m[1], mime: m[2]})
		}
	}
	// Match pattern: type before href
	for _, m := range flLinkRe2.FindAllStringSubmatch(entryText, -1) {
		if len(m) >= 3 {
			links = append(links, link{href: m[2], mime: m[1]})
		}
	}

	if len(links) == 0 {
		// Fallback: construct download URL from book ID.
		if bookID != "" {
			return f.resolveURL(fmt.Sprintf("/b/%s/epub", bookID)), "application/epub"
		}
		return "", ""
	}

	// Pick the link with the highest format priority (lowest number).
	best := links[0]
	bestPri := 99
	for _, l := range links {
		if pri, ok := formatPriority[l.mime]; ok && pri < bestPri {
			bestPri = pri
			best = l
		}
	}

	return f.resolveURL(best.href), best.mime
}

// resolveURL converts a relative URL to absolute using the Flibusta base URL.
func (f *Flibusta) resolveURL(href string) string {
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return href
	}
	_, flibustaURL := f.cfg.FlibustaConfig()
	baseURL := config.NormalizeFlibustaBaseURL(flibustaURL)
	return baseURL + href
}

// formatFromMIME returns a short format string from a MIME type.
func formatFromMIME(mime string) string {
	m := strings.ToLower(mime)
	switch {
	case strings.Contains(m, "epub"):
		return "EPUB"
	case strings.Contains(m, "fb2"):
		return "FB2"
	case strings.Contains(m, "mobipocket") || strings.Contains(m, "mobi"):
		return "MOBI"
	case strings.Contains(m, "pdf"):
		return "PDF"
	case strings.Contains(m, "html"):
		return "HTML"
	case strings.Contains(m, "plain") || strings.Contains(m, "txt"):
		return "TXT"
	default:
		return ""
	}
}
