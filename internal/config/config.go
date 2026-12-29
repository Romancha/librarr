// Package config loads, validates, and persists librarr's server
// configuration and runtime settings.
package config

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/JeremiahM37/librarr/internal/sources"
)

// Config holds all application configuration loaded from environment variables.
type Config struct {
	// Server
	Port   int
	DBPath string

	// TrustedProxies lists CIDRs/IPs of reverse proxies whose forwarded
	// headers (X-Forwarded-Proto) may be trusted. Empty = trust none.
	TrustedProxies []string

	// qBittorrent
	QBUrl               string
	QBUser              string
	QBPass              string
	QBSavePath          string
	QBCategory          string
	QBAudiobookSavePath string
	QBAudiobookCategory string
	QBMangaSavePath     string
	QBMangaCategory     string

	// Prowlarr
	ProwlarrURL    string
	ProwlarrAPIKey string

	// File Organization
	FileOrgEnabled       bool
	EbookDir             string
	AudiobookDir         string
	MangaDir             string
	IncomingDir          string
	AudiobookIncomingDir string
	MangaIncomingDir     string

	// Torznab
	TorznabAPIKey string

	// Anna's Archive
	AnnasArchiveDomain    string
	AnnasArchiveSecretKey string // AA account secret key for /dyn/api/fast_download.json
	// AnnasArchiveDisabled is inverted so zero-value Config structs in tests
	// keep Anna's Archive enabled whenever AnnasArchiveDomain is set.
	AnnasArchiveDisabled bool

	// Sources is the runtime indexer-endpoint registry. Drivers read URLs,
	// mirrors, and per-site config from here instead of from hardcoded
	// constants. Always non-nil after Load() returns.
	Sources *sources.Registry

	// Circuit Breaker
	CircuitBreakerThreshold int
	CircuitBreakerTimeout   int // seconds

	// Download Settings
	MaxRetries          int
	RetryBackoffSeconds int

	// Search Filtering
	MinTorrentSizeBytes int64
	MaxTorrentSizeBytes int64

	// Library Import Targets
	CalibreLibraryPath     string
	CalibreURL             string
	KavitaURL              string
	KavitaUser             string
	KavitaPass             string
	KavitaAPIKey           string
	KavitaLibraryPath      string
	KavitaMangaLibraryPath string
	KavitaEbookLibraryID   string
	KavitaMangaLibraryID   string
	ABSURL                 string
	ABSToken               string
	ABSLibraryID           string
	ABSEbookLibraryID      string

	// Authentication
	AuthUsername string
	AuthPassword string
	APIKey       string

	// Komga
	KomgaURL         string
	KomgaUser        string
	KomgaPass        string
	KomgaLibraryID   string
	KomgaLibraryPath string

	// ABS Public URL (for external links)
	ABSPublicURL string

	// Kavita Public URL (for external links)
	KavitaPublicURL string

	// SABnzbd (Usenet)
	SABnzbdURL      string
	SABnzbdAPIKey   string
	SABnzbdCategory string

	// Download client priority (lower = preferred)
	QBPriority  int
	SABPriority int

	// Post-import torrent handling
	RemoveTorrentAfterImport bool

	// How organized files reach the library: move, hardlink, copy, or empty
	// for automatic. Only "move" consumes the download payload; the other two
	// leave it where the download client wrote it so the torrent can keep
	// seeding. Read it through EffectiveImportMode, which resolves the
	// automatic case against RemoveTorrentAfterImport.
	ImportMode string

	// Flibusta
	FlibustaURL     string
	FlibustaEnabled bool

	// Z-Library
	ZLibraryURL      string
	ZLibraryEmail    string
	ZLibraryPassword string
	ZLibraryEnabled  bool

	// ThePirateBay
	TPBEnabled bool

	// BookTracker
	BookTrackerURL     string
	BookTrackerUser    string
	BookTrackerPass    string
	BookTrackerEnabled bool

	// Search filtering
	ForeignLangFilter bool // filter out non-English titles (default: true for backward compat)

	// Feature toggles
	RateLimitEnabled bool
	MetricsEnabled   bool
	WebNovelEnabled  bool
	MangaDexEnabled  bool

	// lightnovel-crawler container name (for docker exec)
	LNCrawlContainer string

	// Settings persistence
	SettingsFile string

	// OIDC / SSO
	OIDCEnabled              bool
	OIDCProviderName         string
	OIDCIssuer               string
	OIDCClientID             string
	OIDCClientSecret         string
	OIDCRedirectURI          string
	OIDCAutoCreateUsers      bool
	OIDCDefaultRole          string
	OIDCRequireEmailVerified bool
	OIDCProxyHeaders         bool
	// OIDCLinkByUsername lets an SSO login convert an existing local
	// non-admin account with the same username. Off by default: SSO usernames
	// can come from claims the user controls. Turn it on to migrate accounts
	// that SSO created before accounts were linked by subject.
	OIDCLinkByUsername bool
	// LocalAuthDisabled turns off password sign-in for everyone but local
	// admins once the OIDC provider is up. Admins sign in at /login?local=1.
	LocalAuthDisabled bool
	// OIDCLogoutURL, when set, is where SSO users are sent on sign-out
	// instead of the provider's end_session_endpoint. Proxy-header setups
	// need it to end the proxy's session (e.g. Authentik's outpost sign_out).
	OIDCLogoutURL string
	// OIDCPostLogoutRedirectURI is sent to the provider's end_session_endpoint
	// as post_logout_redirect_uri. It must be registered with the provider.
	OIDCPostLogoutRedirectURI string

	// Deluge
	DelugeURL      string
	DelugePassword string

	// Transmission
	TransmissionURL  string
	TransmissionUser string
	TransmissionPass string

	// rTorrent. RTorrentDirectory is optional: when empty, rTorrent's own
	// directory.default decides where downloads go.
	RTorrentURL       string
	RTorrentUser      string
	RTorrentPass      string
	RTorrentDirectory string

	// TorrentClient explicitly selects the active torrent backend
	// ("qbittorrent", "transmission" or "rtorrent"). Empty means auto-detect.
	TorrentClient string

	// User Agent
	UserAgent string

	// Webhooks (env-based defaults)
	WebhookURL  string
	WebhookType string // "discord" or "generic"

	// Scheduler (the wanted-list search loop)
	SchedulerEnabled       bool
	SchedulerIntervalHours int
	SchedulerAutoDownload  bool
	SchedulerMinScore      int
	// SchedulerItemDelaySeconds is the pause between two wanted items in one
	// pass, to stay polite to the sources.
	SchedulerItemDelaySeconds int

	// Wishlist cleanup removes wishlist rows that are already present in the
	// library. It is intentionally opt-in and dry-run by default.
	WishlistCleanupEnabled       bool
	WishlistCleanupIntervalHours int
	WishlistCleanupDryRun        bool

	// Quality Profiles. AutoUpgradeEnabled is the global switch for replacing
	// an existing file with a better format; each profile has its own
	// upgrade flag under it. UpgradeKeepOldFiles leaves the superseded file
	// (and its library row) in place instead of deleting it.
	AutoUpgradeEnabled  bool
	UpgradeKeepOldFiles bool

	// Rename on Import
	RenameEnabled bool
	RenamePattern string

	// Author Monitoring. AuthorMonitorAutoAdd is the default for new
	// monitored authors: put newly found works on the wanted list.
	AuthorMonitorEnabled    bool
	AuthorCheckIntervalDays int
	AuthorMonitorAutoAdd    bool
	// OpenLibraryURL is the Open Library origin the author monitor queries
	// (override for a local mirror or a test stub).
	OpenLibraryURL string
	// OpenLibraryContact is an email or phone number sent with cover lookups
	// so Open Library can reach the operator; it raises their rate limit.
	OpenLibraryContact string
	// CoverLookupEnabled lets search results and library items without a
	// cover look one up on Open Library. Off means no cover requests leave
	// the server.
	CoverLookupEnabled bool

	// mu guards runtime mutations of integration/settings fields from
	// POST /api/settings against concurrent reads by background workers and
	// HTTP handlers.
	mu sync.RWMutex
	// envBaseline holds the normalized env-layer string/bool/int/import_mode
	// values captured before settings.json overrides are applied, so clearing
	// a UI field or reloading settings.json reverts to the env fallback
	// immediately without restarting.
	envBaseline           map[string]string
	envBoolBaseline       map[string]bool
	envIntBaseline        map[string]int
	envImportModeBaseline string
	envAnnasDisabled      bool
}

