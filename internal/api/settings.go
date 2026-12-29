package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/download"
	"github.com/JeremiahM37/librarr/internal/netutil"
	"github.com/JeremiahM37/librarr/internal/search"
	"github.com/JeremiahM37/librarr/internal/sources"
)

const maskedValue = "--------"

// annasTestScheme is the scheme used by handleTestAnnas (always https in
// production; overridden to http in unit tests using httptest.NewServer).
var annasTestScheme = "https"

// sensitiveKeys are settings keys that should be masked in GET responses.
var sensitiveKeys = map[string]bool{
	"prowlarr_api_key":         true,
	"torznab_api_key":          true,
	"qb_pass":                  true,
	"abs_token":                true,
	"kavita_pass":              true,
	"kavita_api_key":           true,
	"api_key":                  true,
	"auth_password":            true,
	"oidc_client_secret":       true,
	"komga_pass":               true,
	"sabnzbd_api_key":          true,
	"transmission_pass":        true,
	"rtorrent_pass":            true,
	"deluge_password":          true,
	"zlibrary_password":        true,
	"booktracker_pass":         true,
	"annas_archive_secret_key": true,
	"annas_secret_key":         true,
}

var wantedIntBounds = map[string]struct{ min, max int }{
	"scheduler_interval_hours":     {1, 24 * 365},
	"scheduler_min_score":          {0, 100},
	"scheduler_item_delay_seconds": {0, 3600},
	"author_check_interval_days":   {1, 3650},
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	s.settingsMu.Lock()
	settings, err := s.loadSettingsLocked()
	s.settingsMu.Unlock()
	if err != nil {
		slog.Warn("failed to load settings file, falling back to runtime config", "path", s.cfg.SettingsFile, "error", err)
		settings = make(map[string]interface{})
	}

	foreignLangFilter := false
	if s.searchMgr != nil {
		foreignLangFilter = s.searchMgr.ForeignLangFilterEnabled()
	}

	// Inject current config values as defaults so the UI can render fields
	// even when nothing has been saved to settings.json yet.
	s.cfg.RLock()
	effectiveImportMode := config.ResolveEffectiveImportMode(s.cfg.ImportMode, s.cfg.RemoveTorrentAfterImport)
	defaults := map[string]interface{}{
		"file_org_enabled":            s.cfg.FileOrgEnabled,
		"annas_archive_enabled":       !s.cfg.AnnasArchiveDisabled,
		"annas_archive_domain":        s.cfg.AnnasArchiveDomain,
		"annas_archive_secret_key":    s.cfg.AnnasArchiveSecretKey,
		"ebook_dir":                   s.cfg.EbookDir,
		"audiobook_dir":               s.cfg.AudiobookDir,
		"manga_dir":                   s.cfg.MangaDir,
		"incoming_dir":                s.cfg.IncomingDir,
		"audiobook_incoming_dir":      s.cfg.AudiobookIncomingDir,
		"rate_limit_enabled":          s.cfg.RateLimitEnabled,
		"metrics_enabled":             s.cfg.MetricsEnabled,
		"webnovel_enabled":            s.cfg.WebNovelEnabled,
		"mangadex_enabled":            s.cfg.MangaDexEnabled,
		"tpb_enabled":                 s.cfg.TPBEnabled,
		"max_retries":                 s.cfg.MaxRetries,
		"foreign_lang_filter":         foreignLangFilter,
		"flibusta_enabled":            s.cfg.FlibustaEnabled,
		"flibusta_url":                s.cfg.FlibustaURL,
		"zlibrary_enabled":            s.cfg.ZLibraryEnabled,
		"zlibrary_url":                s.cfg.ZLibraryURL,
		"zlibrary_email":              s.cfg.ZLibraryEmail,
		"zlibrary_password":           s.cfg.ZLibraryPassword,
		"booktracker_enabled":         s.cfg.BookTrackerEnabled,
		"booktracker_url":             s.cfg.BookTrackerURL,
		"booktracker_user":            s.cfg.BookTrackerUser,
		"booktracker_pass":            s.cfg.BookTrackerPass,
		"remove_torrent_after_import": s.cfg.RemoveTorrentAfterImport,
		"import_mode":                 config.NormalizeImportMode(s.cfg.ImportMode),
		"effective_import_mode":       effectiveImportMode,

		// Wanted list / quality upgrades / author monitoring.
		"scheduler_enabled":            s.cfg.SchedulerEnabled,
		"scheduler_interval_hours":     s.cfg.SchedulerIntervalHours,
		"scheduler_auto_download":      s.cfg.SchedulerAutoDownload,
		"scheduler_min_score":          s.cfg.SchedulerMinScore,
		"scheduler_item_delay_seconds": s.cfg.SchedulerItemDelaySeconds,
		"auto_upgrade_enabled":         s.cfg.AutoUpgradeEnabled,
		"upgrade_keep_old_files":       s.cfg.UpgradeKeepOldFiles,
		"author_monitor_enabled":       s.cfg.AuthorMonitorEnabled,
		"author_check_interval_days":   s.cfg.AuthorCheckIntervalDays,
		"author_monitor_auto_add":      s.cfg.AuthorMonitorAutoAdd,

		// Integration URLs and credentials (sensitive ones are masked below).
		"qb_url":                  s.cfg.QBUrl,
		"qb_user":                 s.cfg.QBUser,
		"qb_pass":                 s.cfg.QBPass,
		"qb_save_path":            s.cfg.QBSavePath,
		"qb_category":             s.cfg.QBCategory,
		"qb_audiobook_save_path":  s.cfg.QBAudiobookSavePath,
		"qb_audiobook_category":   s.cfg.QBAudiobookCategory,
		"qb_manga_save_path":      s.cfg.QBMangaSavePath,
		"qb_manga_category":       s.cfg.QBMangaCategory,
		"transmission_url":        s.cfg.TransmissionURL,
		"transmission_user":       s.cfg.TransmissionUser,
		"transmission_pass":       s.cfg.TransmissionPass,
		"rtorrent_url":            s.cfg.RTorrentURL,
		"rtorrent_user":           s.cfg.RTorrentUser,
		"rtorrent_pass":           s.cfg.RTorrentPass,
		"rtorrent_directory":      s.cfg.RTorrentDirectory,
		"torrent_client":          config.NormalizeTorrentClient(s.cfg.TorrentClient),
		"prowlarr_url":            s.cfg.ProwlarrURL,
		"prowlarr_api_key":        s.cfg.ProwlarrAPIKey,
		"sabnzbd_url":             s.cfg.SABnzbdURL,
		"sabnzbd_api_key":         s.cfg.SABnzbdAPIKey,
		"sabnzbd_category":        s.cfg.SABnzbdCategory,
		"abs_url":                 s.cfg.ABSURL,
		"abs_token":               s.cfg.ABSToken,
		"kavita_url":              s.cfg.KavitaURL,
		"kavita_user":             s.cfg.KavitaUser,
		"kavita_pass":             s.cfg.KavitaPass,
		"kavita_api_key":          s.cfg.KavitaAPIKey,
		"kavita_ebook_library_id": s.cfg.KavitaEbookLibraryID,
		"kavita_manga_library_id": s.cfg.KavitaMangaLibraryID,
		"komga_url":               s.cfg.KomgaURL,
		"komga_user":              s.cfg.KomgaUser,
		"komga_pass":              s.cfg.KomgaPass,
		"calibre_url":             s.cfg.CalibreURL,
		"calibre_library_path":    s.cfg.CalibreLibraryPath,
	}
	s.cfg.RUnlock()

	// Merge defaults under settings (settings override).
	for k, v := range defaults {
		if _, exists := settings[k]; !exists {
			settings[k] = v
		}
	}

	// Ensure select-box enum fields are canonical even if settings.json was
	// hand-edited with an alias (e.g. "qbit").
	if v, ok := settings["torrent_client"].(string); ok {
		settings["torrent_client"] = config.NormalizeTorrentClient(v)
	}
	if v, ok := settings["import_mode"].(string); ok {
		settings["import_mode"] = config.NormalizeImportMode(v)
	}

	// Mask sensitive values.
	for k := range sensitiveKeys {
		if v, ok := settings[k]; ok {
			if str, isStr := v.(string); isStr && str != "" {
				settings[k] = maskedValue
			}
		}
	}

	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var data map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "No data provided",
		})
		return
	}
	if value, ok := data["annas_archive_domain"].(string); ok && value != "" {
		data["annas_archive_domain"] = sources.NormalizeDomain(value)
	}
	if value, ok := data["import_mode"].(string); ok {
		// Normalizing to "" for an unrecognized value makes the empty-string
		// rule below delete the override, which is the automatic mode.
		data["import_mode"] = config.NormalizeImportMode(value)
	}
	if value, ok := data["torrent_client"].(string); ok {
		// Normalizing to "" for an unrecognized value deletes the override,
		// returning to auto-detect.
		data["torrent_client"] = config.NormalizeTorrentClient(value)
	}
	normalizeSettingURLs(data)

	// Drop out-of-range numeric wanted settings before persisting so
	// settings.json never diverges from the validated live runtime values.
	for k, bounds := range wantedIntBounds {
		if v, exists := data[k]; exists {
			n, ok := v.(float64)
			if !ok || int(n) < bounds.min || int(n) > bounds.max {
				delete(data, k)
			}
		}
	}

	// Don't save masked values (user didn't change them).
	for k := range sensitiveKeys {
		if v, ok := data[k]; ok {
			if str, isStr := v.(string); isStr && str == maskedValue {
				delete(data, k)
			}
		}
	}

	// Serialize settings.json read-merge-write and live Config application so
	// concurrent saves cannot lose updates or apply out of order.
	s.settingsMu.Lock()

	// Load existing settings and merge. Abort on read/parse error rather than
	// overwriting an unreadable or hand-edited settings.json with partial data.
	existing, err := s.loadSettingsLocked()
	if err != nil {
		s.settingsMu.Unlock()
		slog.Error("settings load failed before save", "path", s.cfg.SettingsFile, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
			"success": false, "error": "Failed to save settings",
		})
		return
	}
	for k, v := range data {
		if k == "annas_archive_secret_key" {
			delete(existing, "annas_secret_key")
		}
		// Clearing a string field deletes the override, so the env value (or
		// default) reapplies immediately and on next startup.
		if str, isStr := v.(string); isStr && str == "" {
			delete(existing, k)
			continue
		}
		existing[k] = v
	}

	// Write to file. Server-side errors get logged with full context; the
	// HTTP response stays generic so we don't leak the on-disk file path or
	// underlying filesystem error to the browser.
	jsonBytes, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		s.settingsMu.Unlock()
		slog.Error("settings marshal failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
			"success": false, "error": "Failed to save settings",
		})
		return
	}

	if err := os.WriteFile(s.cfg.SettingsFile, jsonBytes, 0600); err != nil {
		s.settingsMu.Unlock()
		slog.Error("settings write failed", "path", s.cfg.SettingsFile, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
			"success": false, "error": "Failed to save settings",
		})
		return
	}

	// Apply runtime-updatable settings immediately.
	if v, ok := data["foreign_lang_filter"]; ok {
		if b, ok := v.(bool); ok && s.searchMgr != nil {
			s.searchMgr.SetForeignLangFilter(b)
			slog.Info("foreign language filter updated", "enabled", b)
		}
	}

	var importModeChanged bool
	var newImportMode string
	var flibustaToggled bool
	var zlibraryToggled bool
	var booktrackerToggled bool
	var annasToggled bool
	var tpbToggled bool
	var webnovelToggled bool
	var mangadexToggled bool
	s.cfg.Lock()
	if v, ok := data["remove_torrent_after_import"]; ok {
		if b, ok := v.(bool); ok {
			s.cfg.RemoveTorrentAfterImport = b
			slog.Info("remove torrent after import updated", "enabled", b)
		}
	}
	// An empty value is the automatic mode, so it is applied like any other —
	// the merge above has already dropped the override from settings.json.
	if v, ok := data["import_mode"].(string); ok {
		newImportMode = config.NormalizeImportMode(v)
		s.cfg.ImportMode = newImportMode
		importModeChanged = true
	}
	if b, ok := data["file_org_enabled"].(bool); ok {
		s.cfg.FileOrgEnabled = b
	}
	if b, ok := data["webnovel_enabled"].(bool); ok {
		s.cfg.WebNovelEnabled = b
		webnovelToggled = true
	}
	if b, ok := data["mangadex_enabled"].(bool); ok {
		s.cfg.MangaDexEnabled = b
		mangadexToggled = true
	}
	if b, ok := data["flibusta_enabled"].(bool); ok {
		s.cfg.FlibustaEnabled = b
		flibustaToggled = true
	}
	if b, ok := data["zlibrary_enabled"].(bool); ok {
		s.cfg.ZLibraryEnabled = b
		zlibraryToggled = true
	}
	if b, ok := data["booktracker_enabled"].(bool); ok {
		s.cfg.BookTrackerEnabled = b
		booktrackerToggled = true
	}
	if b, ok := data["annas_archive_enabled"].(bool); ok {
		s.cfg.AnnasArchiveDisabled = !b
		annasToggled = true
	}
	if b, ok := data["tpb_enabled"].(bool); ok {
		s.cfg.TPBEnabled = b
		tpbToggled = true
	}
	s.applyWantedSettingsLocked(data)
	// Live-apply all string settings atomically under the same write lock so
	// concurrent searches never observe an updated enabled flag with stale URLs/creds.
	applied := s.cfg.ApplyRuntimeStringSettingsLocked(data)
	s.cfg.Unlock()
	if flibustaToggled {
		applied["flibusta_enabled"] = true
	}
	if zlibraryToggled {
		applied["zlibrary_enabled"] = true
	}
	if booktrackerToggled {
		applied["booktracker_enabled"] = true
	}
	if annasToggled {
		applied["annas_archive_enabled"] = true
	}
	if tpbToggled {
		applied["tpb_enabled"] = true
	}
	if webnovelToggled {
		applied["webnovel_enabled"] = true
	}
	if mangadexToggled {
		applied["mangadex_enabled"] = true
	}
	s.applyRuntimeIntegrationSideEffects(applied)
	s.settingsMu.Unlock()

	if importModeChanged {
		slog.Info("import mode updated", "mode", newImportMode,
			"effective", s.cfg.EffectiveImportMode())
	}

	username, _ := r.Context().Value(ctxUsername).(string)
	s.db.LogActivity(username, "settings_changed", "settings", "Settings updated")

	writeJSON(w, http.StatusOK, map[string]interface{}{"success": true})
}

