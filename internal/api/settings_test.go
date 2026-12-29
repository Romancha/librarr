package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/db"
	"github.com/JeremiahM37/librarr/internal/download"
	"github.com/JeremiahM37/librarr/internal/search"
	"github.com/JeremiahM37/librarr/internal/sources"
)

// settingsTestServer builds the minimum Server needed for settings handler
// tests: an on-disk SettingsFile, a real in-memory DB (LogActivity needs one),
// and a search.Manager (ForeignLangFilterEnabled is read on GET).
func settingsTestServer(t *testing.T) (*Server, string) {
	t.Helper()

	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")

	cfg := &config.Config{
		SettingsFile: settingsPath,
		// Seed the env-layer values that the handler injects as defaults.
		ProwlarrURL:    "http://env-prowlarr:9696",
		ProwlarrAPIKey: "ENV_API_KEY",
		QBUrl:          "http://env-qbit:8080",
		QBUser:         "admin",
		QBPass:         "env-qb-pass",
	}

	database, err := db.New(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("create test db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	health := search.NewHealthTracker(3, 300)
	searchMgr := search.NewManager(cfg, nil, health)

	return &Server{cfg: cfg, db: database, searchMgr: searchMgr}, settingsPath
}

func saveSettings(t *testing.T, s *Server, payload map[string]interface{}) {
	t.Helper()
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), ctxUsername, "admin"))
	rr := httptest.NewRecorder()
	s.handleSaveSettings(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("save returned %d: %s", rr.Code, rr.Body.String())
	}
}

func readSettingsFile(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		// Treat missing file as empty — that's the post-clear state.
		return map[string]interface{}{}
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("settings.json malformed: %v", err)
	}
	return m
}

// TestSaveSettings_EmptyStringDeletesKey — regression guard for the bug found
// in E2E. Clearing a UI field must remove the override from settings.json so
// the env value reapplies; persisting "" would make /api/settings disagree
// with the runtime cfg.
func TestSaveSettings_EmptyStringDeletesKey(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{"prowlarr_url": "http://custom:9696"})
	if got := readSettingsFile(t, path)["prowlarr_url"]; got != "http://custom:9696" {
		t.Fatalf("setup: expected URL persisted, got %v", got)
	}

	saveSettings(t, s, map[string]interface{}{"prowlarr_url": ""})

	stored := readSettingsFile(t, path)
	if _, present := stored["prowlarr_url"]; present {
		t.Errorf("empty-string save should delete the key, but it is still present: %v", stored)
	}
}

func TestSaveSettings_NormalizesAnnasDomain(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{
		"annas_archive_domain": " https://Annas-Archive.GD/search/ ",
	})

	if got := readSettingsFile(t, path)["annas_archive_domain"]; got != "annas-archive.gd" {
		t.Errorf("expected normalized domain, got %v", got)
	}
}

// TestSaveSettings_FalseBoolPersists — the empty-string-delete rule must NOT
// drop legitimate falsy values like bool false. Toggles depend on this.
func TestSaveSettings_FalseBoolPersists(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{"remove_torrent_after_import": false})

	stored := readSettingsFile(t, path)
	v, present := stored["remove_torrent_after_import"]
	if !present {
		t.Fatal("bool false should be persisted, but key was deleted")
	}
	if b, ok := v.(bool); !ok || b != false {
		t.Errorf("expected false, got %v (%T)", v, v)
	}
}

// TestSaveSettings_MaskedSentinelPreservesRealValue — when a user saves a form
// without touching a sensitive field, the JS sends back the masked sentinel
// "--------". The handler must drop that key entirely so the previously-saved
// real value remains on disk. Without this, a single UI save could wipe every
// API key in settings.json.
func TestSaveSettings_MaskedSentinelPreservesRealValue(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{
		"prowlarr_url":     "http://saved:9696",
		"prowlarr_api_key": "REAL_SECRET_KEY",
	})

	// User edits only the URL and submits the form; API key field still holds
	// the "--------" mask the GET handler returned.
	saveSettings(t, s, map[string]interface{}{
		"prowlarr_url":     "http://updated:9696",
		"prowlarr_api_key": maskedValue,
	})

	stored := readSettingsFile(t, path)
	if got := stored["prowlarr_url"]; got != "http://updated:9696" {
		t.Errorf("URL should have updated, got %v", got)
	}
	if got := stored["prowlarr_api_key"]; got != "REAL_SECRET_KEY" {
		t.Errorf("real API key should have been preserved, got %v", got)
	}
}

// TestSaveSettings_WriteFailureDoesNotLeakPath — when the on-disk write fails
// (e.g. permission denied) the HTTP response must stay generic. Previously the
// raw err.Error() was returned, which included the absolute filesystem path
// of settings.json — useful to an attacker probing the deployment layout.
func TestSaveSettings_WriteFailureDoesNotLeakPath(t *testing.T) {
	s, path := settingsTestServer(t)

	// Make the file unwritable. WriteFile on a 0444 file returns
	// "permission denied" with the full path in the message.
	if err := os.WriteFile(path, []byte("{}"), 0444); err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer os.Chmod(path, 0600)

	body, _ := json.Marshal(map[string]interface{}{"prowlarr_url": "http://x:9696"})
	req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), ctxUsername, "admin"))
	rr := httptest.NewRecorder()
	s.handleSaveSettings(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on write failure, got %d: %s", rr.Code, rr.Body.String())
	}
	if bytes.Contains(rr.Body.Bytes(), []byte(path)) {
		t.Errorf("response leaks settings file path: %s", rr.Body.String())
	}
	if bytes.Contains(rr.Body.Bytes(), []byte("permission denied")) {
		t.Errorf("response leaks underlying OS error: %s", rr.Body.String())
	}
}