// RLock acquires a read lock on runtime-updatable config fields.
func (c *Config) RLock() { c.mu.RLock() }

// RUnlock releases the read lock acquired by RLock.
func (c *Config) RUnlock() { c.mu.RUnlock() }

// Lock acquires a write lock on runtime-updatable config fields.
func (c *Config) Lock() { c.mu.Lock() }

// Unlock releases the write lock acquired by Lock.
func (c *Config) Unlock() { c.mu.Unlock() }

// Load reads configuration from environment variables with sensible defaults,
// then applies overrides from the settings file (if present) so values saved
// from the UI persist across restarts.
func Load() *Config {
	cfg := buildFromEnv()
	cfg.AnnasArchiveDomain = sources.NormalizeDomain(cfg.AnnasArchiveDomain)
	cfg.TorrentClient = NormalizeTorrentClient(cfg.TorrentClient)
	cfg.normalizeServiceURLs()
	cfg.captureEnvBaselineLocked()
	cfg.applySettingsFileOverrides()
	cfg.AnnasArchiveDomain = sources.NormalizeDomain(cfg.AnnasArchiveDomain)
	cfg.TorrentClient = NormalizeTorrentClient(cfg.TorrentClient)
	cfg.normalizeServiceURLs()
	cfg.probeSettingsFileWritable()
	return cfg
}

// deriveSettingsFile resolves the path the binary will read+write for UI-saved
// settings. If SETTINGS_FILE is explicitly set, that wins. Otherwise we
// co-locate settings.json next to the SQLite database so deployments that mount
// their data volume at a non-default path (e.g. /data/librarr/ instead of
// /data/) don't silently fail on every "Save Settings" click.
//
// The historical default of /data/settings.json is preserved when
// LIBRARR_DB_PATH is also at the default /data/librarr.db — so existing
// deployments with no env-var changes behave identically.
func deriveSettingsFile(explicit, dbPath string) string {
	if explicit != "" {
		return explicit
	}
	dir := filepath.Dir(dbPath)
	if dir == "" || dir == "." {
		dir = "/data"
	}
	return filepath.Join(dir, "settings.json")
}

// probeSettingsFileWritable logs a clear error at startup if the binary can't
// write SettingsFile. The previous behaviour was to discover this on the first
// /api/settings POST, hours after boot, which silently broke the UI's Save
// Settings button.
func (c *Config) probeSettingsFileWritable() {
	if c.SettingsFile == "" {
		return
	}
	dir := filepath.Dir(c.SettingsFile)
	if dir == "" {
		return
	}
	probe := filepath.Join(dir, ".librarr-settings-write-probe")
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		slog.Error(
			"settings file location is not writable — UI 'Save Settings' will fail until this is fixed",
			"path", c.SettingsFile,
			"parent_dir", dir,
			"error", err,
			"hint", "set SETTINGS_FILE to a path inside a writable volume, or mount your data dir at the SettingsFile parent",
		)
		return
	}
	_ = f.Close()
	_ = os.Remove(probe)
}

