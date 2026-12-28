package organize

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/links"
)

// LibraryTargets handles importing organized files into external libraries.
type LibraryTargets struct {
	cfg    *config.Config
	client *http.Client
	// afterImport runs once an import has been handed to the libraries.
	afterImport atomic.Pointer[func()]
}

// NewLibraryTargets creates a new library targets handler.
func NewLibraryTargets(cfg *config.Config) *LibraryTargets {
	return &LibraryTargets{
		cfg: cfg,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// SetAfterImport sets a function to run after every import, once the
// libraries have been asked to scan.
func (lt *LibraryTargets) SetAfterImport(fn func()) {
	lt.afterImport.Store(&fn)
}

func (lt *LibraryTargets) imported() {
	if fn := lt.afterImport.Load(); fn != nil && *fn != nil {
		(*fn)()
	}
}

// ImportEbook copies to the Calibre and Kavita libraries and triggers scans on
// ABS and Kavita. This is the only place ebooks are copied to them. Pass the
// title the file was organized under, so the libraries agree. A missing author
// is read from the EPUB, as OrganizeEbook does.
func (lt *LibraryTargets) ImportEbook(filePath, title, author string) {
	if author == "" && strings.HasSuffix(strings.ToLower(filePath), ".epub") {
		if meta, err := ExtractEPUBMeta(filePath); err == nil {
			author = meta.Author
		}
	}
	lt.copyToCalibre(filePath, title, author)
	lt.copyToKavitaEbook(filePath, title, author)
	lt.scanABSEbookLibrary()
	// Issue #98: ebooks landing in a Kavita library folder stayed invisible
	// until someone scanned by hand — only manga ever asked Kavita to look.
	_, _, _, _, kavitaEbookLibID, _, _ := lt.cfg.KavitaConfig()
	lt.scanKavita(kavitaEbookLibID)
	lt.imported()
}

// ImportAudiobook triggers ABS library scan.
func (lt *LibraryTargets) ImportAudiobook() {
	lt.scanABSAudiobookLibrary()
	lt.imported()
}

// ImportManga copies to Kavita and Komga manga libraries and triggers scans. This
// is the only place manga is copied to them. filePath may be a directory.
func (lt *LibraryTargets) ImportManga(filePath, seriesTitle string) {
	lt.copyToKavitaManga(filePath, seriesTitle)
	_, _, _, _, _, kavitaMangaLibID, _ := lt.cfg.KavitaConfig()
	lt.scanKavita(kavitaMangaLibID)
	lt.copyToKomga(filePath, seriesTitle)
	lt.scanKomga()
	lt.imported()
}

// copyToCalibre copies an ebook to the Calibre library directory.
func (lt *LibraryTargets) copyToCalibre(filePath, title, author string) {
	_, calibrePath := lt.cfg.CalibreConfig()
	if calibrePath == "" {
		return
	}
	if author == "" {
		author = "Unknown"
	}

	destDir := filepath.Join(calibrePath, sanitizePath(author, 80), sanitizePath(title, 80))
	if err := os.MkdirAll(destDir, 0755); err != nil {
		slog.Error("create calibre dir failed", "error", err)
		return
	}

	destPath := filepath.Join(destDir, filepath.Base(filePath))
	if err := copyFile(filePath, destPath); err != nil {
		slog.Error("copy to calibre failed", "error", err)
		return
	}
	slog.Info("copied to calibre library", "path", destPath)
}

// copyToKavitaEbook copies an ebook to the Kavita ebook library.
func (lt *LibraryTargets) copyToKavitaEbook(filePath, title, author string) {
	lt.cfg.RLock()
	kavitaLibPath := lt.cfg.KavitaLibraryPath
	lt.cfg.RUnlock()
	if kavitaLibPath == "" {
		return
	}
	if author == "" {
		author = "Unknown"
	}

	destDir, err := joinUnder(kavitaLibPath, filepath.Join(sanitizePath(author, 80), sanitizePath(title, 80)))
	if err != nil {
		slog.Error("kavita ebook path rejected", "error", err)
		return
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		slog.Error("create kavita ebook dir failed", "error", err)
		return
	}

	destPath := filepath.Join(destDir, filepath.Base(filePath))
	if err := copyFile(filePath, destPath); err != nil {
		slog.Error("copy to kavita ebook library failed", "error", err)
		return
	}
	slog.Info("copied to kavita ebook library", "path", destPath)
}

// copyToKavitaManga copies manga to the Kavita manga library.
func (lt *LibraryTargets) copyToKavitaManga(filePath, seriesTitle string) {
	lt.cfg.RLock()
	kavitaMangaPath := lt.cfg.KavitaMangaLibraryPath
	lt.cfg.RUnlock()
	if kavitaMangaPath == "" {
		return
	}

	// The same series folder OrganizeManga uses, so volumes stay together.
	destDir, err := joinUnder(kavitaMangaPath, cleanSeriesTitle(seriesTitle))
	if err != nil {
		slog.Error("kavita manga path rejected", "error", err)
		return
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		slog.Error("create kavita manga dir failed", "error", err)
		return
	}

	sources := []string{filePath}
	if info, err := os.Stat(filePath); err == nil && info.IsDir() {
		entries, err := os.ReadDir(filePath)
		if err != nil {
			slog.Error("read manga folder failed", "error", err)
			return
		}
		sources = sources[:0]
		for _, entry := range entries {
			if !entry.IsDir() {
				sources = append(sources, filepath.Join(filePath, entry.Name()))
			}
		}
	}
	for _, src := range sources {
		if err := copyFile(src, filepath.Join(destDir, filepath.Base(src))); err != nil {
			slog.Error("copy to kavita manga library failed", "file", src, "error", err)
			return
		}
	}
	slog.Info("copied to kavita manga library", "path", destDir)
}

// scanABSAudiobookLibrary triggers an Audiobookshelf audiobook library scan.
func (lt *LibraryTargets) scanABSAudiobookLibrary() {
	absURL, absToken, absLibID, _, _ := lt.cfg.ABSConfig()
	if absURL == "" || absToken == "" || absLibID == "" {
		return
	}
	lt.absLibraryScan(absURL, absToken, absLibID)
}

// scanABSEbookLibrary triggers an Audiobookshelf ebook library scan.
func (lt *LibraryTargets) scanABSEbookLibrary() {
	absURL, absToken, _, absEbookLibID, _ := lt.cfg.ABSConfig()
	if absURL == "" || absToken == "" || absEbookLibID == "" {
		return
	}
	lt.absLibraryScan(absURL, absToken, absEbookLibID)
}

func (lt *LibraryTargets) absLibraryScan(absURL, absToken, libraryID string) {
	url := fmt.Sprintf("%s/api/libraries/%s/scan", absURL, libraryID)
	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		slog.Error("abs scan request creation failed", "error", err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+absToken)

	resp, err := lt.client.Do(req)
	if err != nil {
		// Include the configured base URL: the most common cause of a
		// failure here is a malformed ABS_URL, and the bare net/http error
		// ("unsupported protocol scheme") never says which URL it came from.
		slog.Error("abs scan failed", "library_id", libraryID, "abs_url", absURL, "error", err)
		return
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 300 {
		slog.Info("abs library scan triggered", "library_id", libraryID)
	} else {
		slog.Warn("abs scan returned non-success", "library_id", libraryID, "status", resp.StatusCode)
	}
}

// scanKavita triggers a Kavita library scan. When libraryID is set only that
// library is scanned; otherwise every library is, which is the only correct
// default — Kavita's /api/Library/scan requires a libraryId query parameter
// and answers HTTP 400 without one, so the old parameter-less call never
// actually scanned anything.
func (lt *LibraryTargets) scanKavita(libraryID string) {
	kavitaURL, kavitaUser, kavitaPass, kavitaAPIKey, _, _, _ := lt.cfg.KavitaConfig()
	if kavitaURL == "" || (kavitaAPIKey == "" && (kavitaUser == "" || kavitaPass == "")) {
		return
	}

	authorize, err := links.KavitaAuthorizer(context.Background(), lt.client, kavitaURL, kavitaAPIKey, kavitaUser, kavitaPass)
	if err != nil {
		slog.Error("kavita login failed", "error", err)
		return
	}

	url := fmt.Sprintf("%s/api/Library/scan-all", kavitaURL)
	if libraryID != "" {
		url = fmt.Sprintf("%s/api/Library/scan?libraryId=%s&force=false",
			kavitaURL, neturl.QueryEscape(libraryID))
	}

	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		slog.Error("kavita scan request creation failed", "error", err)
		return
	}
	authorize(req)

	resp, err := lt.client.Do(req)
	if err != nil {
		slog.Error("kavita scan failed", "kavita_url", kavitaURL, "error", err)
		return
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 300 {
		slog.Info("kavita library scan triggered", "library_id", libraryID)
	} else {
		slog.Warn("kavita scan returned non-success", "library_id", libraryID, "status", resp.StatusCode)
	}
}

// copyToKomga copies a manga file to the Komga library path.
func (lt *LibraryTargets) copyToKomga(filePath, seriesTitle string) {
	komgaURL, komgaUser, komgaPass, _, komgaLibPath := lt.cfg.KomgaConfig()
	if komgaURL == "" || komgaUser == "" || komgaPass == "" || komgaLibPath == "" {
		return
	}

	safeTitle := sanitizePath(seriesTitle, 80)
	destDir := filepath.Join(komgaLibPath, safeTitle)
	if err := os.MkdirAll(destDir, 0755); err != nil {
		slog.Error("create komga dir failed", "error", err)
		return
	}

	destPath := filepath.Join(destDir, filepath.Base(filePath))
	if err := copyFile(filePath, destPath); err != nil {
		slog.Error("copy to komga failed", "error", err)
		return
	}
	slog.Info("copied to komga library", "path", destPath)
}

// scanKomga triggers a Komga library scan.
func (lt *LibraryTargets) scanKomga() {
	komgaURL, komgaUser, komgaPass, komgaLibID, _ := lt.cfg.KomgaConfig()
	if komgaURL == "" || komgaUser == "" || komgaPass == "" || komgaLibID == "" {
		return
	}

	url := fmt.Sprintf("%s/api/v1/libraries/%s/scan", komgaURL, komgaLibID)
	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		slog.Error("komga scan request creation failed", "error", err)
		return
	}
	req.SetBasicAuth(komgaUser, komgaPass)

	resp, err := lt.client.Do(req)
	if err != nil {
		slog.Error("komga scan failed", "error", err)
		return
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 300 {
		slog.Info("komga library scan triggered")
	} else {
		slog.Warn("komga scan returned non-success", "status", resp.StatusCode)
	}
}

// ABSAutoMatch triggers Audible metadata match for a library item.
func (lt *LibraryTargets) ABSAutoMatch(itemID string) {
	absURL, absToken, _, _, _ := lt.cfg.ABSConfig()
	if absURL == "" || absToken == "" {
		return
	}

	url := fmt.Sprintf("%s/api/items/%s/match", absURL, itemID)
	payload, _ := json.Marshal(map[string]string{"provider": "audible"})
	req, err := http.NewRequest("POST", url, bytes.NewReader(payload))
	if err != nil {
		slog.Error("abs match request creation failed", "error", err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+absToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := lt.client.Do(req)
	if err != nil {
		slog.Error("abs auto-match failed", "error", err)
		return
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 300 {
		slog.Info("abs auto-matched item", "item_id", itemID)
	}
}

// ABSAutoMatchNewItems scans for new audiobook items and triggers Audible match.
func (lt *LibraryTargets) ABSAutoMatchNewItems(knownIDs map[string]bool) {
	absURL, absToken, absLibID, _, _ := lt.cfg.ABSConfig()
	if absURL == "" || absToken == "" || absLibID == "" {
		return
	}

	url := fmt.Sprintf("%s/api/libraries/%s/items?limit=100", absURL, absLibID)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+absToken)

	resp, err := lt.client.Do(req)
	if err != nil {
		slog.Error("abs items list failed", "error", err)
		return
	}
	defer resp.Body.Close()

	var data struct {
		Results []struct {
			ID string `json:"id"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return
	}

	for _, item := range data.Results {
		if knownIDs[item.ID] {
			continue
		}
		lt.ABSAutoMatch(item.ID)
	}
}

// ABSCleanupDuplicateEbooks checks for duplicate entries after ebook import.
// Keeps the Calibre version and removes ABS-only duplicates.
func (lt *LibraryTargets) ABSCleanupDuplicateEbooks(title string) {
	absURL, absToken, _, absEbookLibID, _ := lt.cfg.ABSConfig()
	if absURL == "" || absToken == "" || absEbookLibID == "" {
		return
	}

	url := fmt.Sprintf("%s/api/libraries/%s/items?limit=100&filter=title=%s",
		absURL, absEbookLibID, title)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+absToken)

	resp, err := lt.client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	var data struct {
		Results []struct {
			ID    string `json:"id"`
			Media struct {
				LibraryFiles []struct {
					Metadata struct {
						Path string `json:"path"`
					} `json:"metadata"`
				} `json:"libraryFiles"`
			} `json:"media"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return
	}

	if len(data.Results) <= 1 {
		return
	}

	// Keep the first item, delete duplicates.
	for i := 1; i < len(data.Results); i++ {
		delURL := fmt.Sprintf("%s/api/items/%s", absURL, data.Results[i].ID)
		delReq, _ := http.NewRequest("DELETE", delURL, nil)
		delReq.Header.Set("Authorization", "Bearer "+absToken)
		delResp, err := lt.client.Do(delReq)
		if err == nil {
			delResp.Body.Close()
			slog.Info("abs duplicate removed", "title", title, "item_id", data.Results[i].ID)
		}
	}
}

func copyFile(src, dst string) error {
	return copyFileForOrg(src, dst)
}