func hasAnyAppliedKey(applied map[string]bool, keys ...string) bool {
	for _, k := range keys {
		if applied[k] {
			return true
		}
	}
	return false
}

// applyRuntimeIntegrationSideEffects resets cached client sessions/auth state,
// clears tripped search circuit breakers, and switches the active torrent
// client when relevant settings change live.
func (s *Server) applyRuntimeIntegrationSideEffects(applied map[string]bool) {
	if len(applied) == 0 {
		return
	}

	qbChanged := hasAnyAppliedKey(applied, "qb_url", "qb_user", "qb_pass")
	transChanged := hasAnyAppliedKey(applied, "transmission_url", "transmission_user", "transmission_pass")
	rtChanged := hasAnyAppliedKey(applied, "rtorrent_url", "rtorrent_user", "rtorrent_pass", "rtorrent_directory")
	torrentSelectorChanged := applied["torrent_client"]

	if qbChanged && s.qb != nil {
		s.qb.ResetAuth()
		slog.Info("qBittorrent settings updated live")
	}
	if transChanged && s.transmission != nil {
		s.transmission.ResetSession()
		slog.Info("Transmission settings updated live")
	}
	if rtChanged {
		slog.Info("rTorrent settings updated live")
	}

	if qbChanged || transChanged || rtChanged || torrentSelectorChanged {
		tc := download.SelectTorrentClient(s.cfg, s.qb, s.transmission, s.rtorrent)
		if s.downloadMgr != nil {
			s.downloadMgr.SetTorrentClient(tc)
		}
		if s.watcher != nil {
			s.watcher.SetTorrentClient(tc)
		}
		active := ""
		if tc != nil {
			active = tc.Name()
		}
		slog.Info("active torrent client refreshed", "client", active)
	}

	if hasAnyAppliedKey(applied, "prowlarr_url", "prowlarr_api_key") {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("prowlarr", "prowlarr_audiobooks", "prowlarr_manga")
		}
		slog.Info("Prowlarr settings updated live", "enabled", s.cfg.HasProwlarr())
	}
	if hasAnyAppliedKey(applied, "annas_archive_enabled", "annas_archive_domain", "annas_archive_secret_key") {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("annas", "annas_manga")
		}
	}
	if hasAnyAppliedKey(applied, "flibusta_url", "flibusta_enabled") {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("flibusta")
		}
	}
	if hasAnyAppliedKey(applied, "booktracker_enabled", "booktracker_url", "booktracker_user", "booktracker_pass") {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("booktracker", "booktracker_audiobook")
		}
		slog.Info("BookTracker settings updated live", "enabled", s.cfg.HasBookTracker())
	}
	if hasAnyAppliedKey(applied, "zlibrary_enabled", "zlibrary_url", "zlibrary_email", "zlibrary_password") {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("zlibrary")
		}
		slog.Info("Z-Library settings updated live", "enabled", s.cfg.HasZLibrary())
	}
	if applied["tpb_enabled"] {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("tpb", "tpb_audiobook")
		}
	}
	if applied["webnovel_enabled"] {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("webnovel")
		}
	}
	if applied["mangadex_enabled"] {
		if s.searchMgr != nil {
			s.searchMgr.ResetSources("mangadex")
		}
	}
	if hasAnyAppliedKey(applied, "sabnzbd_url", "sabnzbd_api_key", "sabnzbd_category") {
		slog.Info("SABnzbd settings updated live", "enabled", s.cfg.HasSABnzbd())
	}
	if hasAnyAppliedKey(applied, "abs_url", "abs_token", "abs_library_id", "abs_ebook_library_id",
		"kavita_url", "kavita_user", "kavita_pass", "kavita_api_key", "kavita_ebook_library_id", "kavita_manga_library_id") {
		if s.linkSync != nil {
			s.linkSync.Kick()
		}
	}
	if applied["annas_archive_secret_key"] {
		slog.Info("annas archive secret key updated")
	}
}