// DBPathFromEnv returns the SQLite database path: LIBRARR_DB_PATH, or
// /data/librarr.db. Commands that need only the database use it instead of
// Load, which also reads settings and fetches the sources registry.
func DBPathFromEnv() string {
	return getEnv("LIBRARR_DB_PATH", "/data/librarr.db")
}

// buildFromEnv returns a Config populated from environment variables and defaults.
func buildFromEnv() *Config {
	dbPath := DBPathFromEnv()
	cachePath := filepath.Join(filepath.Dir(dbPath), "sources-cache.json")
	registry := sources.Load(
		getEnv("LIBRARR_SOURCES_PATH", ""),
		getEnv("LIBRARR_SOURCES_URL", ""),
		cachePath,
	).ApplyEnvOverrides(os.Getenv)

	// Honor ANNAS_ARCHIVE_DOMAIN if set; otherwise pick up the registry value.
	annasDomain := getEnv("ANNAS_ARCHIVE_DOMAIN", "")
	if annasDomain == "" {
		annasDomain = registry.Annas.Domain
	}

	return &Config{
		Sources:        registry,
		Port:           getEnvInt("LIBRARR_PORT", 5050),
		DBPath:         dbPath,
		TrustedProxies: splitCSV(getEnv("LIBRARR_TRUSTED_PROXIES", "")),

		QBUrl:               getEnv("QB_URL", ""),
		QBUser:              getEnv("QB_USER", "admin"),
		QBPass:              getEnv("QB_PASS", ""),
		QBSavePath:          getEnv("QB_SAVE_PATH", "/downloads"),
		QBCategory:          getEnv("QB_CATEGORY", "librarr"),
		QBAudiobookSavePath: getEnv("QB_AUDIOBOOK_SAVE_PATH", "/audiobooks-incoming"),
		QBAudiobookCategory: getEnv("QB_AUDIOBOOK_CATEGORY", "audiobooks"),
		QBMangaSavePath:     getEnv("QB_MANGA_SAVE_PATH", "/manga-incoming"),
		QBMangaCategory:     getEnv("QB_MANGA_CATEGORY", "manga"),

		ProwlarrURL:    getEnv("PROWLARR_URL", ""),
		ProwlarrAPIKey: getEnv("PROWLARR_API_KEY", ""),

		FileOrgEnabled:       getEnvBool("FILE_ORG_ENABLED", true),
		EbookDir:             getEnv("EBOOK_DIR", "/books/ebooks"),
		AudiobookDir:         getEnv("AUDIOBOOK_DIR", "/books/audiobooks"),
		MangaDir:             getEnv("MANGA_DIR", "/books/manga"),
		IncomingDir:          getEnv("INCOMING_DIR", "/data/incoming"),
		AudiobookIncomingDir: getEnv("AUDIOBOOK_INCOMING_DIR", ""),
		MangaIncomingDir:     getEnv("MANGA_INCOMING_DIR", "/data/manga-incoming"),

		TorznabAPIKey: getEnv("TORZNAB_API_KEY", ""),

		AnnasArchiveDomain:    annasDomain,
		AnnasArchiveSecretKey: firstNonEmpty(getEnv("ANNAS_ARCHIVE_SECRET_KEY", ""), getEnv("AA_DONATOR_KEY", "")),
		AnnasArchiveDisabled:  !getEnvBool("ANNAS_ARCHIVE_ENABLED", true),

		CircuitBreakerThreshold: getEnvInt("CIRCUIT_BREAKER_THRESHOLD", 3),
		CircuitBreakerTimeout:   getEnvInt("CIRCUIT_BREAKER_TIMEOUT", 300),

		MaxRetries:          getEnvInt("MAX_RETRIES", 2),
		RetryBackoffSeconds: getEnvInt("RETRY_BACKOFF_SECONDS", 60),

		MinTorrentSizeBytes: getEnvInt64("MIN_TORRENT_SIZE_BYTES", 10000),      // 10KB
		MaxTorrentSizeBytes: getEnvInt64("MAX_TORRENT_SIZE_BYTES", 2000000000), // 2GB

		CalibreLibraryPath:     getEnv("CALIBRE_LIBRARY_PATH", ""),
		CalibreURL:             getEnv("CALIBRE_URL", ""),
		KavitaURL:              getEnv("KAVITA_URL", ""),
		KavitaUser:             getEnv("KAVITA_USER", ""),
		KavitaPass:             getEnv("KAVITA_PASS", ""),
		KavitaAPIKey:           getEnv("KAVITA_API_KEY", ""),
		KavitaLibraryPath:      getEnv("KAVITA_LIBRARY_PATH", ""),
		KavitaMangaLibraryPath: getEnv("KAVITA_MANGA_LIBRARY_PATH", ""),
		KavitaEbookLibraryID:   getEnv("KAVITA_EBOOK_LIBRARY_ID", ""),
		KavitaMangaLibraryID:   getEnv("KAVITA_MANGA_LIBRARY_ID", ""),
		ABSURL:                 getEnv("ABS_URL", ""),
		ABSToken:               getEnv("ABS_TOKEN", ""),
		ABSLibraryID:           getEnv("ABS_LIBRARY_ID", ""),
		ABSEbookLibraryID:      getEnv("ABS_EBOOK_LIBRARY_ID", ""),

		AuthUsername: getEnv("AUTH_USERNAME", ""),
		AuthPassword: getEnv("AUTH_PASSWORD", ""),
		APIKey:       getEnv("API_KEY", ""),

		KomgaURL:         getEnv("KOMGA_URL", ""),
		KomgaUser:        getEnv("KOMGA_USER", ""),
		KomgaPass:        getEnv("KOMGA_PASS", ""),
		KomgaLibraryID:   getEnv("KOMGA_LIBRARY_ID", ""),
		KomgaLibraryPath: getEnv("KOMGA_LIBRARY_PATH", ""),

		ABSPublicURL: getEnv("ABS_PUBLIC_URL", ""),

		KavitaPublicURL: getEnv("KAVITA_PUBLIC_URL", ""),

		SABnzbdURL:      getEnv("SABNZBD_URL", ""),
		SABnzbdAPIKey:   getEnv("SABNZBD_API_KEY", ""),
		SABnzbdCategory: getEnv("SABNZBD_CATEGORY", "librarr"),

		QBPriority:  getEnvInt("QB_PRIORITY", 1),
		SABPriority: getEnvInt("SAB_PRIORITY", 2),

		RemoveTorrentAfterImport: getEnvBool("REMOVE_TORRENT_AFTER_IMPORT", true),
		ImportMode:               NormalizeImportMode(getEnv("IMPORT_MODE", ImportModeAuto)),

		RateLimitEnabled: getEnvBool("RATE_LIMIT_ENABLED", true),
		MetricsEnabled:   getEnvBool("METRICS_ENABLED", true),
		WebNovelEnabled:  getEnvBool("WEBNOVEL_ENABLED", true),
		MangaDexEnabled:  getEnvBool("MANGADEX_ENABLED", true),

		FlibustaURL:     getEnv("FLIBUSTA_URL", ""),
		FlibustaEnabled: getEnvBool("FLIBUSTA_ENABLED", false),

		ZLibraryURL:      getEnv("ZLIBRARY_URL", ""),
		ZLibraryEmail:    getEnv("ZLIBRARY_EMAIL", ""),
		ZLibraryPassword: getEnv("ZLIBRARY_PASSWORD", ""),
		ZLibraryEnabled:  getEnvBool("ZLIBRARY_ENABLED", false),

		TPBEnabled: getEnvBool("TPB_ENABLED", false),

		BookTrackerURL:     getEnv("BOOKTRACKER_URL", ""),
		BookTrackerUser:    getEnv("BOOKTRACKER_USER", ""),
		BookTrackerPass:    getEnv("BOOKTRACKER_PASS", ""),
		BookTrackerEnabled: getEnvBool("BOOKTRACKER_ENABLED", false),

		ForeignLangFilter: getEnvBool("FOREIGN_LANG_FILTER", true),

		LNCrawlContainer: getEnv("LNCRAWL_CONTAINER", ""),

		SettingsFile: deriveSettingsFile(os.Getenv("SETTINGS_FILE"), dbPath),

		OIDCEnabled:              getEnvBool("OIDC_ENABLED", false),
		OIDCProviderName:         getEnv("OIDC_PROVIDER_NAME", "SSO"),
		OIDCIssuer:               getEnv("OIDC_ISSUER", ""),
		OIDCClientID:             getEnv("OIDC_CLIENT_ID", ""),
		OIDCClientSecret:         getEnv("OIDC_CLIENT_SECRET", ""),
		OIDCRedirectURI:          getEnv("OIDC_REDIRECT_URI", ""),
		OIDCAutoCreateUsers:      getEnvBool("OIDC_AUTO_CREATE_USERS", true),
		OIDCDefaultRole:          getEnv("OIDC_DEFAULT_ROLE", "user"),
		OIDCRequireEmailVerified: getEnvBool("OIDC_REQUIRE_EMAIL_VERIFIED", true),
		OIDCProxyHeaders:         getEnvBool("OIDC_PROXY_HEADERS_ENABLED", false),

		OIDCLinkByUsername: getEnvBool("OIDC_LINK_BY_USERNAME", false),
		LocalAuthDisabled:  getEnvBool("LOCAL_AUTH_DISABLED", false),

		OIDCLogoutURL:             getEnv("OIDC_LOGOUT_URL", ""),
		OIDCPostLogoutRedirectURI: getEnv("OIDC_POST_LOGOUT_REDIRECT_URI", ""),

		DelugeURL:      getEnv("DELUGE_URL", ""),
		DelugePassword: getEnv("DELUGE_PASSWORD", ""),

		TransmissionURL:  getEnv("TRANSMISSION_URL", ""),
		TransmissionUser: getEnv("TRANSMISSION_USER", ""),
		TransmissionPass: getEnv("TRANSMISSION_PASS", ""),

		RTorrentURL:       getEnv("RTORRENT_URL", ""),
		RTorrentUser:      getEnv("RTORRENT_USER", ""),
		RTorrentPass:      getEnv("RTORRENT_PASS", ""),
		RTorrentDirectory: getEnv("RTORRENT_DIRECTORY", ""),

		TorrentClient: getEnv("TORRENT_CLIENT", ""),

		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",

		WebhookURL:  getEnv("WEBHOOK_URL", ""),
		WebhookType: getEnv("WEBHOOK_TYPE", "generic"),

		SchedulerEnabled:       getEnvBool("SCHEDULER_ENABLED", false),
		SchedulerIntervalHours: getEnvInt("SCHEDULER_INTERVAL_HOURS", 24),
		SchedulerAutoDownload:  getEnvBool("SCHEDULER_AUTO_DOWNLOAD", false),
		SchedulerMinScore:      getEnvInt("SCHEDULER_MIN_SCORE", 70),

		SchedulerItemDelaySeconds: getEnvInt("SCHEDULER_ITEM_DELAY_SECONDS", 5),

		WishlistCleanupEnabled:       getEnvBool("WISHLIST_CLEANUP_ENABLED", false),
		WishlistCleanupIntervalHours: getEnvInt("WISHLIST_CLEANUP_INTERVAL_HOURS", 12),
		WishlistCleanupDryRun:        getEnvBool("WISHLIST_CLEANUP_DRY_RUN", true),

		AutoUpgradeEnabled:  getEnvBool("AUTO_UPGRADE_ENABLED", false),
		UpgradeKeepOldFiles: getEnvBool("UPGRADE_KEEP_OLD_FILES", false),

		RenameEnabled: getEnvBool("RENAME_ENABLED", false),
		RenamePattern: getEnv("RENAME_PATTERN", "{author} - {title} ({year}).{ext}"),

		AuthorMonitorEnabled:    getEnvBool("AUTHOR_MONITOR_ENABLED", false),
		AuthorCheckIntervalDays: getEnvInt("AUTHOR_CHECK_INTERVAL_DAYS", 7),
		AuthorMonitorAutoAdd:    getEnvBool("AUTHOR_MONITOR_AUTO_ADD", true),
		OpenLibraryURL:          getEnv("OPENLIBRARY_URL", "https://openlibrary.org"),
		OpenLibraryContact:      getEnv("OPENLIBRARY_CONTACT", ""),
		CoverLookupEnabled:      getEnvBool("COVER_LOOKUP_ENABLED", true),
	}
}