// TestGetSettings_MasksSensitiveValues — non-empty sensitive values must come
// back as the sentinel, never as plaintext. Empty values stay empty so the UI
// can distinguish "unset" from "set but hidden".
func TestGetSettings_MasksSensitiveValues(t *testing.T) {
	s, _ := settingsTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rr := httptest.NewRecorder()
	s.handleGetSettings(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rr.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// Prowlarr API key is set in env, must be masked.
	if got := resp["prowlarr_api_key"]; got != maskedValue {
		t.Errorf("prowlarr_api_key should be masked, got %v", got)
	}
	if got := resp["qb_pass"]; got != maskedValue {
		t.Errorf("qb_pass should be masked, got %v", got)
	}
	// Non-sensitive URL is exposed.
	if got := resp["prowlarr_url"]; got != "http://env-prowlarr:9696" {
		t.Errorf("URL should be exposed, got %v", got)
	}
	// Unset sensitive (no env, no file) stays empty — empty is distinguishable
	// from masked so the UI can show a placeholder.
	if got := resp["abs_token"]; got != "" {
		t.Errorf("unset abs_token should be empty string, got %v", got)
	}
}

// TestSaveSettings_NormalizesSchemeLessURLs — regression for issue #92. A URL
// typed without "http://" was persisted verbatim, and every request built from
// it failed with `unsupported protocol scheme ""` (library page stuck on
// "Failed to load library", "abs scan failed" in the logs). The save handler
// now repairs the value, so settings.json and the next GET both show the URL
// the runtime will actually use.
func TestSaveSettings_NormalizesSchemeLessURLs(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{
		"abs_url":      "audiobookshelf:13378",
		"abs_token":    "tok",
		"kavita_url":   "  kavita:5000/  ",
		"komga_url":    "https://komga.example.com",
		"prowlarr_url": "192.168.1.5:9696",
	})

	saved := readSettingsFile(t, path)
	for key, want := range map[string]string{
		"abs_url":      "http://audiobookshelf:13378",
		"kavita_url":   "http://kavita:5000",
		"komga_url":    "https://komga.example.com",
		"prowlarr_url": "http://192.168.1.5:9696",
	} {
		if got := saved[key]; got != want {
			t.Errorf("settings.json %s = %v, want %q", key, got, want)
		}
	}

	// Non-URL values must pass through untouched.
	if got := saved["abs_token"]; got != "tok" {
		t.Errorf("abs_token = %v, want tok", got)
	}
}

// TestSaveSettings_WhitespaceOnlyURLClearsOverride — a field wiped to spaces
// normalizes to "", which must take the same "delete the override" path as an
// empty string so the env value reapplies on restart.
func TestSaveSettings_WhitespaceOnlyURLClearsOverride(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{"prowlarr_url": "http://saved:9696"})
	if got := readSettingsFile(t, path)["prowlarr_url"]; got != "http://saved:9696" {
		t.Fatalf("setup failed: prowlarr_url = %v", got)
	}

	saveSettings(t, s, map[string]interface{}{"prowlarr_url": "   "})
	if _, exists := readSettingsFile(t, path)["prowlarr_url"]; exists {
		t.Error("whitespace-only URL should delete the override, not persist a value")
	}
}

// A bad import_mode must never reach settings.json or the runtime config: an
// unrecognized value falls back to "move" rather than disabling organization.
func TestSaveSettings_NormalizesImportMode(t *testing.T) {
	s, path := settingsTestServer(t)

	saveSettings(t, s, map[string]interface{}{"import_mode": " HardLink "})

	if got := readSettingsFile(t, path)["import_mode"]; got != config.ImportModeHardlink {
		t.Errorf("stored import_mode = %v, want %q", got, config.ImportModeHardlink)
	}
	if s.cfg.ImportMode != config.ImportModeHardlink {
		t.Errorf("runtime ImportMode = %q, want %q", s.cfg.ImportMode, config.ImportModeHardlink)
	}

	// An unrecognized value clears the override rather than picking a mode,
	// which returns the setting to automatic.
	saveSettings(t, s, map[string]interface{}{"import_mode": "hardlnik"})

	if _, present := readSettingsFile(t, path)["import_mode"]; present {
		t.Error("an unrecognized import_mode should clear the override")
	}
	if s.cfg.ImportMode != config.ImportModeAuto {
		t.Errorf("runtime ImportMode = %q, want automatic", s.cfg.ImportMode)
	}
}

// Choosing "Automatic" in the UI posts an empty value: the override must be
// dropped from settings.json AND from the running config, or the two disagree
// until the next restart.
func TestSaveSettings_EmptyImportModeRestoresAutomatic(t *testing.T) {
	s, path := settingsTestServer(t)
	s.cfg.RemoveTorrentAfterImport = false

	saveSettings(t, s, map[string]interface{}{"import_mode": config.ImportModeMove})
	if s.cfg.EffectiveImportMode() != config.ImportModeMove {
		t.Fatalf("setup: effective mode = %q", s.cfg.EffectiveImportMode())
	}

	saveSettings(t, s, map[string]interface{}{"import_mode": ""})

	if _, present := readSettingsFile(t, path)["import_mode"]; present {
		t.Error("empty import_mode should delete the override")
	}
	if s.cfg.ImportMode != config.ImportModeAuto {
		t.Errorf("runtime ImportMode = %q, want automatic", s.cfg.ImportMode)
	}
	if got := s.cfg.EffectiveImportMode(); got != config.ImportModeHardlink {
		t.Errorf("effective mode = %q, want %q now that torrents are kept", got, config.ImportModeHardlink)
	}
}

// The settings UI renders the select from import_mode and the "this is what
// will happen" line from effective_import_mode, so both have to be exposed —
// on Automatic they differ, and that difference is the whole point.
func TestGetSettings_ExposesImportModeAndItsEffect(t *testing.T) {
	s, _ := settingsTestServer(t)
	s.cfg.RemoveTorrentAfterImport = false // keep torrents, nothing else set

	body := getSettings(t, s)
	if got := body["import_mode"]; got != config.ImportModeAuto {
		t.Errorf("import_mode = %v, want automatic", got)
	}
	if got := body["effective_import_mode"]; got != config.ImportModeHardlink {
		t.Errorf("effective_import_mode = %v, want %q", got, config.ImportModeHardlink)
	}

	s.cfg.RemoveTorrentAfterImport = true
	body = getSettings(t, s)
	if got := body["effective_import_mode"]; got != config.ImportModeMove {
		t.Errorf("effective_import_mode = %v, want %q when torrents are removed", got, config.ImportModeMove)
	}
}

func getSettings(t *testing.T, s *Server) map[string]interface{} {
	t.Helper()
	rr := httptest.NewRecorder()
	s.handleGetSettings(rr, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rr.Code)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body
}

func postTestEndpoint(t *testing.T, handler func(http.ResponseWriter, *http.Request), path string, payload interface{}) (int, map[string]interface{}) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req := httptest.NewRequest(http.MethodPost, path, body)
	rr := httptest.NewRecorder()
	handler(rr, req)
	var out map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s (%d): %v — body: %s", path, rr.Code, err, rr.Body.String())
	}
	return rr.Code, out
}