// applyWantedSettingsLocked pushes scheduler / upgrade / author-monitor keys
// from a settings payload into the live config. Caller must hold s.cfg.Lock().
func (s *Server) applyWantedSettingsLocked(data map[string]interface{}) {
	boolKeys := map[string]*bool{
		"scheduler_enabled":       &s.cfg.SchedulerEnabled,
		"scheduler_auto_download": &s.cfg.SchedulerAutoDownload,
		"auto_upgrade_enabled":    &s.cfg.AutoUpgradeEnabled,
		"upgrade_keep_old_files":  &s.cfg.UpgradeKeepOldFiles,
		"author_monitor_enabled":  &s.cfg.AuthorMonitorEnabled,
		"author_monitor_auto_add": &s.cfg.AuthorMonitorAutoAdd,
	}
	for k, ptr := range boolKeys {
		if v, ok := data[k].(bool); ok {
			*ptr = v
		}
	}
	intKeys := map[string]*int{
		"scheduler_interval_hours":     &s.cfg.SchedulerIntervalHours,
		"scheduler_min_score":          &s.cfg.SchedulerMinScore,
		"scheduler_item_delay_seconds": &s.cfg.SchedulerItemDelaySeconds,
		"author_check_interval_days":   &s.cfg.AuthorCheckIntervalDays,
	}
	for k, ptr := range intKeys {
		bounds := wantedIntBounds[k]
		if v, ok := data[k].(float64); ok {
			n := int(v)
			if n >= bounds.min && n <= bounds.max {
				*ptr = n
			}
		}
	}
}