// HasOIDC returns true if OIDC/SSO is configured.
func (c *Config) HasOIDC() bool {
	return c.OIDCEnabled && c.OIDCIssuer != "" && c.OIDCClientID != "" && c.OIDCClientSecret != ""
}

// HasOIDCProxyHeaders returns true when reverse-proxy SSO headers should be trusted.
func (c *Config) HasOIDCProxyHeaders() bool {
	return c.HasOIDC() && c.OIDCProxyHeaders
}

func (c *Config) hasQBittorrentLocked() bool {
	return c.QBUrl != ""
}

// HasQBittorrent returns true if qBittorrent is configured.
func (c *Config) HasQBittorrent() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hasQBittorrentLocked()
}

// HasProwlarr returns true if Prowlarr is configured.
func (c *Config) HasProwlarr() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ProwlarrURL != "" && c.ProwlarrAPIKey != ""
}

// HasAudiobookshelf returns true if ABS is configured.
func (c *Config) HasAudiobookshelf() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ABSURL != "" && c.ABSToken != ""
}

// HasKavita returns true if Kavita is configured.
func (c *Config) HasKavita() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.KavitaURL != "" && (c.KavitaAPIKey != "" || (c.KavitaUser != "" && c.KavitaPass != ""))
}

// HasCalibre returns true if Calibre library path is configured.
func (c *Config) HasCalibre() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.CalibreLibraryPath != ""
}

