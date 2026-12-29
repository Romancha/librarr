package config

import (
	"net"
	"regexp"
	"strings"
)

// schemeRe matches an explicit URI scheme prefix ("http://", "https://",
// "unix://", …). A bare "host:port" does NOT match, because there is no "//"
// after the colon — which is exactly the input we need to repair.
var schemeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)

// NormalizeBaseURL cleans a service base URL that came from an env var or the
// settings file: trims whitespace and trailing slashes, and prepends "http://"
// when no scheme is present.
//
// Issue #92: a scheme-less value such as "audiobookshelf:13378" reaches
// net/http as a relative URL, so every request against it fails with the
// opaque `unsupported protocol scheme ""`. The user-visible symptoms are a
// library page stuck on "Failed to load library" and an "abs scan failed" log
// line, neither of which points at the URL as the cause. Repairing the value
// once, at load time, fixes every consumer at once.
//
// A non-http scheme is left alone — if someone configures "unix://…" that's
// their call, and mangling it into "http://unix://…" would be worse than the
// original error.
func NormalizeBaseURL(raw string) string {
	return normalizeBaseURLWithScheme(raw, "http://")
}

// NormalizeExternalBaseURL cleans a public external source base URL (such as
// BookTracker, Z-Library, or Flibusta). Scheme-less public hostnames default
// to "https://" so login POSTs never travel in cleartext or get downgraded to
// GET on an HTTP->HTTPS redirect; loopback/IP hosts still default to "http://".
func NormalizeExternalBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !schemeRe.MatchString(s) {
		return normalizeBaseURLWithScheme(s, defaultExternalScheme(s))
	}
	return normalizeBaseURLWithScheme(s, "https://")
}

func defaultExternalScheme(hostPath string) string {
	hostPort := hostPath
	if idx := strings.IndexAny(hostPort, "/?#"); idx >= 0 {
		hostPort = hostPort[:idx]
	}
	host := hostPort
	if h, _, err := net.SplitHostPort(hostPort); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".local") || net.ParseIP(host) != nil {
		return "http://"
	}
	return "https://"
}

func normalizeBaseURLWithScheme(raw, defaultScheme string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !schemeRe.MatchString(s) {
		s = defaultScheme + s
	}
	// Trim trailing slashes so callers can concatenate "/api/..." without
	// producing a double slash — but never trim into the scheme separator
	// itself, which would turn "http://" into "http:".
	scheme := schemeRe.FindString(s)
	return scheme + strings.TrimRight(s[len(scheme):], "/")
}

// BaseURLSettingKeys lists the settings.json keys that hold a service base URL
// — the subset of settings normalizeServiceURLs repairs at load time. The
// settings API normalizes the same keys on write, so the value the UI shows
// after a save matches the one the runtime will use.
var BaseURLSettingKeys = []string{
	"qb_url",
	"transmission_url",
	"rtorrent_url",
	"prowlarr_url",
	"sabnzbd_url",
	"abs_url",
	"abs_public_url",
	"kavita_url",
	"kavita_public_url",
	"komga_url",
	"calibre_url",
	"flibusta_url",
	"zlibrary_url",
	"booktracker_url",
}

// NormalizeSettingURL normalizes a base URL setting according to its key.
func NormalizeSettingURL(key, raw string) string {
	switch key {
	case "flibusta_url":
		return NormalizeFlibustaBaseURL(raw)
	case "booktracker_url", "zlibrary_url":
		return NormalizeExternalBaseURL(raw)
	default:
		return NormalizeBaseURL(raw)
	}
}

// NormalizeFlibustaBaseURL cleans a Flibusta mirror URL and strips any
// trailing "/opds" suffix so callers appending "/opds/search..." never
// produce "/opds/opds/search".
func NormalizeFlibustaBaseURL(raw string) string {
	base := NormalizeExternalBaseURL(raw)
	if base == "" {
		return ""
	}
	scheme := schemeRe.FindString(base)
	rest := base[len(scheme):]
	for strings.HasSuffix(strings.ToLower(rest), "/opds") {
		rest = strings.TrimRight(rest[:len(rest)-len("/opds")], "/")
	}
	if rest == "" || strings.HasPrefix(rest, "/") {
		return ""
	}
	return scheme + rest
}

// normalizeServiceURLs runs every configured service base URL through
// NormalizeBaseURL. Called from Load after both the env layer and the
// settings-file layer have been applied, so a bad value is repaired no matter
// which source it came from.
//
// Deliberately excluded: WebhookURL and the OIDC endpoints. Those are full
// endpoint URLs handed to a third party verbatim (a Discord webhook path, an
// OIDC issuer that must byte-match the provider's discovery document), not
// base URLs we append paths to.
func (c *Config) normalizeServiceURLs() {
	for _, field := range []*string{
		&c.QBUrl,
		&c.ProwlarrURL,
		&c.SABnzbdURL,
		&c.ABSURL,
		&c.ABSPublicURL,
		&c.KavitaURL,
		&c.KavitaPublicURL,
		&c.KomgaURL,
		&c.CalibreURL,
		&c.DelugeURL,
		&c.TransmissionURL,
		&c.RTorrentURL,
	} {
		*field = NormalizeBaseURL(*field)
	}
	c.ZLibraryURL = NormalizeExternalBaseURL(c.ZLibraryURL)
	c.BookTrackerURL = NormalizeExternalBaseURL(c.BookTrackerURL)
	c.FlibustaURL = NormalizeFlibustaBaseURL(c.FlibustaURL)
}