// persistSettingsLocked merges values into settings.json. Caller must hold s.settingsMu.
func (s *Server) persistSettingsLocked(values map[string]interface{}) error {
	existing, err := s.loadSettingsLocked()
	if err != nil {
		return err
	}
	for k, v := range values {
		existing[k] = v
	}
	jsonBytes, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.cfg.SettingsFile, jsonBytes, 0600)
}

// normalizeSettingURLs repairs service base URLs in an incoming settings
// payload — mainly by adding the "http://" a user leaves off when they type
// "audiobookshelf:13378" into the Integrations form. Without a scheme every
// request built from that value dies with `unsupported protocol scheme ""`
// (issue #92). Normalizing on write means settings.json, the UI and the
// runtime config all agree; config.Load repairs the env layer separately.
func normalizeSettingURLs(data map[string]interface{}) {
	for _, key := range config.BaseURLSettingKeys {
		v, ok := data[key]
		if !ok {
			continue
		}
		str, isStr := v.(string)
		if !isStr {
			continue
		}
		data[key] = config.NormalizeSettingURL(key, str)
	}
}

// loadSettingsLocked reads settings.json. Caller must hold s.settingsMu.
// Missing or empty files return an empty map without error; unreadable or
// malformed JSON files return an error so saves do not overwrite them.
func (s *Server) loadSettingsLocked() (map[string]interface{}, error) {
	settings := make(map[string]interface{})
	if s.cfg.SettingsFile == "" {
		return settings, nil
	}
	data, err := os.ReadFile(s.cfg.SettingsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return settings, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return settings, nil
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, err
	}
	return settings, nil
}