// HasAuth returns true if session-based auth is configured.
func (c *Config) HasAuth() bool {
	return c.AuthUsername != "" && c.AuthPassword != ""
}

// HasKomga returns true if Komga is configured.
func (c *Config) HasKomga() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.KomgaURL != "" && c.KomgaUser != "" && c.KomgaPass != ""
}

// HasSABnzbd returns true if SABnzbd is configured.
func (c *Config) HasSABnzbd() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.SABnzbdURL != "" && c.SABnzbdAPIKey != ""
}

// HasAPIKey returns true if API key auth is configured.
func (c *Config) HasAPIKey() bool {
	return c.APIKey != ""
}

// HasDeluge returns true if Deluge is configured.
func (c *Config) HasDeluge() bool {
	return c.DelugeURL != ""
}

func (c *Config) hasTransmissionLocked() bool {
	return c.TransmissionURL != ""
}

// HasTransmission returns true if Transmission is configured.
func (c *Config) HasTransmission() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hasTransmissionLocked()
}

func (c *Config) hasRTorrentLocked() bool {
	return c.RTorrentURL != ""
}

// HasRTorrent returns true if rTorrent is configured.
func (c *Config) HasRTorrent() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hasRTorrentLocked()
}

// HasTorrentClient returns true if any torrent download backend is configured.
func (c *Config) HasTorrentClient() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hasQBittorrentLocked() || c.hasTransmissionLocked() || c.hasRTorrentLocked()
}

// ActiveTorrentClient resolves which torrent backend handles torrents:
//   - an explicit, configured TORRENT_CLIENT wins ("qbittorrent"/"qbit"/"qb"
//     or "transmission" or "rtorrent");
//   - otherwise qBittorrent is preferred for backward compatibility;
//   - otherwise Transmission, then rTorrent, whichever is configured;
//   - else "" (no torrent client).
func (c *Config) ActiveTorrentClient() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	switch strings.ToLower(strings.TrimSpace(c.TorrentClient)) {
	case "qbittorrent", "qbit", "qb":
		if c.hasQBittorrentLocked() {
			return "qbittorrent"
		}
	case "transmission":
		if c.hasTransmissionLocked() {
			return "transmission"
		}
	case "rtorrent":
		if c.hasRTorrentLocked() {
			return "rtorrent"
		}
	}
	if c.hasQBittorrentLocked() {
		return "qbittorrent"
	}
	if c.hasTransmissionLocked() {
		return "transmission"
	}
	if c.hasRTorrentLocked() {
		return "rtorrent"
	}
	return ""
}

// QBConfig returns a consistent snapshot of the qBittorrent connection fields.
func (c *Config) QBConfig() (url, user, pass string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.QBUrl, c.QBUser, c.QBPass
}

// TransmissionConfig returns a consistent snapshot of the Transmission connection fields.
func (c *Config) TransmissionConfig() (url, user, pass string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.TransmissionURL, c.TransmissionUser, c.TransmissionPass
}

// RTorrentConfig returns a consistent snapshot of the rTorrent connection fields.
func (c *Config) RTorrentConfig() (url, user, pass, dir string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.RTorrentURL, c.RTorrentUser, c.RTorrentPass, c.RTorrentDirectory
}