func newMockQBServer(t *testing.T, wantUser, wantPass, version string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			_ = r.ParseForm()
			if r.FormValue("username") != wantUser || r.FormValue("password") != wantPass {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "Fails.")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "test-sid"})
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			if _, err := r.Cookie("SID"); err != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, version)
		case "/api/v2/torrents/info":
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func newMockTransmissionServer(t *testing.T, wantUser, wantPass, version string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantUser != "" || wantPass != "" {
			u, p, ok := r.BasicAuth()
			if !ok || u != wantUser || p != wantPass {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if r.Header.Get("X-Transmission-Session-Id") != "sess-123" {
			w.Header().Set("X-Transmission-Session-Id", "sess-123")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "session-get":
			_, _ = fmt.Fprintf(w, `{"result":"success","arguments":{"version":%q}}`, version)
		case "torrent-get":
			hits.Add(1)
			_, _ = io.WriteString(w, `{"result":"success","arguments":{"torrents":[]}}`)
		default:
			_, _ = io.WriteString(w, `{"result":"success","arguments":{}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func newMockRTorrentServer(t *testing.T, wantUser, wantPass, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantUser != "" || wantPass != "" {
			u, p, ok := r.BasicAuth()
			if !ok || u != wantUser || p != wantPass {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><methodResponse><params><param><value><string>%s</string></value></param></params></methodResponse>`, version)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newMockSABnzbdServer(t *testing.T, wantKey, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != wantKey {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"version":%q}`, version)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSaveSettings_LiveAppliesIntegrationsAndSwitchesTorrentClient(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	cfg := &config.Config{SettingsFile: settingsPath}

	database, err := db.New(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("create test db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	health := search.NewHealthTracker(3, 300)
	prowlarrMain := search.NewProwlarr(cfg, http.DefaultClient, "main")
	searchMgr := search.NewManager(cfg, []search.Searcher{prowlarrMain}, health)

	qb := download.NewQBittorrentClient(cfg)
	trans := download.NewTransmissionClient(cfg)
	rt := download.NewRTorrentClient(cfg)
	sab := download.NewSABnzbdClient(cfg)
	tc := download.SelectTorrentClient(cfg, qb, trans, rt)
	mgr := download.NewManager(cfg, database, tc, sab, nil, nil, nil, health)
	watcher := download.NewWatcher(cfg, database, tc, sab, nil, nil, health)

	s := &Server{
		cfg:          cfg,
		db:           database,
		searchMgr:    searchMgr,
		downloadMgr:  mgr,
		watcher:      watcher,
		qb:           qb,
		transmission: trans,
		rtorrent:     rt,
		sab:          sab,
	}

	if prowlarrMain.Enabled() {
		t.Fatal("prowlarr should start disabled")
	}
	if cfg.ActiveTorrentClient() != "" {
		t.Fatalf("expected no active torrent client initially, got %q", cfg.ActiveTorrentClient())
	}

	// Simulate an initial failed qBittorrent login (sets backoff/error) before
	// configuring the real server, to verify ResetAuth clears it on save.
	cfg.QBUrl = "http://127.0.0.1:1"
	_ = qb.Diagnose()
	cfg.QBUrl = ""

	qbSrv, qbHits := newMockQBServer(t, "admin", "qb-secret", "v4.6.5")
	transSrv, transHits := newMockTransmissionServer(t, "tr-user", "tr-pass", "4.0.6")
	rtSrv := newMockRTorrentServer(t, "rt-user", "rt-pass", "0.9.8")

	// 1. Configure qBittorrent live (scheme-less URL to verify normalization too).
	saveSettings(t, s, map[string]interface{}{
		"qb_url":  strings.TrimPrefix(qbSrv.URL, "http://"),
		"qb_user": "admin",
		"qb_pass": "qb-secret",
	})

	if got := cfg.ActiveTorrentClient(); got != "qbittorrent" {
		t.Fatalf("ActiveTorrentClient = %q, want qbittorrent", got)
	}
	if diag := qb.Diagnose(); diag["success"] != true {
		t.Fatalf("qb.Diagnose after live save failed: %v", diag)
	}
	_ = mgr.GetDownloads()
	if qbHits.Load() == 0 {
		t.Error("download manager did not switch to qBittorrent live")
	}

	// 2. Configure Transmission and explicitly switch torrent_client live.
	saveSettings(t, s, map[string]interface{}{
		"transmission_url":  transSrv.URL,
		"transmission_user": "tr-user",
		"transmission_pass": "tr-pass",
		"torrent_client":    "transmission",
	})
	if got := cfg.ActiveTorrentClient(); got != "transmission" {
		t.Fatalf("ActiveTorrentClient = %q, want transmission", got)
	}
	qbBefore := qbHits.Load()
	_ = mgr.GetDownloads()
	if transHits.Load() == 0 {
		t.Error("download manager did not switch to Transmission live")
	}
	if qbHits.Load() != qbBefore {
		t.Error("download manager still called qBittorrent after switching to Transmission")
	}

	// 3. Configure rTorrent and switch live, then return to automatic ("").
	saveSettings(t, s, map[string]interface{}{
		"rtorrent_url":       rtSrv.URL,
		"rtorrent_user":      "rt-user",
		"rtorrent_pass":      "rt-pass",
		"rtorrent_directory": "/downloads",
		"torrent_client":     "rtorrent",
	})
	if got := cfg.ActiveTorrentClient(); got != "rtorrent" {
		t.Fatalf("ActiveTorrentClient = %q, want rtorrent", got)
	}

	saveSettings(t, s, map[string]interface{}{"torrent_client": ""})
	if _, present := readSettingsFile(t, settingsPath)["torrent_client"]; present {
		t.Error("empty torrent_client should delete override from settings.json")
	}
	if got := cfg.ActiveTorrentClient(); got != "qbittorrent" {
		t.Fatalf("ActiveTorrentClient after auto = %q, want qbittorrent", got)
	}

	// 4. Configure remaining integrations live without restart.
	saveSettings(t, s, map[string]interface{}{
		"prowlarr_url":            "prowlarr:9696",
		"prowlarr_api_key":        "pk-123",
		"sabnzbd_url":             "sabnzbd:8080",
		"sabnzbd_api_key":         "sab-key",
		"sabnzbd_category":        "books",
		"abs_url":                 "abs:13378",
		"abs_token":               "abs-tok",
		"kavita_url":              "kavita:5000",
		"kavita_api_key":          "kav-key",
		"kavita_ebook_library_id": "2",
		"komga_url":               "komga:25600",
		"komga_user":              "ku",
		"komga_pass":              "kp",
		"calibre_url":             "calibre:8083",
		"calibre_library_path":    "/calibre",
	})

	if !prowlarrMain.Enabled() {
		t.Error("prowlarr searcher should be enabled immediately after live save")
	}
	if !cfg.HasSABnzbd() || !cfg.HasAudiobookshelf() || !cfg.HasKavita() || !cfg.HasKomga() || !cfg.HasCalibre() {
		t.Errorf("expected all integrations enabled live: sab=%v abs=%v kavita=%v komga=%v calibre=%v",
			cfg.HasSABnzbd(), cfg.HasAudiobookshelf(), cfg.HasKavita(), cfg.HasKomga(), cfg.HasCalibre())
	}

	// 5. Clearing qb_url disables qBittorrent live and falls back to Transmission.
	saveSettings(t, s, map[string]interface{}{"qb_url": ""})
	if cfg.HasQBittorrent() {
		t.Error("expected qBittorrent disabled after clearing qb_url")
	}
	if got := cfg.ActiveTorrentClient(); got != "transmission" {
		t.Errorf("ActiveTorrentClient after clearing qb_url = %q, want transmission", got)
	}
}

func TestTestEndpoints_UseUnsavedFormPayload(t *testing.T) {
	s, _ := settingsTestServer(t)
	// Point saved config to dead/different values to prove handlers test the
	// incoming form payload instead of saved config.
	s.cfg.QBUrl = "http://127.0.0.1:1"
	s.cfg.QBUser = "old"
	s.cfg.QBPass = "saved-qb-pass"
	s.cfg.TransmissionURL = "http://127.0.0.1:1"
	s.cfg.RTorrentURL = "http://127.0.0.1:1"
	s.cfg.SABnzbdURL = "http://127.0.0.1:1"
	s.cfg.ProwlarrURL = "http://127.0.0.1:1"
	s.cfg.ProwlarrAPIKey = "saved-prowlarr-key"
	s.cfg.ABSURL = "http://127.0.0.1:1"
	s.cfg.ABSToken = "saved-abs-token"
	s.cfg.KavitaURL = "http://127.0.0.1:1"
	s.cfg.KavitaUser = "kav-user"
	s.cfg.KavitaPass = "saved-kav-pass"
	s.cfg.KavitaAPIKey = "saved-kav-key"

	t.Run("qbittorrent unsaved + scheme-less URL + masked password fallback", func(t *testing.T) {
		srv, _ := newMockQBServer(t, "form-user", "saved-qb-pass", "v5.0.1")
		code, resp := postTestEndpoint(t, s.handleTestQBittorrent, "/api/test/qbittorrent", map[string]string{
			"qb_url":  strings.TrimPrefix(srv.URL, "http://"),
			"qb_user": "form-user",
			"qb_pass": maskedValue,
		})
		if code != http.StatusOK || resp["success"] != true || resp["version"] != "v5.0.1" {
			t.Fatalf("got (%d, %v), want success=true version=v5.0.1", code, resp)
		}
		// Ensure saved config was NOT mutated by test.
		if u, _, _ := s.cfg.QBConfig(); u != "http://127.0.0.1:1" {
			t.Errorf("test mutated saved QBUrl to %q", u)
		}
	})

	t.Run("transmission unsaved payload", func(t *testing.T) {
		srv, _ := newMockTransmissionServer(t, "tuser", "tpass", "4.0.5")
		code, resp := postTestEndpoint(t, s.handleTestTransmission, "/api/test/transmission", map[string]string{
			"transmission_url":  srv.URL,
			"transmission_user": "tuser",
			"transmission_pass": "tpass",
		})
		if code != http.StatusOK || resp["success"] != true || resp["version"] != "4.0.5" {
			t.Fatalf("got (%d, %v), want success=true version=4.0.5", code, resp)
		}
	})

	t.Run("rtorrent unsaved payload", func(t *testing.T) {
		srv := newMockRTorrentServer(t, "ruser", "rpass", "0.9.8")
		code, resp := postTestEndpoint(t, s.handleTestRTorrent, "/api/test/rtorrent", map[string]string{
			"rtorrent_url":  srv.URL,
			"rtorrent_user": "ruser",
			"rtorrent_pass": "rpass",
		})
		if code != http.StatusOK || resp["success"] != true || resp["version"] != "0.9.8" {
			t.Fatalf("got (%d, %v), want success=true version=0.9.8", code, resp)
		}
	})

	t.Run("sabnzbd unsaved payload", func(t *testing.T) {
		srv := newMockSABnzbdServer(t, "form-sab-key", "4.3.2")
		code, resp := postTestEndpoint(t, s.handleTestSABnzbd, "/api/test/sabnzbd", map[string]string{
			"sabnzbd_url":     srv.URL,
			"sabnzbd_api_key": "form-sab-key",
		})
		if code != http.StatusOK || resp["success"] != true || resp["version"] != "4.3.2" {
			t.Fatalf("got (%d, %v), want success=true version=4.3.2", code, resp)
		}
	})

	t.Run("prowlarr unsaved payload and HTTP error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/health" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("X-Api-Key") != "saved-prowlarr-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		code, resp := postTestEndpoint(t, s.handleTestProwlarr, "/api/test/prowlarr", map[string]string{
			"prowlarr_url":     srv.URL,
			"prowlarr_api_key": maskedValue,
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("masked prowlarr test got (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestProwlarr, "/api/test/prowlarr", map[string]string{
			"prowlarr_url":     srv.URL,
			"prowlarr_api_key": "wrong-key",
		})
		if code != http.StatusOK || resp["success"] != false || resp["error"] != "HTTP 401" {
			t.Fatalf("bad key prowlarr test got (%d, %v), want success=false error='HTTP 401'", code, resp)
		}
	})

	t.Run("audiobookshelf unsaved payload and HTTP error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer saved-abs-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		code, resp := postTestEndpoint(t, s.handleTestAudiobookshelf, "/api/test/audiobookshelf", map[string]string{
			"abs_url":   srv.URL,
			"abs_token": maskedValue,
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("abs test got (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAudiobookshelf, "/api/test/audiobookshelf", map[string]string{
			"abs_url":   srv.URL,
			"abs_token": "bad-tok",
		})
		if code != http.StatusOK || resp["success"] != false || resp["error"] != "HTTP 401" {
			t.Fatalf("bad abs token got (%d, %v), want success=false error='HTTP 401'", code, resp)
		}
	})

	t.Run("kavita clearing api key tests username+password", func(t *testing.T) {
		k := newKavitaAuthStub(t, "x-api-key", "other-key")
		code, resp := postTestEndpoint(t, s.handleTestKavita, "/api/test/kavita", map[string]string{
			"kavita_url":     k.URL,
			"kavita_user":    "kav-user",
			"kavita_pass":    maskedValue,
			"kavita_api_key": "",
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("kavita password fallback got (%d, %v), want success=true", code, resp)
		}
		k.mu.Lock()
		logins := k.logins
		k.mu.Unlock()
		if logins != 1 {
			t.Errorf("expected 1 password login when kavita_api_key explicitly cleared, got %d", logins)
		}
	})
}

func TestTestEndpoints_RejectMetadataSSRFAndBadJSON(t *testing.T) {
	s, _ := settingsTestServer(t)
	metaURL := "http://169.254.169.254/latest/meta-data"

	cases := []struct {
		name    string
		path    string
		handler func(http.ResponseWriter, *http.Request)
		payload map[string]string
	}{
		{"qbittorrent", "/api/test/qbittorrent", s.handleTestQBittorrent, map[string]string{"qb_url": metaURL}},
		{"transmission", "/api/test/transmission", s.handleTestTransmission, map[string]string{"transmission_url": metaURL}},
		{"rtorrent", "/api/test/rtorrent", s.handleTestRTorrent, map[string]string{"rtorrent_url": metaURL}},
		{"sabnzbd", "/api/test/sabnzbd", s.handleTestSABnzbd, map[string]string{"sabnzbd_url": metaURL, "sabnzbd_api_key": "k"}},
		{"prowlarr", "/api/test/prowlarr", s.handleTestProwlarr, map[string]string{"prowlarr_url": metaURL, "prowlarr_api_key": "k"}},
		{"audiobookshelf", "/api/test/audiobookshelf", s.handleTestAudiobookshelf, map[string]string{"abs_url": metaURL, "abs_token": "t"}},
		{"kavita", "/api/test/kavita", s.handleTestKavita, map[string]string{"kavita_url": metaURL, "kavita_api_key": "k"}},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/ssrf", func(t *testing.T) {
			code, resp := postTestEndpoint(t, tc.handler, tc.path, tc.payload)
			if code != http.StatusBadRequest || resp["success"] != false {
				t.Errorf("%s SSRF: got (%d, %v), want 400 success=false", tc.name, code, resp)
			}
		})
		t.Run(tc.name+"/bad-json", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{bad"))
			rr := httptest.NewRecorder()
			tc.handler(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Errorf("%s bad json: got %d, want 400", tc.name, rr.Code)
			}
		})
	}
}

func TestSaveSettings_ConcurrentReadWriteRace(t *testing.T) {
	s, _ := settingsTestServer(t)
	s.qb = download.NewQBittorrentClient(s.cfg)
	s.transmission = download.NewTransmissionClient(s.cfg)
	s.rtorrent = download.NewRTorrentClient(s.cfg)
	s.sab = download.NewSABnzbdClient(s.cfg)
	health := search.NewHealthTracker(3, 300)
	s.downloadMgr = download.NewManager(s.cfg, s.db, s.qb, s.sab, nil, nil, nil, health)
	s.watcher = download.NewWatcher(s.cfg, s.db, s.qb, s.sab, nil, nil, health)

	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			client := "qbittorrent"
			if i%2 == 1 {
				client = "transmission"
			}
			saveSettings(t, s, map[string]interface{}{
				"qb_url":           fmt.Sprintf("http://qb-%d:8080", i),
				"transmission_url": fmt.Sprintf("http://tr-%d:9091", i),
				"prowlarr_url":     fmt.Sprintf("http://pr-%d:9696", i),
				"torrent_client":   client,
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			saveSettings(t, s, map[string]interface{}{
				"kavita_url":     fmt.Sprintf("http://kavita-%d:5000", i),
				"kavita_api_key": "k-key",
				"abs_url":        fmt.Sprintf("http://abs-%d:13378", i),
				"abs_token":      "a-tok",
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			body := fmt.Sprintf(`{"enabled":%v,"interval_hours":%d}`, i%2 == 0, 1+(i%12))
			req := httptest.NewRequest(http.MethodPut, "/api/scheduler/config", strings.NewReader(body))
			rr := httptest.NewRecorder()
			s.handleSchedulerConfig(rr, req)
			if rr.Code != http.StatusOK {
				t.Errorf("PUT /api/scheduler/config status = %d: %s", rr.Code, rr.Body.String())
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_ = getSettings(t, s)
			rr := httptest.NewRecorder()
			s.handleConfig(rr, httptest.NewRequest(http.MethodGet, "/api/config", nil))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_, _, _ = s.cfg.QBConfig()
			_, _, _ = s.cfg.TransmissionConfig()
			_, _ = s.cfg.ProwlarrConfig()
			_ = s.cfg.ActiveTorrentClient()
			_ = s.cfg.EffectiveImportMode()
			_ = s.imgSrcDirective()
			_ = s.kavitaPublicURL()
			_ = s.absPublicURL()
		}
	}()
	wg.Wait()

	// All concurrent writers' disjoint keys must survive in settings.json.
	final := readSettingsFile(t, s.cfg.SettingsFile)
	if final["qb_url"] == nil || final["kavita_url"] == nil || final["scheduler_interval_hours"] == nil {
		t.Fatalf("concurrent saves lost keys in settings.json: %v", final)
	}
}

func TestTestEndpoints_RejectRedirectToMetadataSSRF(t *testing.T) {
	s, _ := settingsTestServer(t)

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirectSrv.Close()

	cases := []struct {
		name    string
		path    string
		handler func(http.ResponseWriter, *http.Request)
		payload map[string]string
	}{
		{"prowlarr", "/api/test/prowlarr", s.handleTestProwlarr, map[string]string{"prowlarr_url": redirectSrv.URL, "prowlarr_api_key": "k"}},
		{"qbittorrent", "/api/test/qbittorrent", s.handleTestQBittorrent, map[string]string{"qb_url": redirectSrv.URL, "qb_user": "u", "qb_pass": "p"}},
		{"transmission", "/api/test/transmission", s.handleTestTransmission, map[string]string{"transmission_url": redirectSrv.URL}},
		{"rtorrent", "/api/test/rtorrent", s.handleTestRTorrent, map[string]string{"rtorrent_url": redirectSrv.URL}},
		{"sabnzbd", "/api/test/sabnzbd", s.handleTestSABnzbd, map[string]string{"sabnzbd_url": redirectSrv.URL, "sabnzbd_api_key": "k"}},
		{"audiobookshelf", "/api/test/audiobookshelf", s.handleTestAudiobookshelf, map[string]string{"abs_url": redirectSrv.URL, "abs_token": "t"}},
		{"kavita", "/api/test/kavita", s.handleTestKavita, map[string]string{"kavita_url": redirectSrv.URL, "kavita_api_key": "k"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, resp := postTestEndpoint(t, tc.handler, tc.path, tc.payload)
			if code != http.StatusOK || resp["success"] != false {
				t.Fatalf("%s redirect SSRF: got (%d, %v), want 200 success=false", tc.name, code, resp)
			}
		})
	}
}

func TestTestEndpoints_EmptyBodyFallsBackToSavedConfig(t *testing.T) {
	s, _ := settingsTestServer(t)

	prowlarrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "saved-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer prowlarrSrv.Close()

	s.cfg.ProwlarrURL = prowlarrSrv.URL
	s.cfg.ProwlarrAPIKey = "saved-key"

	req := httptest.NewRequest(http.MethodPost, "/api/test/prowlarr", nil)
	rr := httptest.NewRecorder()
	s.handleTestProwlarr(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("empty body status = %d, want 200", rr.Code)
	}
	var resp map[string]interface{}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["success"] != true {
		t.Fatalf("empty body fallback failed: %v", resp)
	}
}

func TestSaveSettings_PreservesCorruptSettingsFile(t *testing.T) {
	s, path := settingsTestServer(t)
	corrupt := "{ not valid json"
	if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(`{"prowlarr_url":"http://prowlarr:9696"}`))
	rr := httptest.NewRecorder()
	s.handleSaveSettings(rr, req)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on corrupt settings.json, got %d (%s)", rr.Code, rr.Body.String())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file after failed save: %v", err)
	}
	if string(raw) != corrupt {
		t.Fatalf("corrupt settings.json was overwritten: got %q", string(raw))
	}
}

func TestSaveSettings_ResetsTrippedCircuitBreaker(t *testing.T) {
	s, _ := settingsTestServer(t)
	health := search.NewHealthTracker(1, 300)
	prowlarr := search.NewProwlarr(s.cfg, http.DefaultClient, "main")
	s.searchMgr = search.NewManager(s.cfg, []search.Searcher{prowlarr}, health)

	health.RecordFailure("prowlarr", "connection refused", "search")
	if health.CanSearch("prowlarr") {
		t.Fatal("expected prowlarr circuit breaker to be tripped")
	}

	saveSettings(t, s, map[string]interface{}{
		"prowlarr_url":     "http://prowlarr:9696",
		"prowlarr_api_key": "new-key",
	})
	if !health.CanSearch("prowlarr") {
		t.Fatal("expected live Prowlarr settings update to reset tripped circuit breaker")
	}
}

func TestSaveSettings_DeletesLegacyAnnasSecretKeyAlias(t *testing.T) {
	s, path := settingsTestServer(t)
	if err := os.WriteFile(path, []byte(`{"annas_secret_key":"legacy-secret"}`), 0600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}

	saveSettings(t, s, map[string]interface{}{"annas_archive_secret_key": ""})
	saved := readSettingsFile(t, path)
	if _, exists := saved["annas_secret_key"]; exists {
		t.Fatalf("legacy annas_secret_key was not removed when clearing annas_archive_secret_key: %v", saved)
	}
}

func TestGetSettings_CanonicalizesTorrentClientAlias(t *testing.T) {
	s, path := settingsTestServer(t)
	if err := os.WriteFile(path, []byte(`{"torrent_client":"qbit"}`), 0600); err != nil {
		t.Fatalf("write settings file: %v", err)
	}

	got := getSettings(t, s)
	if got["torrent_client"] != "qbittorrent" {
		t.Errorf("GET /api/settings torrent_client = %v, want qbittorrent", got["torrent_client"])
	}
}

func TestSaveSettings_LiveAppliesSearchSourcesAndQBPaths(t *testing.T) {
	s, path := settingsTestServer(t)
	health := search.NewHealthTracker(1, 300)
	annas := search.NewAnnasArchive(s.cfg, http.DefaultClient)
	flibusta := search.NewFlibusta(s.cfg, http.DefaultClient)
	btMain := search.NewBookTracker(s.cfg, http.DefaultClient, "main")
	btAudio := search.NewBookTracker(s.cfg, http.DefaultClient, "audiobook")
	zl := search.NewZLibrary(s.cfg, http.DefaultClient)
	tpb := search.NewThePirateBay(s.cfg, http.DefaultClient, "main")
	s.searchMgr = search.NewManager(s.cfg, []search.Searcher{annas, flibusta, btMain, btAudio, zl, tpb}, health)

	s.cfg.AnnasArchiveDomain = "annas-archive.gl"
	s.cfg.EbookDir = "/env/ebooks"
	s.cfg.QBSavePath = "/env/downloads"
	s.cfg.QBCategory = "env-books"
	if !annas.Enabled() {
		t.Fatal("expected Anna's Archive enabled by default")
	}

	// Trip circuit breakers to prove POST /api/settings resets them.
	health.RecordFailure("booktracker", "timeout", "search")
	health.RecordFailure("flibusta", "timeout", "search")
	health.RecordFailure("zlibrary", "timeout", "search")

	saveSettings(t, s, map[string]interface{}{
		"annas_archive_enabled":  false,
		"flibusta_enabled":       true,
		"flibusta_url":           "https://flibusta.example/opds/",
		"booktracker_enabled":    true,
		"booktracker_url":        "booktracker.org",
		"booktracker_user":       "btuser",
		"booktracker_pass":       "btpass",
		"zlibrary_enabled":       true,
		"zlibrary_url":           "https://zlib.example/",
		"zlibrary_email":         "u@example.com",
		"zlibrary_password":      "zlpass",
		"tpb_enabled":            true,
		"webnovel_enabled":       true,
		"mangadex_enabled":       false,
		"file_org_enabled":       false,
		"ebook_dir":              "/books/ru-ebooks",
		"audiobook_dir":          "/books/ru-audiobooks",
		"manga_dir":              "/books/ru-manga",
		"incoming_dir":           "/data/ru-incoming",
		"audiobook_incoming_dir": "/data/ru-ab-incoming",
		"qb_category":            "books-pilot",
		"qb_save_path":           "/data/downloads/books-pilot",
		"qb_audiobook_category":  "audiobooks-pilot",
		"qb_audiobook_save_path": "/data/downloads/audiobooks-pilot",
	})

	if annas.Enabled() {
		t.Errorf("expected Anna's Archive disabled live")
	}
	if !flibusta.Enabled() {
		t.Errorf("expected Flibusta enabled live")
	}
	if _, fu := s.cfg.FlibustaConfig(); fu != "https://flibusta.example" {
		t.Errorf("FlibustaURL = %q, want https://flibusta.example", fu)
	}
	if _, btu, _, _ := s.cfg.BookTrackerConfig(); btu != "https://booktracker.org" {
		t.Errorf("BookTrackerURL = %q, want https://booktracker.org", btu)
	}
	if !btMain.Enabled() || !btAudio.Enabled() {
		t.Errorf("expected BookTracker main and audiobook enabled live")
	}
	if !zl.Enabled() {
		t.Errorf("expected Z-Library enabled live")
	}
	if !tpb.Enabled() {
		t.Errorf("expected ThePirateBay enabled live")
	}
	if !health.CanSearch("booktracker") || !health.CanSearch("flibusta") || !health.CanSearch("zlibrary") {
		t.Errorf("expected live settings save to reset tripped circuit breakers")
	}

	qbSave, qbCat, abSave, abCat, _, _ := s.cfg.QBPaths()
	if qbSave != "/data/downloads/books-pilot" || qbCat != "books-pilot" ||
		abSave != "/data/downloads/audiobooks-pilot" || abCat != "audiobooks-pilot" {
		t.Errorf("QBPaths() = (%q, %q, %q, %q)", qbSave, qbCat, abSave, abCat)
	}
	ebDir, abDir, mgDir := s.cfg.LibraryDirs()
	if ebDir != "/books/ru-ebooks" || abDir != "/books/ru-audiobooks" || mgDir != "/books/ru-manga" {
		t.Errorf("LibraryDirs() = (%q, %q, %q)", ebDir, abDir, mgDir)
	}
	if inc, _ := s.cfg.IncomingDirs(); inc != "/data/ru-incoming" {
		t.Errorf("IncomingDir = %q, want /data/ru-incoming", inc)
	}

	got := getSettings(t, s)
	if got["booktracker_pass"] != maskedValue {
		t.Errorf("expected masked booktracker_pass, got %v", got["booktracker_pass"])
	}
	if got["zlibrary_password"] != maskedValue {
		t.Errorf("expected masked zlibrary_password, got %v", got["zlibrary_password"])
	}
	if got["annas_archive_enabled"] != false {
		t.Errorf("GET annas_archive_enabled = %v, want false", got["annas_archive_enabled"])
	}
	if got["flibusta_url"] != "https://flibusta.example" {
		t.Errorf("GET flibusta_url = %v, want https://flibusta.example", got["flibusta_url"])
	}
	if got["qb_category"] != "books-pilot" || got["audiobook_incoming_dir"] != "/data/ru-ab-incoming" {
		t.Errorf("GET qb_category/audiobook_incoming_dir = %v / %v", got["qb_category"], got["audiobook_incoming_dir"])
	}
	if got["file_org_enabled"] != false || got["webnovel_enabled"] != true || got["mangadex_enabled"] != false {
		t.Errorf("GET bool flags = file_org:%v webnovel:%v mangadex:%v", got["file_org_enabled"], got["webnovel_enabled"], got["mangadex_enabled"])
	}

	// Verify /api/config reflects live source flags.
	cfgReq := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	cfgRR := httptest.NewRecorder()
	s.handleConfig(cfgRR, cfgReq)
	var cfgResp map[string]interface{}
	if err := json.NewDecoder(cfgRR.Body).Decode(&cfgResp); err != nil {
		t.Fatalf("decode /api/config: %v", err)
	}
	if cfgResp["annas_archive_enabled"] != false || cfgResp["flibusta_enabled"] != true ||
		cfgResp["booktracker_enabled"] != true || cfgResp["zlibrary_enabled"] != true || cfgResp["tpb_enabled"] != true {
		t.Errorf("/api/config flags mismatch: %v", cfgResp)
	}

	// Verify /api/sources reflects live source enablement.
	srcReq := httptest.NewRequest(http.MethodGet, "/api/sources", nil)
	srcRR := httptest.NewRecorder()
	s.handleSources(srcRR, srcReq)
	var srcResp []map[string]interface{}
	if err := json.NewDecoder(srcRR.Body).Decode(&srcResp); err != nil {
		t.Fatalf("decode /api/sources: %v", err)
	}
	srcEnabled := map[string]bool{}
	for _, entry := range srcResp {
		if name, ok := entry["name"].(string); ok {
			srcEnabled[name], _ = entry["enabled"].(bool)
		}
	}
	if srcEnabled["annas"] || !srcEnabled["flibusta"] || !srcEnabled["booktracker"] || !srcEnabled["zlibrary"] || !srcEnabled["tpb"] {
		t.Errorf("/api/sources enabled map mismatch: %v", srcEnabled)
	}

	// Clearing fields reverts them to the env baseline captured before overrides.
	saveSettings(t, s, map[string]interface{}{
		"ebook_dir":    "",
		"qb_save_path": "",
		"qb_category":  "",
	})
	if eb, _, _ := s.cfg.LibraryDirs(); eb != "/env/ebooks" {
		t.Errorf("cleared ebook_dir = %q, want env baseline /env/ebooks", eb)
	}
	if qbs, qbc, _, _, _, _ := s.cfg.QBPaths(); qbs != "/env/downloads" || qbc != "env-books" {
		t.Errorf("cleared QBPaths = (%q, %q), want (/env/downloads, env-books)", qbs, qbc)
	}

	saved := readSettingsFile(t, path)
	if saved["flibusta_url"] != "https://flibusta.example" {
		t.Errorf("settings.json flibusta_url = %v, want https://flibusta.example", saved["flibusta_url"])
	}
}

func TestTestEndpoints_SearchSources(t *testing.T) {
	s, _ := settingsTestServer(t)

	t.Run("flibusta valid OPDS and trailing /opds normalized", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/opds/search" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"></feed>`))
		}))
		defer srv.Close()

		code, resp := postTestEndpoint(t, s.handleTestFlibusta, "/api/test/flibusta", map[string]string{
			"flibusta_url": srv.URL + "/opds/",
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("flibusta valid test = (%d, %v), want success=true", code, resp)
		}

		// Empty body falls back to saved Flibusta URL.
		s.cfg.FlibustaURL = srv.URL
		req := httptest.NewRequest(http.MethodPost, "/api/test/flibusta", nil)
		rr := httptest.NewRecorder()
		s.handleTestFlibusta(rr, req)
		var emptyResp map[string]interface{}
		_ = json.NewDecoder(rr.Body).Decode(&emptyResp)
		if rr.Code != http.StatusOK || emptyResp["success"] != true {
			t.Fatalf("flibusta empty body fallback = (%d, %v), want success=true", rr.Code, emptyResp)
		}
	})

	t.Run("flibusta rejects non-OPDS HTML", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><body>Blocked by ISP</body></html>`))
		}))
		defer srv.Close()

		code, resp := postTestEndpoint(t, s.handleTestFlibusta, "/api/test/flibusta", map[string]string{
			"flibusta_url": srv.URL,
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("flibusta HTML test = (%d, %v), want success=false", code, resp)
		}
	})

	t.Run("booktracker login with unsaved and masked password", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			if r.FormValue("login_username") == "reader" && r.FormValue("login_password") == "savedpass" {
				http.SetCookie(w, &http.Cookie{Name: "bb_data", Value: "session123", Path: "/"})
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		s.cfg.BookTrackerPass = "savedpass"
		code, resp := postTestEndpoint(t, s.handleTestBookTracker, "/api/test/booktracker", map[string]string{
			"booktracker_url":  srv.URL,
			"booktracker_user": "reader",
			"booktracker_pass": maskedValue,
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("booktracker valid test = (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestBookTracker, "/api/test/booktracker", map[string]string{
			"booktracker_url":  srv.URL,
			"booktracker_user": "reader",
			"booktracker_pass": "wrong",
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("booktracker bad creds = (%d, %v), want success=false", code, resp)
		}

		// Masked password must NOT be reused when testing a different host.
		s.cfg.BookTrackerURL = srv.URL
		otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request sent to different host with masked password")
			w.WriteHeader(http.StatusOK)
		}))
		defer otherSrv.Close()
		code, resp = postTestEndpoint(t, s.handleTestBookTracker, "/api/test/booktracker", map[string]string{
			"booktracker_url":  otherSrv.URL,
			"booktracker_user": "reader",
			"booktracker_pass": maskedValue,
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("booktracker cross-host masked secret = (%d, %v), want success=false", code, resp)
		}
		s.cfg.BookTrackerURL = ""

		// HTTP 303 See Other with auth cookie should also be accepted.
		seeOtherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "bb_data", Value: "session303", Path: "/"})
			http.Redirect(w, r, "/index.php", http.StatusSeeOther)
		}))
		defer seeOtherSrv.Close()
		code, resp = postTestEndpoint(t, s.handleTestBookTracker, "/api/test/booktracker", map[string]string{
			"booktracker_url":  seeOtherSrv.URL,
			"booktracker_user": "reader",
			"booktracker_pass": "pass",
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("booktracker 303 login test = (%d, %v), want success=true", code, resp)
		}
	})

	t.Run("booktracker and zlibrary do not replay POST credentials across 307 redirects", func(t *testing.T) {
		var leaked bool
		sinkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leaked = true
			w.WriteHeader(http.StatusOK)
		}))
		defer sinkSrv.Close()

		redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, sinkSrv.URL+"/steal", http.StatusTemporaryRedirect)
		}))
		defer redirSrv.Close()

		code, resp := postTestEndpoint(t, s.handleTestBookTracker, "/api/test/booktracker", map[string]string{
			"booktracker_url":  redirSrv.URL,
			"booktracker_user": "u",
			"booktracker_pass": "p",
		})
		if code != http.StatusOK || resp["success"] != false || leaked {
			t.Fatalf("booktracker 307 redirect: code=%d resp=%v leaked=%v", code, resp, leaked)
		}

		code, resp = postTestEndpoint(t, s.handleTestZLibrary, "/api/test/zlibrary", map[string]string{
			"zlibrary_url":      redirSrv.URL,
			"zlibrary_email":    "u@example.com",
			"zlibrary_password": "p",
		})
		if code != http.StatusOK || resp["success"] != false || leaked {
			t.Fatalf("zlibrary 307 redirect: code=%d resp=%v leaked=%v", code, resp, leaked)
		}
	})

	t.Run("zlibrary login success and HTTP 517 bot wall", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			if r.FormValue("email") == "bot@example.com" {
				w.WriteHeader(517)
				return
			}
			if r.FormValue("email") == "ok@example.com" && r.FormValue("password") == "secret" {
				_, _ = w.Write([]byte(`{"errors":[],"response":{"user_id":42,"user_key":"abc"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"errors":["Invalid login"]}`))
		}))
		defer srv.Close()

		code, resp := postTestEndpoint(t, s.handleTestZLibrary, "/api/test/zlibrary", map[string]string{
			"zlibrary_url":      srv.URL,
			"zlibrary_email":    "ok@example.com",
			"zlibrary_password": "secret",
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("zlibrary valid test = (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestZLibrary, "/api/test/zlibrary", map[string]string{
			"zlibrary_url":      srv.URL,
			"zlibrary_email":    "bot@example.com",
			"zlibrary_password": "secret",
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("zlibrary 517 test = (%d, %v), want success=false", code, resp)
		}

		// Empty URL falls back to Sources.ZLibraryDefault.
		prevSources := s.cfg.Sources
		s.cfg.Sources = &sources.Registry{ZLibraryDefault: srv.URL}
		defer func() { s.cfg.Sources = prevSources }()
		code, resp = postTestEndpoint(t, s.handleTestZLibrary, "/api/test/zlibrary", map[string]string{
			"zlibrary_url":      "",
			"zlibrary_email":    "ok@example.com",
			"zlibrary_password": "secret",
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("zlibrary default URL fallback = (%d, %v), want success=true", code, resp)
		}
	})

	t.Run("annas archive reachability, DDoS-Guard, non-Anna 200, and 500 detection", func(t *testing.T) {
		prevScheme := annasTestScheme
		annasTestScheme = "http"
		defer func() { annasTestScheme = prevScheme }()

		okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><body><a href="/md5/abc">Book</a></body></html>`))
		}))
		defer okSrv.Close()

		ddosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><title>DDoS-Guard</title></html>`))
		}))
		defer ddosSrv.Close()

		ispSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><head><script src="https://parking.example/forsale.min.js?d=annas-archive.li"></script></head><body>Domain for sale</body></html>`))
		}))
		defer ispSrv.Close()

		ispBlockMentionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><title>Blocked</title><body>Access to Anna's Archive is restricted by your ISP.</body></html>`))
		}))
		defer ispBlockMentionSrv.Close()

		escapedEmptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><title>Search - Anna&#39;s Archive</title><body><form action="/search"><input name="q"/></form></body></html>`))
		}))
		defer escapedEmptySrv.Close()

		largeHeadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><head>` + strings.Repeat("<!-- pad -->", 7000) + `</head><body><a href="/md5/abc">Book</a></body></html>`))
		}))
		defer largeHeadSrv.Close()

		errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer errSrv.Close()

		code, resp := postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(okSrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("annas ok test = (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(escapedEmptySrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("annas escaped-entity search page = (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(largeHeadSrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != true {
			t.Fatalf("annas large head (>64KiB) = (%d, %v), want success=true", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(ddosSrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("annas ddos-guard test = (%d, %v), want success=false", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(ispSrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("annas non-Anna 200 test = (%d, %v), want success=false", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(ispBlockMentionSrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("annas ISP block mentioning brand = (%d, %v), want success=false", code, resp)
		}

		code, resp = postTestEndpoint(t, s.handleTestAnnas, "/api/test/annas", map[string]string{
			"annas_archive_domain": strings.TrimPrefix(errSrv.URL, "http://"),
		})
		if code != http.StatusOK || resp["success"] != false {
			t.Fatalf("annas 500 test = (%d, %v), want success=false", code, resp)
		}
	})

	t.Run("new source test endpoints block cloud metadata SSRF", func(t *testing.T) {
		metaURL := "http://169.254.169.254/latest/meta-data/"
		cases := []struct {
			name    string
			path    string
			handler func(http.ResponseWriter, *http.Request)
			payload map[string]string
		}{
			{"flibusta", "/api/test/flibusta", s.handleTestFlibusta, map[string]string{"flibusta_url": metaURL}},
			{"booktracker", "/api/test/booktracker", s.handleTestBookTracker, map[string]string{"booktracker_url": metaURL, "booktracker_user": "u", "booktracker_pass": "p"}},
			{"zlibrary", "/api/test/zlibrary", s.handleTestZLibrary, map[string]string{"zlibrary_url": metaURL, "zlibrary_email": "e", "zlibrary_password": "p"}},
			{"annas", "/api/test/annas", s.handleTestAnnas, map[string]string{"annas_archive_domain": "169.254.169.254"}},
		}
		for _, tc := range cases {
			code, resp := postTestEndpoint(t, tc.handler, tc.path, tc.payload)
			if code != http.StatusBadRequest || resp["success"] != false {
				t.Fatalf("%s SSRF: got (%d, %v), want 400 success=false", tc.name, code, resp)
			}
		}
	})
}