// validateTestURL checks integration test URLs (admin-only). Homelab services
// on LAN IPs and localhost are allowed; cloud metadata endpoints are not.
func validateTestURL(rawURL string) error {
	return netutil.ValidateIntegrationURL(rawURL)
}

// newTestHTTPClient returns an HTTP client for /api/test/* handlers with
// dial-time metadata SSRF blocking and safe redirect handling.
func newTestHTTPClient() *http.Client {
	return netutil.NewIntegrationHTTPClient(10 * time.Second)
}

// decodeOptionalTestPayload parses an optional JSON object body on POST
// /api/test/* requests. An absent or empty body returns an empty map so
// callers can test the currently saved configuration without a payload.
func decodeOptionalTestPayload(r *http.Request) (map[string]string, error) {
	out := make(map[string]string)
	if r == nil || r.Body == nil {
		return out, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, nil
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	for k, v := range parsed {
		if str, ok := v.(string); ok {
			out[k] = str
		}
	}
	return out, nil
}

// resolveTestField picks the first matching key from payload, falling back to
// saved when the key was not sent or (for sensitive fields) holds the UI mask
// sentinel. Explicit empty strings are honored so users can test clearing a
// password or API key before saving.
func resolveTestField(payload map[string]string, saved string, sensitive bool, keys ...string) string {
	for _, k := range keys {
		if v, ok := payload[k]; ok {
			if sensitive && v == maskedValue {
				return saved
			}
			return v
		}
	}
	return saved
}

// handleTestProwlarr tests the Prowlarr API connection using form overrides
// when provided, falling back to the live configuration.
func (s *Server) handleTestProwlarr(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedKey := s.cfg.ProwlarrConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "prowlarr_url", "url"))
	apiKey := resolveTestField(payload, savedKey, true, "prowlarr_api_key", "api_key")

	if testURL == "" || apiKey == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Prowlarr URL and API key required",
		})
		return
	}

	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	client := newTestHTTPClient()
	req, err := http.NewRequest("GET", testURL+"/api/v1/health", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid URL",
		})
		return
	}
	req.Header.Set("X-Api-Key", apiKey)

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	resp.Body.Close()

	res := map[string]interface{}{
		"success": resp.StatusCode == 200,
		"status":  resp.StatusCode,
	}
	if resp.StatusCode != 200 {
		res["error"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleTestQBittorrent tests qBittorrent login with a fresh client using form
// overrides when provided, avoiding cached sessions or login backoff.
func (s *Server) handleTestQBittorrent(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedUser, savedPass := s.cfg.QBConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "qb_url", "url"))
	user := resolveTestField(payload, savedUser, false, "qb_user", "username", "user")
	pass := resolveTestField(payload, savedPass, true, "qb_pass", "password", "pass")

	if testURL == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "qBittorrent not configured",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	tmpClient := download.NewQBittorrentClient(&config.Config{
		QBUrl:  testURL,
		QBUser: user,
		QBPass: pass,
	})
	writeJSON(w, http.StatusOK, tmpClient.Diagnose())
}