// SABnzbdConfig returns a consistent snapshot of the SABnzbd connection fields.
func (c *Config) SABnzbdConfig() (url, apiKey, category string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.SABnzbdURL, c.SABnzbdAPIKey, c.SABnzbdCategory
}

// ProwlarrConfig returns a consistent snapshot of the Prowlarr connection fields.
func (c *Config) ProwlarrConfig() (url, apiKey string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ProwlarrURL, c.ProwlarrAPIKey
}

// ABSConfig returns a consistent snapshot of the Audiobookshelf connection fields.
func (c *Config) ABSConfig() (url, token, libID, ebookLibID, publicURL string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ABSURL, c.ABSToken, c.ABSLibraryID, c.ABSEbookLibraryID, c.ABSPublicURL
}

// KavitaConfig returns a consistent snapshot of the Kavita connection fields.
func (c *Config) KavitaConfig() (url, user, pass, apiKey, ebookLibID, mangaLibID, publicURL string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.KavitaURL, c.KavitaUser, c.KavitaPass, c.KavitaAPIKey, c.KavitaEbookLibraryID, c.KavitaMangaLibraryID, c.KavitaPublicURL
}

// KomgaConfig returns a consistent snapshot of the Komga connection fields.
func (c *Config) KomgaConfig() (url, user, pass, libID, libPath string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.KomgaURL, c.KomgaUser, c.KomgaPass, c.KomgaLibraryID, c.KomgaLibraryPath
}

// CalibreConfig returns a consistent snapshot of the Calibre connection fields.
func (c *Config) CalibreConfig() (url, libPath string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.CalibreURL, c.CalibreLibraryPath
}

// HasAnnasArchive returns true if Anna's Archive is enabled and has a domain.
func (c *Config) HasAnnasArchive() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.AnnasArchiveDisabled && c.AnnasArchiveDomain != ""
}

// HasFlibusta returns true if Flibusta is configured and enabled.
func (c *Config) HasFlibusta() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.FlibustaEnabled && c.FlibustaURL != ""
}

// HasZLibrary returns true if Z-Library is configured and enabled.
func (c *Config) HasZLibrary() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ZLibraryEnabled && c.ZLibraryEmail != "" && c.ZLibraryPassword != ""
}

// HasBookTracker returns true if BookTracker is configured and enabled.
func (c *Config) HasBookTracker() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.BookTrackerEnabled && c.BookTrackerURL != "" && c.BookTrackerUser != "" && c.BookTrackerPass != ""
}

// HasTPB returns true if ThePirateBay is enabled.
func (c *Config) HasTPB() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.TPBEnabled
}

// stringSettingFields maps settings.json string keys to their corresponding
// Config struct pointers.
func (c *Config) stringSettingFields() map[string]*string {
	return map[string]*string{
		"qb_url":                    &c.QBUrl,
		"qb_user":                   &c.QBUser,
		"qb_pass":                   &c.QBPass,
		"qb_save_path":              &c.QBSavePath,
		"qb_category":               &c.QBCategory,
		"qb_audiobook_save_path":    &c.QBAudiobookSavePath,
		"qb_audiobook_category":     &c.QBAudiobookCategory,
		"qb_manga_save_path":        &c.QBMangaSavePath,
		"qb_manga_category":         &c.QBMangaCategory,
		"transmission_url":          &c.TransmissionURL,
		"transmission_user":         &c.TransmissionUser,
		"transmission_pass":         &c.TransmissionPass,
		"rtorrent_url":              &c.RTorrentURL,
		"rtorrent_user":             &c.RTorrentUser,
		"rtorrent_pass":             &c.RTorrentPass,
		"rtorrent_directory":        &c.RTorrentDirectory,
		"torrent_client":            &c.TorrentClient,
		"prowlarr_url":              &c.ProwlarrURL,
		"prowlarr_api_key":          &c.ProwlarrAPIKey,
		"sabnzbd_url":               &c.SABnzbdURL,
		"sabnzbd_api_key":           &c.SABnzbdAPIKey,
		"sabnzbd_category":          &c.SABnzbdCategory,
		"abs_url":                   &c.ABSURL,
		"abs_token":                 &c.ABSToken,
		"abs_library_id":            &c.ABSLibraryID,
		"abs_ebook_library_id":      &c.ABSEbookLibraryID,
		"abs_public_url":            &c.ABSPublicURL,
		"kavita_url":                &c.KavitaURL,
		"kavita_user":               &c.KavitaUser,
		"kavita_pass":               &c.KavitaPass,
		"kavita_api_key":            &c.KavitaAPIKey,
		"kavita_library_path":       &c.KavitaLibraryPath,
		"kavita_manga_library_path": &c.KavitaMangaLibraryPath,
		"kavita_ebook_library_id":   &c.KavitaEbookLibraryID,
		"kavita_manga_library_id":   &c.KavitaMangaLibraryID,
		"kavita_public_url":         &c.KavitaPublicURL,
		"komga_url":                 &c.KomgaURL,
		"komga_user":                &c.KomgaUser,
		"komga_pass":                &c.KomgaPass,
		"komga_library_id":          &c.KomgaLibraryID,
		"komga_library_path":        &c.KomgaLibraryPath,
		"calibre_url":               &c.CalibreURL,
		"calibre_library_path":      &c.CalibreLibraryPath,
		"annas_archive_domain":      &c.AnnasArchiveDomain,
		"annas_archive_secret_key":  &c.AnnasArchiveSecretKey,
		"ebook_dir":                 &c.EbookDir,
		"audiobook_dir":             &c.AudiobookDir,
		"manga_dir":                 &c.MangaDir,
		"incoming_dir":              &c.IncomingDir,
		"audiobook_incoming_dir":    &c.AudiobookIncomingDir,
		"manga_incoming_dir":        &c.MangaIncomingDir,
		"flibusta_url":              &c.FlibustaURL,
		"zlibrary_url":              &c.ZLibraryURL,
		"zlibrary_email":            &c.ZLibraryEmail,
		"zlibrary_password":         &c.ZLibraryPassword,
		"booktracker_url":           &c.BookTrackerURL,
		"booktracker_user":          &c.BookTrackerUser,
		"booktracker_pass":          &c.BookTrackerPass,
	}
}