// handleTestTransmission tests the Transmission RPC connection using form
// overrides when provided.
func (s *Server) handleTestTransmission(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedUser, savedPass := s.cfg.TransmissionConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "transmission_url", "url"))
	user := resolveTestField(payload, savedUser, false, "transmission_user", "username", "user")
	pass := resolveTestField(payload, savedPass, true, "transmission_pass", "password", "pass")

	if testURL == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Transmission not configured",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	tmpClient := download.NewTransmissionClient(&config.Config{
		TransmissionURL:  testURL,
		TransmissionUser: user,
		TransmissionPass: pass,
	})
	writeJSON(w, http.StatusOK, tmpClient.Diagnose())
}

// handleTestRTorrent tests the rTorrent XML-RPC connection using form
// overrides when provided.
func (s *Server) handleTestRTorrent(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedUser, savedPass, savedDir := s.cfg.RTorrentConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "rtorrent_url", "url"))
	user := resolveTestField(payload, savedUser, false, "rtorrent_user", "username", "user")
	pass := resolveTestField(payload, savedPass, true, "rtorrent_pass", "password", "pass")
	dir := resolveTestField(payload, savedDir, false, "rtorrent_directory", "directory")

	if testURL == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "rTorrent not configured",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	tmpClient := download.NewRTorrentClient(&config.Config{
		RTorrentURL:       testURL,
		RTorrentUser:      user,
		RTorrentPass:      pass,
		RTorrentDirectory: dir,
	})
	writeJSON(w, http.StatusOK, tmpClient.Diagnose())
}

// handleTestAudiobookshelf tests the Audiobookshelf API using form overrides
// when provided.
func (s *Server) handleTestAudiobookshelf(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedToken, _, _, _ := s.cfg.ABSConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "abs_url", "url"))
	token := resolveTestField(payload, savedToken, true, "abs_token", "token")

	if testURL == "" || token == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Audiobookshelf not configured",
		})
		return
	}

	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	client := newTestHTTPClient()
	req, err := http.NewRequest("GET", testURL+"/api/libraries", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid URL",
		})
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	resp.Body.Close()

	res := map[string]interface{}{
		"success": resp.StatusCode == 200,
		"status":  resp.StatusCode,
	}
	if resp.StatusCode != 200 {
		res["error"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	writeJSON(w, http.StatusOK, res)
}

// kavitaTestRequest builds the request that proves the provided credentials
// work: an authenticated read for an auth key, or a login for a password.
func kavitaTestRequest(baseURL, apiKey, user, pass string) (*http.Request, error) {
	if apiKey != "" {
		req, err := http.NewRequest(http.MethodGet, baseURL+"/api/Library/libraries", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-api-key", apiKey)
		return req, nil
	}

	payload, _ := json.Marshal(map[string]string{
		"username": user,
		"password": pass,
	})
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/Account/login", strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// handleTestKavita tests Kavita credentials using form overrides when provided.
func (s *Server) handleTestKavita(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedUser, savedPass, savedAPIKey, _, _, _ := s.cfg.KavitaConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "kavita_url", "url"))
	user := resolveTestField(payload, savedUser, false, "kavita_user", "username", "user")
	pass := resolveTestField(payload, savedPass, true, "kavita_pass", "password", "pass")
	apiKey := resolveTestField(payload, savedAPIKey, true, "kavita_api_key", "api_key")

	if testURL == "" || (apiKey == "" && (user == "" || pass == "")) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Kavita not configured",
		})
		return
	}

	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	req, err := kavitaTestRequest(testURL, apiKey, user, pass)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}

	client := newTestHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	resp.Body.Close()

	res := map[string]interface{}{
		"success": resp.StatusCode == 200,
		"status":  resp.StatusCode,
	}
	if resp.StatusCode != 200 {
		res["error"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	writeJSON(w, http.StatusOK, res)
}

// handleTestSABnzbd tests SABnzbd API connection using form overrides when provided.
func (s *Server) handleTestSABnzbd(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedURL, savedKey, savedCat := s.cfg.SABnzbdConfig()
	testURL := config.NormalizeBaseURL(resolveTestField(payload, savedURL, false, "sabnzbd_url", "url"))
	apiKey := resolveTestField(payload, savedKey, true, "sabnzbd_api_key", "api_key")
	category := resolveTestField(payload, savedCat, false, "sabnzbd_category", "category")

	if testURL == "" || apiKey == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "SABnzbd not configured",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	tmpClient := download.NewSABnzbdClient(&config.Config{
		SABnzbdURL:      testURL,
		SABnzbdAPIKey:   apiKey,
		SABnzbdCategory: category,
	})
	writeJSON(w, http.StatusOK, tmpClient.Diagnose())
}

// resolveTestSecretField resolves a sensitive credential field while refusing
// to substitute a saved server-side secret ("--------") if the test request
// targets a different host/port or downgrades https -> http from the saved URL.
func resolveTestSecretField(payload map[string]string, savedSecret, testURL, savedURL string, keys ...string) (string, bool) {
	for _, k := range keys {
		if v, ok := payload[k]; ok {
			if v == maskedValue {
				if !canReuseSavedSecret(testURL, savedURL) {
					return "", false
				}
				return savedSecret, true
			}
			return v, true
		}
	}
	if !canReuseSavedSecret(testURL, savedURL) {
		return "", false
	}
	return savedSecret, true
}

func canReuseSavedSecret(testURL, savedURL string) bool {
	if strings.TrimSpace(savedURL) == "" {
		return true
	}
	uTest, err1 := url.Parse(testURL)
	uSaved, err2 := url.Parse(savedURL)
	if err1 != nil || err2 != nil {
		return false
	}
	if !strings.EqualFold(uTest.Host, uSaved.Host) {
		return false
	}
	if strings.EqualFold(uSaved.Scheme, "https") && !strings.EqualFold(uTest.Scheme, "https") {
		return false
	}
	return true
}

// handleTestFlibusta tests a Flibusta OPDS mirror using form overrides when
// provided, verifying both HTTP reachability and an OPDS XML feed response.
func (s *Server) handleTestFlibusta(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	_, savedURL := s.cfg.FlibustaConfig()
	testURL := config.NormalizeFlibustaBaseURL(resolveTestField(payload, savedURL, false, "flibusta_url", "url"))
	if testURL == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Flibusta URL is required",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	client := newTestHTTPClient()
	req, err := http.NewRequestWithContext(r.Context(), "GET", testURL+"/opds/search?searchType=books&searchTerm=test", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid URL",
		})
		return
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "status": resp.StatusCode,
			"error": fmt.Sprintf("HTTP %d", resp.StatusCode),
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Failed to read response",
		})
		return
	}
	lower := strings.ToLower(string(body))
	if !strings.Contains(lower, "<feed") {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Response is not a valid OPDS feed",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"status":  resp.StatusCode,
	})
}

// handleTestBookTracker tests BookTracker login using form overrides when
// provided and verifies that an authenticated session cookie is returned.
func (s *Server) handleTestBookTracker(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	_, savedURL, savedUser, savedPass := s.cfg.BookTrackerConfig()
	testURL := config.NormalizeExternalBaseURL(resolveTestField(payload, savedURL, false, "booktracker_url", "url"))
	user := resolveTestField(payload, savedUser, false, "booktracker_user", "username", "user")
	pass, ok := resolveTestSecretField(payload, savedPass, testURL, savedURL, "booktracker_pass", "password", "pass")
	if !ok {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Re-enter password when testing a different BookTracker URL",
		})
		return
	}

	if testURL == "" || user == "" || pass == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "BookTracker URL, username, and password are required",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
			"success": false, "error": "Failed to initialize HTTP client",
		})
		return
	}
	// Do not follow redirects on credential POSTs: http.Client stores Set-Cookie
	// into jar before invoking CheckRedirect, so ErrUseLastResponse preserves
	// 302 login cookies while preventing 307/308 cross-origin credential replay
	// or https->http downgrades.
	client := newTestHTTPClient()
	client.Jar = jar
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}

	form := url.Values{
		"login_username": {user},
		"login_password": {pass},
		"autologin":      {"1"},
		"login":          {"1"},
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", testURL+"/login.php", strings.NewReader(form.Encode()))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid URL",
		})
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", s.cfg.UserAgent)

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "status": resp.StatusCode,
			"error": fmt.Sprintf("HTTP %d", resp.StatusCode),
		})
		return
	}

	parsedURL, _ := url.Parse(testURL)
	hasSession := search.HasBookTrackerSessionCookie(jar.Cookies(parsedURL))
	if !hasSession && resp.Request != nil && resp.Request.URL != nil {
		hasSession = search.HasBookTrackerSessionCookie(jar.Cookies(resp.Request.URL))
	}
	if !hasSession {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Login failed: invalid credentials or no session cookie",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"status":  resp.StatusCode,
	})
}