func (c *Config) boolSettingFields() map[string]*bool {
	return map[string]*bool{
		"file_org_enabled":            &c.FileOrgEnabled,
		"rate_limit_enabled":          &c.RateLimitEnabled,
		"metrics_enabled":             &c.MetricsEnabled,
		"webnovel_enabled":            &c.WebNovelEnabled,
		"mangadex_enabled":            &c.MangaDexEnabled,
		"flibusta_enabled":            &c.FlibustaEnabled,
		"zlibrary_enabled":            &c.ZLibraryEnabled,
		"booktracker_enabled":         &c.BookTrackerEnabled,
		"tpb_enabled":                 &c.TPBEnabled,
		"remove_torrent_after_import": &c.RemoveTorrentAfterImport,
		"foreign_lang_filter":         &c.ForeignLangFilter,
		"wishlist_cleanup_enabled":    &c.WishlistCleanupEnabled,
		"wishlist_cleanup_dry_run":    &c.WishlistCleanupDryRun,
		"scheduler_enabled":           &c.SchedulerEnabled,
		"scheduler_auto_download":     &c.SchedulerAutoDownload,
		"auto_upgrade_enabled":        &c.AutoUpgradeEnabled,
		"upgrade_keep_old_files":      &c.UpgradeKeepOldFiles,
		"author_monitor_enabled":      &c.AuthorMonitorEnabled,
		"author_monitor_auto_add":     &c.AuthorMonitorAutoAdd,
	}
}

func (c *Config) intSettingFields() (positiveInts map[string]*int, zeroOKInts map[string]*int) {
	positiveInts = map[string]*int{
		"wishlist_cleanup_interval_hours": &c.WishlistCleanupIntervalHours,
		"scheduler_interval_hours":        &c.SchedulerIntervalHours,
		"author_check_interval_days":      &c.AuthorCheckIntervalDays,
	}
	zeroOKInts = map[string]*int{
		"scheduler_min_score":          &c.SchedulerMinScore,
		"scheduler_item_delay_seconds": &c.SchedulerItemDelaySeconds,
	}
	return positiveInts, zeroOKInts
}

func (c *Config) captureEnvBaselineLocked() {
	fields := c.stringSettingFields()
	c.envBaseline = make(map[string]string, len(fields))
	for key, ptr := range fields {
		c.envBaseline[key] = *ptr
	}
	boolFields := c.boolSettingFields()
	c.envBoolBaseline = make(map[string]bool, len(boolFields))
	for key, ptr := range boolFields {
		c.envBoolBaseline[key] = *ptr
	}
	posInts, zeroInts := c.intSettingFields()
	c.envIntBaseline = make(map[string]int, len(posInts)+len(zeroInts))
	for key, ptr := range posInts {
		c.envIntBaseline[key] = *ptr
	}
	for key, ptr := range zeroInts {
		c.envIntBaseline[key] = *ptr
	}
	c.envImportModeBaseline = c.ImportMode
	c.envAnnasDisabled = c.AnnasArchiveDisabled
}

func isBaseURLSettingKey(key string) bool {
	for _, k := range BaseURLSettingKeys {
		if k == key {
			return true
		}
	}
	return false
}

// NormalizeTorrentClient maps user input onto a canonical torrent client name
// ("qbittorrent", "transmission", "rtorrent") or "" for auto-detect.
func NormalizeTorrentClient(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "qbittorrent", "qbit", "qb":
		return "qbittorrent"
	case "transmission":
		return "transmission"
	case "rtorrent":
		return "rtorrent"
	default:
		return ""
	}
}

// AnnasConfig returns a consistent snapshot of Anna's Archive settings.
func (c *Config) AnnasConfig() (domain, secretKey string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.AnnasArchiveDomain, c.AnnasArchiveSecretKey
}

// FlibustaConfig returns a consistent snapshot of Flibusta settings.
func (c *Config) FlibustaConfig() (enabled bool, url string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.FlibustaEnabled, c.FlibustaURL
}

// BookTrackerConfig returns a consistent snapshot of BookTracker settings.
func (c *Config) BookTrackerConfig() (enabled bool, url, user, pass string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.BookTrackerEnabled, c.BookTrackerURL, c.BookTrackerUser, c.BookTrackerPass
}

// ZLibraryConfig returns a consistent snapshot of Z-Library settings.
func (c *Config) ZLibraryConfig() (enabled bool, url, email, pass string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ZLibraryEnabled, c.ZLibraryURL, c.ZLibraryEmail, c.ZLibraryPassword
}

// QBPaths returns a consistent snapshot of qBittorrent / torrent client save
// paths and categories.
func (c *Config) QBPaths() (savePath, category, audiobookSavePath, audiobookCategory, mangaSavePath, mangaCategory string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.QBSavePath, c.QBCategory, c.QBAudiobookSavePath, c.QBAudiobookCategory, c.QBMangaSavePath, c.QBMangaCategory
}

// LibraryDirs returns a consistent snapshot of the ebook, audiobook, and manga
// library root directories.
func (c *Config) LibraryDirs() (ebook, audiobook, manga string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.EbookDir, c.AudiobookDir, c.MangaDir
}