// handleTestZLibrary tests Z-Library authentication using form overrides when
// provided, falling back to the registry default URL when URL is empty.
func (s *Server) handleTestZLibrary(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	_, savedURL, savedEmail, savedPass := s.cfg.ZLibraryConfig()
	effectiveSavedURL := savedURL
	if effectiveSavedURL == "" && s.cfg.Sources != nil {
		effectiveSavedURL = config.NormalizeExternalBaseURL(s.cfg.Sources.ZLibraryDefault)
	}
	testURL := config.NormalizeExternalBaseURL(resolveTestField(payload, savedURL, false, "zlibrary_url", "url"))
	if testURL == "" && s.cfg.Sources != nil {
		testURL = config.NormalizeExternalBaseURL(s.cfg.Sources.ZLibraryDefault)
	}
	email := resolveTestField(payload, savedEmail, false, "zlibrary_email", "email")
	pass, ok := resolveTestSecretField(payload, savedPass, testURL, effectiveSavedURL, "zlibrary_password", "password")
	if !ok {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Re-enter password when testing a different Z-Library URL",
		})
		return
	}

	if testURL == "" || email == "" || pass == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Z-Library URL, email, and password are required",
		})
		return
	}
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	// Never follow redirects on credential POSTs so 307/308 or https->http
	// redirects cannot replay Z-Library credentials to another origin.
	client := newTestHTTPClient()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	form := url.Values{}
	form.Set("isModal", "true")
	form.Set("email", email)
	form.Set("password", pass)
	form.Set("site_mode", "books")
	form.Set("action", "login")
	form.Set("redirectUrl", testURL+"/")
	form.Set("gg_json_mode", "1")

	req, err := http.NewRequestWithContext(r.Context(), "POST", testURL+"/rpc.php", strings.NewReader(form.Encode()))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid URL",
		})
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "status": resp.StatusCode,
			"error": fmt.Sprintf("HTTP %d", resp.StatusCode),
		})
		return
	}

	var loginResp struct {
		Errors   []string `json:"errors"`
		Response struct {
			UserID  int    `json:"user_id"`
			UserKey string `json:"user_key"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&loginResp); err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Unexpected response from Z-Library",
		})
		return
	}
	if len(loginResp.Errors) > 0 || loginResp.Response.UserID == 0 || loginResp.Response.UserKey == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid Z-Library credentials",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"status":  resp.StatusCode,
	})
}

// handleTestAnnas tests reachability of an Anna's Archive domain using form
// overrides when provided, falling back to the registry default when empty,
// and detects common anti-bot challenge walls or non-Anna pages.
func (s *Server) handleTestAnnas(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeOptionalTestPayload(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": "Invalid JSON",
		})
		return
	}

	savedDomain, _ := s.cfg.AnnasConfig()
	domain := sources.NormalizeDomain(resolveTestField(payload, savedDomain, false, "annas_archive_domain", "domain"))
	if domain == "" && s.cfg.Sources != nil {
		domain = sources.NormalizeDomain(s.cfg.Sources.Annas.Domain)
	}
	if domain == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Anna's Archive domain is required",
		})
		return
	}

	testURL := annasTestScheme + "://" + domain + "/search?q=test"
	if err := validateTestURL(testURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"success": false, "error": err.Error(),
		})
		return
	}

	client := newTestHTTPClient()
	req, err := http.NewRequestWithContext(r.Context(), "GET", testURL, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Invalid domain",
		})
		return
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Connection failed",
		})
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "error": "Failed to read response",
		})
		return
	}
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "ddos-guard") ||
		strings.Contains(lower, "cf-challenge") ||
		strings.Contains(lower, "just a moment") ||
		strings.Contains(lower, "hcaptcha") {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "status": resp.StatusCode,
			"error": "Blocked by anti-bot challenge (DDoS-Guard/Cloudflare)",
		})
		return
	}

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "status": resp.StatusCode,
			"error": fmt.Sprintf("HTTP %d", resp.StatusCode),
		})
		return
	}

	unescaped := html.UnescapeString(lower)
	hasBrand := strings.Contains(unescaped, "anna's archive") ||
		strings.Contains(unescaped, "anna’s archive")
	hasSearchStructure := strings.Contains(lower, `action="/search"`) ||
		strings.Contains(lower, "js-aarecord") ||
		strings.Contains(lower, `name="q"`)
	if !strings.Contains(lower, "/md5/") && !(hasBrand && hasSearchStructure) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"success": false, "status": resp.StatusCode,
			"error": "Response does not look like an Anna's Archive page",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"status":  resp.StatusCode,
	})
}