// IncomingDirs returns a consistent snapshot of the incoming download directories.
func (c *Config) IncomingDirs() (incoming, mangaIncoming string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.IncomingDir, c.MangaIncomingDir
}

// ApplyRuntimeStringSettings updates recognized string settings on the live
// Config under write lock. Clearing a field (empty string) reverts it to the
// env-layer baseline captured at startup so runtime behavior matches a restart.
// Returns the set of recognized keys that were present in data.
func (c *Config) ApplyRuntimeStringSettings(data map[string]interface{}) map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ApplyRuntimeStringSettingsLocked(data)
}

// ApplyRuntimeStringSettingsLocked is like ApplyRuntimeStringSettings, for
// callers already holding c.Lock() so boolean and string updates can be
// applied atomically without a torn snapshot window.
func (c *Config) ApplyRuntimeStringSettingsLocked(data map[string]interface{}) map[string]bool {
	if c.envBaseline == nil {
		c.captureEnvBaselineLocked()
	}

	applied := make(map[string]bool)
	fields := c.stringSettingFields()
	for key, fieldPtr := range fields {
		v, ok := data[key]
		if !ok {
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			continue
		}
		if key == "torrent_client" {
			s = NormalizeTorrentClient(s)
		} else if isBaseURLSettingKey(key) {
			s = NormalizeSettingURL(key, s)
		} else if key == "annas_archive_domain" {
			s = sources.NormalizeDomain(s)
		}
		if s == "" {
			*fieldPtr = c.envBaseline[key]
		} else {
			*fieldPtr = s
		}
		applied[key] = true
	}
	return applied
}

// applySettingsFileOverrides reads the JSON settings file at c.SettingsFile (if
// it exists) and overrides matching string/bool/int fields on the Config.
// Missing or unparseable files are silently ignored so the env-only path keeps
// working — this is best-effort layering, not a hard config source.
func (c *Config) applySettingsFileOverrides() {
	if c.SettingsFile == "" {
		return
	}
	data, err := os.ReadFile(c.SettingsFile)
	if err != nil {
		return
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return
	}

	strPtrs := c.stringSettingFields()
	for key, fieldPtr := range strPtrs {
		v, ok := raw[key]
		if !ok {
			continue
		}
		s, isStr := v.(string)
		if !isStr || strings.TrimSpace(s) == "" {
			continue
		}
		if key == "torrent_client" {
			s = NormalizeTorrentClient(s)
		} else if isBaseURLSettingKey(key) {
			s = NormalizeSettingURL(key, s)
		} else if key == "annas_archive_domain" {
			s = sources.NormalizeDomain(s)
		}
		if s == "" {
			continue
		}
		*fieldPtr = s
	}
	// import_mode is normalized rather than trusted, so a typo in settings.json
	// lands on the automatic default instead of silently picking a mode.
	if v, ok := raw["import_mode"].(string); ok {
		c.ImportMode = NormalizeImportMode(v)
	}

	// Prefer canonical key; accept legacy alias used by some deployments.
	if c.AnnasArchiveSecretKey == "" {
		if s, ok := raw["annas_secret_key"].(string); ok && s != "" {
			c.AnnasArchiveSecretKey = s
		}
	}

	boolPtrs := c.boolSettingFields()
	for key, fieldPtr := range boolPtrs {
		v, ok := raw[key]
		if !ok {
			continue
		}
		b, isBool := v.(bool)
		if !isBool {
			continue
		}
		*fieldPtr = b
	}
	if b, ok := raw["annas_archive_enabled"].(bool); ok {
		c.AnnasArchiveDisabled = !b
	}

	intPtrs, zeroOKInts := c.intSettingFields()
	for key, fieldPtr := range zeroOKInts {
		switch n := raw[key].(type) {
		case float64:
			if n >= 0 {
				*fieldPtr = int(n)
			}
		case int:
			if n >= 0 {
				*fieldPtr = n
			}
		}
	}
	for key, fieldPtr := range intPtrs {
		v, ok := raw[key]
		if !ok {
			continue
		}
		switch n := v.(type) {
		case float64:
			if n >= 1 {
				*fieldPtr = int(n)
			}
		case int:
			if n >= 1 {
				*fieldPtr = n
			}
		}
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// splitCSV splits a comma-separated value into trimmed, non-empty entries.
func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return i
}

func getEnvInt64(key string, fallback int64) int64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	i, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fallback
	}
	return i
}

func getEnvBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	switch v {
	case "true", "1", "yes":
		return true
	case "false", "0", "no":
		return false
	}
	return fallback
}

// ReloadSettingsFile re-applies the overrides stored in SettingsFile on top of
// the startup environment baseline (when captured). It mirrors what a fresh
// process does at start-up, exposed so tests (and tooling) can prove a
// persisted setting survives a restart.
func (c *Config) ReloadSettingsFile() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.envBaseline != nil {
		for key, ptr := range c.stringSettingFields() {
			*ptr = c.envBaseline[key]
		}
	}
	if c.envBoolBaseline != nil {
		for key, ptr := range c.boolSettingFields() {
			*ptr = c.envBoolBaseline[key]
		}
		c.AnnasArchiveDisabled = c.envAnnasDisabled
		c.ImportMode = c.envImportModeBaseline
	}
	if c.envIntBaseline != nil {
		posInts, zeroInts := c.intSettingFields()
		for key, ptr := range posInts {
			*ptr = c.envIntBaseline[key]
		}
		for key, ptr := range zeroInts {
			*ptr = c.envIntBaseline[key]
		}
	}
	c.applySettingsFileOverrides()
	c.AnnasArchiveDomain = sources.NormalizeDomain(c.AnnasArchiveDomain)
	c.TorrentClient = NormalizeTorrentClient(c.TorrentClient)
	c.normalizeServiceURLs()
}
