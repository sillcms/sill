package config

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gocms/api/internal/logging"
)

func checkPrivateDirsFromEnv(t *testing.T) error {
	t.Helper()
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg.CheckPrivateDirs()
}

func TestConfigNeverMarshalsSecrets(t *testing.T) {
	secrets := map[string]string{
		"DATABASE_URL":               "postgres://user:db-pass-value@host/db",
		"DEPLOY_HOOK_URL":            "https://hook.example/deploy-hook-value",
		"DEPLOY_HOOK_SECRET":         "deploy-secret-value",
		"CMS_SIGNING_KEY":            "signing-key-value",
		"SESSION_ENCRYPTION_KEY":     "k9vW2xQ8zR4yT7uI",
		"TOTP_ENCRYPTION_KEY":        "totp-key-value-0123456789",
		"PAGE_CACHE_REDIS_URL":       "redis://redis-url-value",
		"CDN_PURGE_URL":              "https://cdn.example/purge-url-value",
		"CDN_PURGE_AUTH":             "purge-auth-value",
		"CDN_PURGE_ALL_URL":          "https://cdn.example/purge-all-value",
		"ANALYTICS_API_KEY":          "analytics-key-value",
		"MEDIA_S3_SECRET_ACCESS_KEY": "s3-secret-value",
		"SMTP_PASSWORD":              "smtp-password-value",
		"OIDC_CLIENT_SECRET":         "oidc-secret-value",

		"RESEND_WEBHOOK_SECRET":       "whsec_cmVzZW5kLXdlYmhvb2stc2VjcmV0",
		"MAILGUN_WEBHOOK_SIGNING_KEY": "mailgun-signing-key-value",
	}
	for name, value := range secrets {
		t.Setenv(name, value)
	}
	t.Setenv("OIDC_ISSUER_URL", "https://accounts.google.com")
	t.Setenv("OIDC_CLIENT_ID", "client-id")
	t.Setenv("ADMIN_URL", "https://admin.example")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DatabaseURL == "" || cfg.OIDC.ClientSecret == "" || cfg.SMTPPassword == "" || cfg.ResendWebhookSecret == "" || cfg.MailgunWebhookKey == "" {
		t.Fatal("secrets did not load, the test would prove nothing")
	}

	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("config", "config", cfg)
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	for output, text := range map[string]string{"slog JSON handler": logged.String(), "encoding/json": string(encoded)} {
		for name, value := range secrets {
			if strings.Contains(text, value) {
				t.Errorf("%s output contains %s", output, name)
			}
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, name := range []string{"PUBLIC_SEARCH_RATE", "ADMIN_SEARCH_RATE", "ENTRY_SAVE_RATE"} {
		t.Setenv(name, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteListenAddr != ":8080" || cfg.RenderOriginURL != "http://localhost:4321" || cfg.SiteURL != "http://localhost:8080" {
		t.Fatalf("front door defaults = %q %q %q", cfg.SiteListenAddr, cfg.RenderOriginURL, cfg.SiteURL)
	}
	if cfg.CMSSigningKey != "" {
		t.Fatalf("CMS signing key default = %q, want empty", cfg.CMSSigningKey)
	}
	if cfg.PageCache != "memory" || cfg.PageCacheMaxMB != 256 || cfg.PageCacheTTL != 0 {
		t.Fatalf("cache defaults = %q %d %s", cfg.PageCache, cfg.PageCacheMaxMB, cfg.PageCacheTTL)
	}
	if len(cfg.Publishers) != 1 || cfg.Publishers[0] != "cache" {
		t.Fatalf("publisher defaults = %#v", cfg.Publishers)
	}
	if cfg.SiteRenderMode != "live" || cfg.StaticOutputDir != "./data/site" || cfg.WebDir != "../web" {
		t.Fatalf("static mode defaults = %q %q %q", cfg.SiteRenderMode, cfg.StaticOutputDir, cfg.WebDir)
	}
	if cfg.StaticBuildCmd != "bun run build" || cfg.StaticBuildTimeout != 10*time.Minute || cfg.CMSAPIURL != "http://localhost:8795" {
		t.Fatalf("static build defaults = %q %s %q", cfg.StaticBuildCmd, cfg.StaticBuildTimeout, cfg.CMSAPIURL)
	}
	if cfg.MCPPublicURL != "" {
		t.Fatalf("MCPPublicURL default = %q, want empty", cfg.MCPPublicURL)
	}
	if cfg.TwoFactorEnabled {
		t.Fatal("TwoFactorEnabled default = true, want false")
	}
	if cfg.PasskeysEnabled || cfg.WebAuthnRPID != "" || len(cfg.WebAuthnOrigins) != 0 {
		t.Fatalf("passkey defaults = %v %q %#v", cfg.PasskeysEnabled, cfg.WebAuthnRPID, cfg.WebAuthnOrigins)
	}
	if cfg.SiteURL != "http://localhost:8080" || cfg.PublicAPIRate != 120 || len(cfg.TrustedProxies) != 0 {
		t.Fatalf("public API defaults = %q %d %#v", cfg.SiteURL, cfg.PublicAPIRate, cfg.TrustedProxies)
	}
}

func TestLoadReadsLogRequests(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("LOG_REQUESTS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.LogRequests != logging.RequestLogAll {
		t.Fatalf("default LogRequests = %v, want all", cfg.LogRequests)
	}

	for _, tc := range []struct {
		value string
		want  logging.RequestLog
	}{
		{"1", logging.RequestLogAll},
		{"t", logging.RequestLogAll},
		{"T", logging.RequestLogAll},
		{"TRUE", logging.RequestLogAll},
		{"true", logging.RequestLogAll},
		{"True", logging.RequestLogAll},
		{"0", logging.RequestLogNone},
		{"f", logging.RequestLogNone},
		{"F", logging.RequestLogNone},
		{"FALSE", logging.RequestLogNone},
		{"false", logging.RequestLogNone},
		{"False", logging.RequestLogNone},
		{"problems", logging.RequestLogProblems},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("LOG_REQUESTS", tc.value)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.LogRequests != tc.want {
				t.Fatalf("LogRequests = %v, want %v", cfg.LogRequests, tc.want)
			}
		})
	}

	for _, bad := range []string{"PROBLEMS", "yes", "bogus-value"} {
		t.Run("refuses "+bad, func(t *testing.T) {
			t.Setenv("LOG_REQUESTS", bad)
			_, err := Load()
			if err == nil {
				t.Fatal("Load accepted the value")
			}
			if err.Error() != "LOG_REQUESTS must be true, false or problems" {
				t.Fatalf("error = %q", err)
			}
			if strings.Contains(err.Error(), bad) {
				t.Fatalf("error repeats the value: %q", err)
			}
		})
	}
}

func TestLoadReadsNetworkAccessEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ADMIN_NETWORK_ACCESS", "off")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load off: %v", err)
	}
	if !cfg.AdminNetworkAccessOff {
		t.Fatal("ADMIN_NETWORK_ACCESS=off did not load")
	}
	t.Setenv("ADMIN_NETWORK_ACCESS", "on")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ADMIN_NETWORK_ACCESS") {
		t.Fatalf("Load on error = %v, want ADMIN_NETWORK_ACCESS refused", err)
	}
}

func TestLoadReadsNetworkAccessConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	document := "version: 1\nmode: watch\nnetworks:\n  - name: Office\n    range: 203.0.113.1/28\n"
	dir := t.TempDir()
	file := filepath.Join(dir, "network-access.yaml")
	if err := os.WriteFile(file, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, cfg Config, source string) {
		t.Helper()
		if cfg.AdminNetworkAccessRule == nil {
			t.Fatal("no configured network access rule")
		}
		rule := *cfg.AdminNetworkAccessRule
		if cfg.AdminNetworkAccessSource != source || rule.Mode != "watch" || len(rule.Networks) != 1 {
			t.Fatalf("source %q rule %+v, want %s watch with one network", cfg.AdminNetworkAccessSource, rule, source)
		}
		network := rule.Networks[0]
		if network.ID != "203.0.113.0/28/all" || network.Name != "Office" || network.Range.String() != "203.0.113.0/28" || network.Use != "all" {
			t.Fatalf("network = %+v, want the normalized configured network", network)
		}
	}
	t.Run("file", func(t *testing.T) {
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", file)
		t.Setenv("ADMIN_NETWORK_ACCESS", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		check(t, cfg, "ADMIN_NETWORK_ACCESS_FILE")
	})
	t.Run("text", func(t *testing.T) {
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", "")
		t.Setenv("ADMIN_NETWORK_ACCESS", document)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		check(t, cfg, "ADMIN_NETWORK_ACCESS")
	})
	t.Run("both", func(t *testing.T) {
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", file)
		t.Setenv("ADMIN_NETWORK_ACCESS", document)
		_, err := Load()
		if err == nil {
			t.Fatal("Load accepted both variables")
		}
		// One name contains the other, so the longer one is taken out first.
		rest := strings.Replace(err.Error(), "ADMIN_NETWORK_ACCESS_FILE", "", 1)
		if rest == err.Error() || !strings.Contains(rest, "ADMIN_NETWORK_ACCESS") {
			t.Fatalf("Load both error = %v, want both variables named", err)
		}
	})
	t.Run("off does not read the file", func(t *testing.T) {
		broken := filepath.Join(dir, "broken.yaml")
		if err := os.WriteFile(broken, []byte("version: 2\nmode: on\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", broken)
		t.Setenv("ADMIN_NETWORK_ACCESS", "off")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load off: %v", err)
		}
		if !cfg.AdminNetworkAccessOff || cfg.AdminNetworkAccessRule != nil {
			t.Fatalf("off = %v rule %+v, want off without a configured rule", cfg.AdminNetworkAccessOff, cfg.AdminNetworkAccessRule)
		}
	})
	// A YAML block such as "ADMIN_NETWORK_ACCESS: |" ends its value with a line break.
	t.Run("off with a line break", func(t *testing.T) {
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", filepath.Join(dir, "missing.yaml"))
		t.Setenv("ADMIN_NETWORK_ACCESS", "off\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load off: %v", err)
		}
		if !cfg.AdminNetworkAccessOff {
			t.Fatal("off with a line break did not turn the rule off")
		}
	})
	t.Run("an oversized file is not read whole", func(t *testing.T) {
		const size = 64 << 20
		large := filepath.Join(dir, "large.yaml")
		if err := os.WriteFile(large, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(large, size); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", large)
		t.Setenv("ADMIN_NETWORK_ACCESS", "")
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := Load()
		runtime.ReadMemStats(&after)
		if err == nil || !strings.Contains(err.Error(), "larger than 256 KiB") {
			t.Fatalf("Load error = %v, want the size refused", err)
		}
		if read := after.TotalAlloc - before.TotalAlloc; read > size/8 {
			t.Fatalf("Load allocated %d bytes for a file of %d, want a bounded read", read, size)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", filepath.Join(dir, "missing.yaml"))
		t.Setenv("ADMIN_NETWORK_ACCESS", "")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ADMIN_NETWORK_ACCESS_FILE") {
			t.Fatalf("Load missing file error = %v, want the variable named", err)
		}
	})
	t.Run("broken text names the line", func(t *testing.T) {
		t.Setenv("ADMIN_NETWORK_ACCESS_FILE", "")
		t.Setenv("ADMIN_NETWORK_ACCESS", "version: 2\nmode: on\n")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "line 1: version must be 1") {
			t.Fatalf("Load broken text error = %v, want the parser's line", err)
		}
	})
}

func TestLoadReadsRequestRateLimits(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, name := range []string{"PUBLIC_SEARCH_RATE", "ADMIN_SEARCH_RATE", "ENTRY_SAVE_RATE"} {
		t.Setenv(name, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PublicSearchRate != 60 || cfg.AdminSearchRate != 120 || cfg.EntrySaveRate != 120 {
		t.Fatalf("default limits = %d %d %d, want 60 120 120", cfg.PublicSearchRate, cfg.AdminSearchRate, cfg.EntrySaveRate)
	}
	t.Setenv("PUBLIC_SEARCH_RATE", "0")
	t.Setenv("ADMIN_SEARCH_RATE", "7")
	t.Setenv("ENTRY_SAVE_RATE", "9")
	cfg, err = Load()
	if err != nil || cfg.PublicSearchRate != 0 || cfg.AdminSearchRate != 7 || cfg.EntrySaveRate != 9 {
		t.Fatalf("limits = %d %d %d, %v; want 0 7 9", cfg.PublicSearchRate, cfg.AdminSearchRate, cfg.EntrySaveRate, err)
	}
	t.Setenv("ENTRY_SAVE_RATE", "-1")
	if _, err := Load(); err == nil {
		t.Fatal("a negative ENTRY_SAVE_RATE was accepted")
	}
}

func TestLoadReadsAnalyticsAPIKeyAsSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ANALYTICS_API_KEY", "pm-check-key-123")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AnalyticsAPIKey != "pm-check-key-123" {
		t.Fatalf("AnalyticsAPIKey = %q, want the environment value", cfg.AnalyticsAPIKey)
	}
	if cfg.AnalyticsAPIKey.String() != "[redacted]" {
		t.Fatalf("AnalyticsAPIKey prints as %q, want redacted", cfg.AnalyticsAPIKey.String())
	}
}

func TestLoadReadsAnalyticsAPIURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AnalyticsAPIURL != "https://plausible.io" {
		t.Fatalf("AnalyticsAPIURL default = %q", cfg.AnalyticsAPIURL)
	}
	t.Setenv("ANALYTICS_API_URL", "https://stats.example.com/")
	if cfg, err = Load(); err != nil || cfg.AnalyticsAPIURL != "https://stats.example.com" {
		t.Fatalf("AnalyticsAPIURL = %q, %v, want the value without a trailing slash", cfg.AnalyticsAPIURL, err)
	}
	for _, bad := range []string{"stats.example.com", "ftp://stats.example.com", "https://"} {
		t.Setenv("ANALYTICS_API_URL", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("Load accepted ANALYTICS_API_URL %q", bad)
		}
	}
}

func TestLoadReadsBackupSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BackupDir != "./data/backups" || cfg.BackupInterval != 0 || cfg.BackupRetention != 30*24*time.Hour {
		t.Fatalf("backup defaults = %q %s %s", cfg.BackupDir, cfg.BackupInterval, cfg.BackupRetention)
	}
	t.Setenv("BACKUP_INTERVAL", "24h")
	t.Setenv("BACKUP_RETENTION", "168h")
	if cfg, err = Load(); err != nil || cfg.BackupInterval != 24*time.Hour || cfg.BackupRetention != 168*time.Hour {
		t.Fatalf("backup settings = %s %s, err %v", cfg.BackupInterval, cfg.BackupRetention, err)
	}
	t.Setenv("BACKUP_INTERVAL", "5m")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted a BACKUP_INTERVAL under an hour")
	}
}

func TestLoadReadsLogArchiveSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LogArchiveDir != "" || cfg.LogArchiveDays != 0 {
		t.Fatalf("log archive defaults = %q %d, want off and forever", cfg.LogArchiveDir, cfg.LogArchiveDays)
	}
	t.Setenv("LOG_ARCHIVE_DIR", "./data/log-archive")
	t.Setenv("LOG_ARCHIVE_DAYS", "90")
	cfg, err = Load()
	if err != nil || cfg.LogArchiveDir != "./data/log-archive" || cfg.LogArchiveDays != 90 {
		t.Fatalf("log archive settings = %q %d, err %v", cfg.LogArchiveDir, cfg.LogArchiveDays, err)
	}
	for _, bad := range []string{"-1", "soon", "36501", "144115188075855871"} {
		t.Setenv("LOG_ARCHIVE_DAYS", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("Load accepted LOG_ARCHIVE_DAYS=%s", bad)
		}
	}
}

func TestCheckPrivateDirsRefusesLogArchiveDirInsideAServedDirectory(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, dir := range []string{"./data/media", "./data/media/logs", "./data/MEDIA/logs", "./data/site/logs", "../web/logs", "./data"} {
		t.Setenv("LOG_ARCHIVE_DIR", dir)
		if err := checkPrivateDirsFromEnv(t); err == nil {
			t.Fatalf("CheckPrivateDirs accepted LOG_ARCHIVE_DIR=%s", dir)
		}
	}
	t.Setenv("LOG_ARCHIVE_DIR", "./data/media-log-archives")
	if err := checkPrivateDirsFromEnv(t); err != nil {
		t.Fatalf("CheckPrivateDirs refused a sibling of MEDIA_DIR: %v", err)
	}
}

func TestCheckPrivateDirsResolvesSymlinksOfTheLogArchiveDir(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	if err := os.MkdirAll(at("media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(at("private"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"to-media": "media", "dangling": "missing", "media/out": "private", "alias": "media/out"} {
		if err := os.Symlink(at(target), at(link)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, tc := range []struct {
		name, media, archive string
		refused              bool
	}{
		{name: "archive is a link into media", media: "media", archive: "to-media", refused: true},
		{name: "archive is below a link into media", media: "media", archive: "to-media/logs", refused: true},
		{name: "media is a link", media: "to-media", archive: "media/logs", refused: true},
		{name: "link to a missing target", media: "media", archive: "dangling/logs", refused: true},
		{name: "archive is a link out of media", media: "media", archive: "media/out", refused: true},
		{name: "a link that leads through media", media: "media", archive: "alias", refused: true},
		{name: "below a link that leads through media", media: "media", archive: "alias/below", refused: true},
		{name: "separate and not created yet", media: "media", archive: "private/logs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MEDIA_DIR", at(tc.media))
			t.Setenv("LOG_ARCHIVE_DIR", at(tc.archive))
			if err := checkPrivateDirsFromEnv(t); (err != nil) != tc.refused {
				t.Fatalf("CheckPrivateDirs err = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

func TestLoadAcceptsABackupDirTheStartupCheckRefuses(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("MEDIA_DRIVER", "local")
	t.Setenv("MEDIA_DIR", at("media"))
	t.Setenv("STATIC_OUTPUT_DIR", at("site"))
	t.Setenv("WEB_DIR", at("web"))
	t.Setenv("BACKUP_DIR", at("media/backups"))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.CheckPrivateDirs(); err == nil || err.Error() != "BACKUP_DIR and its backups directory must not be inside MEDIA_DIR, STATIC_OUTPUT_DIR or WEB_DIR, which are served publicly" {
		t.Fatalf("CheckPrivateDirs err = %v, want the public-directory refusal", err)
	}
}

func TestCheckPrivateDirsRefusesBackupDirInsideAServedDirectory(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, dir := range []string{"./data/media", "./data/media/backups", "./data/MEDIA/backups", "./data/site/x"} {
		t.Setenv("BACKUP_DIR", dir)
		if err := checkPrivateDirsFromEnv(t); err == nil {
			t.Fatalf("CheckPrivateDirs accepted BACKUP_DIR=%s", dir)
		}
	}
	t.Setenv("BACKUP_DIR", "./data/media-backups")
	if err := checkPrivateDirsFromEnv(t); err != nil {
		t.Fatalf("CheckPrivateDirs refused a sibling of MEDIA_DIR: %v", err)
	}
}

func TestCheckPrivateDirsResolvesSymlinksOfTheBackupDir(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	if err := os.MkdirAll(at("media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(at("private"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"to-media": "media", "dangling": "missing", "media/out": "private", "alias": "media/out"} {
		if err := os.Symlink(at(target), at(link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(at("linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(at("media"), at("linked/backups")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, tc := range []struct {
		name, media, backups string
		refused              bool
	}{
		{name: "backups are a link into media", media: "media", backups: "to-media", refused: true},
		{name: "backups are below a link into media", media: "media", backups: "to-media/backups", refused: true},
		{name: "media is a link", media: "to-media", backups: "media/backups", refused: true},
		{name: "link to a missing target", media: "media", backups: "dangling/backups", refused: true},
		{name: "backups are a link out of media", media: "media", backups: "media/out", refused: true},
		{name: "a link that leads through media", media: "media", backups: "alias", refused: true},
		{name: "below a link that leads through media", media: "media", backups: "alias/below", refused: true},
		{name: "backups are below a link out of media", media: "media", backups: "media/out/backups", refused: true},
		{name: "media is a link and backups a link out of it", media: "to-media", backups: "media/out", refused: true},
		{name: "separate and not created yet", media: "media", backups: "private/backups"},
		{name: "media below the backups", media: "media", backups: "."},
		{name: "media is where the backup files go", media: "backups", backups: ".", refused: true},
		{name: "media beside the backup files", media: "private/media", backups: "private"},
		{name: "backup files go through a link into media", media: "media", backups: "linked", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MEDIA_DIR", at(tc.media))
			t.Setenv("BACKUP_DIR", at(tc.backups))
			if err := checkPrivateDirsFromEnv(t); (err != nil) != tc.refused {
				t.Fatalf("CheckPrivateDirs err = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

// The defaults apply when nobody set the variable, so the error has to name it.
func TestCheckPrivateDirsNamesThePublicDirectoryItCannotResolve(t *testing.T) {
	dangling := filepath.Join(t.TempDir(), "dangling")
	if err := os.Symlink(dangling+"-target", dangling); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, name := range []string{"MEDIA_DIR", "STATIC_OUTPUT_DIR", "WEB_DIR", "BACKUP_DIR"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, dangling)
			if err := checkPrivateDirsFromEnv(t); err == nil || !strings.HasPrefix(err.Error(), name+": ") {
				t.Fatalf("CheckPrivateDirs err = %v, want it to start with %s", err, name)
			}
		})
	}
}

func TestLoadReadsTwoFactorEnabled(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("TWO_FACTOR_ENABLED", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.TwoFactorEnabled {
		t.Fatal("TWO_FACTOR_ENABLED=true did not load")
	}
	t.Setenv("TWO_FACTOR_ENABLED", "perhaps")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with an invalid TWO_FACTOR_ENABLED")
	}
}

func TestLoadReadsWebhookAllowPrivate(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("WEBHOOK_ALLOW_PRIVATE_ADDRESSES", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.WebhookAllowPrivate {
		t.Fatal("WebhookAllowPrivate default = true, want false")
	}
	t.Setenv("WEBHOOK_ALLOW_PRIVATE_ADDRESSES", "true")
	t.Setenv("APP_ENV", "development")
	if cfg, err = Load(); err != nil || !cfg.WebhookAllowPrivate {
		t.Fatalf("WEBHOOK_ALLOW_PRIVATE_ADDRESSES=true loaded %v, %v", cfg.WebhookAllowPrivate, err)
	}
	t.Setenv("APP_ENV", "production")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted WEBHOOK_ALLOW_PRIVATE_ADDRESSES=true with APP_ENV=production")
	}
	t.Setenv("APP_ENV", "development")
	t.Setenv("WEBHOOK_ALLOW_PRIVATE_ADDRESSES", "perhaps")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with an invalid WEBHOOK_ALLOW_PRIVATE_ADDRESSES")
	}
}

func TestLoadReadsPasskeySettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PASSKEYS_ENABLED", "true")
	t.Setenv("WEBAUTHN_RP_ID", " cms.example.test ")
	t.Setenv("WEBAUTHN_ORIGINS", "https://cms.example.test/, ,http://localhost:8795")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.PasskeysEnabled || cfg.WebAuthnRPID != "cms.example.test" {
		t.Fatalf("passkey settings = %v %q", cfg.PasskeysEnabled, cfg.WebAuthnRPID)
	}
	if len(cfg.WebAuthnOrigins) != 2 || cfg.WebAuthnOrigins[0] != "https://cms.example.test" || cfg.WebAuthnOrigins[1] != "http://localhost:8795" {
		t.Fatalf("WebAuthnOrigins = %#v", cfg.WebAuthnOrigins)
	}
}

func TestLoadRequiresPasskeyRelyingPartySettingsWhenEnabled(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"missing rp id":   {"WEBAUTHN_ORIGINS": "https://cms.example.test"},
		"missing origins": {"WEBAUTHN_RP_ID": "cms.example.test"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("PASSKEYS_ENABLED", "true")
			for key, value := range env {
				t.Setenv(key, value)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with only %#v", env)
			}
		})
	}
}

func TestLoadRejectsInvalidWebAuthnOrigin(t *testing.T) {
	for _, origin := range []string{"not-a-url", "https://cms.example.test/admin", "https://user@cms.example.test", "ftp://cms.example.test"} {
		t.Run(origin, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("WEBAUTHN_ORIGINS", origin)
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with WEBAUTHN_ORIGINS=%q", origin)
			}
		})
	}
}

func TestLoadParsesPublishersAndCacheSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PAGE_CACHE", "off")
	t.Setenv("PAGE_CACHE_MAX_MB", "32")
	t.Setenv("PAGE_CACHE_TTL", "2m30s")
	t.Setenv("PUBLISHERS", "cache, webhook")
	t.Setenv("DEPLOY_HOOK_URL", "https://example.test/hook")
	t.Setenv("DEPLOY_HOOK_SECRET", "hook-secret")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PageCache != "off" || cfg.PageCacheMaxMB != 32 || cfg.PageCacheTTL != 150*time.Second {
		t.Fatalf("cache settings = %q %d %s", cfg.PageCache, cfg.PageCacheMaxMB, cfg.PageCacheTTL)
	}
	if len(cfg.Publishers) != 2 || cfg.Publishers[0] != "cache" || cfg.Publishers[1] != "webhook" {
		t.Fatalf("publishers = %#v", cfg.Publishers)
	}
}

func TestLoadPublishWait(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want time.Duration
	}{
		{"cached pages only", nil, time.Second},
		{"set by hand", map[string]string{"DEPLOY_DEBOUNCE": "30s"}, 30 * time.Second},
		{"static build", map[string]string{"PUBLISHERS": "cache,static"}, 30 * time.Second},
		{"CDN", map[string]string{"PUBLISHERS": "cache,cdn", "CDN_PURGE_URL": "https://cdn.test/purge"}, 30 * time.Second},
		{"deploy hook", map[string]string{"DEPLOY_HOOKS": "host=https://example.test/hook"}, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			for _, name := range []string{"DEPLOY_DEBOUNCE", "PUBLISHERS", "CDN_PURGE_URL", "DEPLOY_HOOKS", "DEPLOY_HOOK_URL"} {
				t.Setenv(name, tc.env[name])
			}
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.DeployDebounce != tc.want {
				t.Fatalf("DeployDebounce = %s, want %s", cfg.DeployDebounce, tc.want)
			}
		})
	}
}

func TestLoadRedisPageCacheNeedsURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PAGE_CACHE", "redis")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with PAGE_CACHE=redis and no PAGE_CACHE_REDIS_URL")
	}
	t.Setenv("PAGE_CACHE_REDIS_URL", "redis://cache:6379/0")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PageCache != "redis" || cfg.PageCacheRedisURL != "redis://cache:6379/0" {
		t.Fatalf("cache settings = %q %q", cfg.PageCache, cfg.PageCacheRedisURL)
	}
}

func TestLoadReadsSiteURLAndSigningKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_URL", "https://site.example")
	t.Setenv("CMS_SIGNING_KEY", "c2VlZA==")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteURL != "https://site.example" || cfg.CMSSigningKey != "c2VlZA==" {
		t.Fatalf("bot auth settings did not load: site URL %q, key loaded %v", cfg.SiteURL, cfg.CMSSigningKey == "c2VlZA==")
	}
}

func TestLoadRefusesASiteURLWithAQueryOrFragment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, v := range []string{"https://site.example/?token=s3cret", "https://site.example?", "https://site.example/#s3cret"} {
		t.Setenv("SITE_URL", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SITE_URL") || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("SITE_URL=%s: err = %v, want a SITE_URL error without the value", v, err)
		}
	}
	t.Setenv("SITE_URL", "https://site.example/base/")
	if _, err := Load(); err != nil {
		t.Errorf("a base path was refused: %v", err)
	}
}

func TestLoadReadsSiteNoindex(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_NOINDEX", "1")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.SiteNoindex {
		t.Fatal("SiteNoindex = false with SITE_NOINDEX=1")
	}
}

func TestLoadReadsSiteName(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_NAME", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteName != "Sill" {
		t.Fatalf("SiteName = %q with SITE_NAME unset, want Sill", cfg.SiteName)
	}
	t.Setenv("SITE_NAME", "Acme")
	if cfg, err = Load(); err != nil || cfg.SiteName != "Acme" {
		t.Fatalf("SiteName = %q, %v with SITE_NAME=Acme", cfg.SiteName, err)
	}
}

func TestLoadReadsMCPPublicURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("MCP_PUBLIC_URL", "https://cms.example.com/mcp")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MCPPublicURL != "https://cms.example.com/mcp" {
		t.Fatalf("MCPPublicURL = %q, want https://cms.example.com/mcp", cfg.MCPPublicURL)
	}
}

func TestLoadRejectsInvalidMCPPublicURL(t *testing.T) {
	for _, value := range []string{"not-a-url", "/mcp", "ftp://cms.example.com/mcp"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("MCP_PUBLIC_URL", value)
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with MCP_PUBLIC_URL=%q", value)
			}
		})
	}
}

func TestLoadRejectsPageCacheTTLBelowOneSecond(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PAGE_CACHE_TTL", "500ms")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with PAGE_CACHE_TTL below one second")
	}
}

func TestLoadParsesDeployHooks(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("DEPLOY_HOOKS", "netlify=https://api.netlify.com/build_hooks/abc1234, backup=http://localhost:9999/hook")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.DeployHooks) != 2 || cfg.DeployHooks[0].Name != "netlify" || cfg.DeployHooks[1].Name != "backup" {
		t.Fatalf("DeployHooks = %#v", cfg.DeployHooks)
	}
	if cfg.DeployHooks[0].URL != "https://api.netlify.com/build_hooks/abc1234" || cfg.DeployHooks[1].URL != "http://localhost:9999/hook" {
		t.Fatalf("hook URLs did not load")
	}
}

func TestLoadListsLegacyDeployHookURLAsDefault(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("DEPLOY_HOOK_URL", "https://example.test/hook")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.DeployHooks) != 1 || cfg.DeployHooks[0].Name != "default" || cfg.DeployHooks[0].URL != cfg.DeployHookURL {
		t.Fatalf("DeployHooks = %#v, want the legacy URL as default", cfg.DeployHooks)
	}
}

func TestLoadRejectsBadDeployHooks(t *testing.T) {
	for name, value := range map[string]string{
		"missing url":   "netlify=",
		"missing name":  "=https://example.test/hook",
		"slash in name": "bad/name=https://example.test/hook",
		"duplicate":     "one=https://example.test/a,one=https://example.test/b",
		"relative url":  "one=/hook",
		"non-http url":  "one=ftp://example.test/hook",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("DEPLOY_HOOKS", value)
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with DEPLOY_HOOKS=%q", value)
			}
		})
	}
}

func TestLoadRejectsDefaultDeployHookConflict(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("DEPLOY_HOOKS", "default=https://example.test/one")
	t.Setenv("DEPLOY_HOOK_URL", "https://example.test/two")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with default in DEPLOY_HOOKS and DEPLOY_HOOK_URL")
	}
}

func TestLoadRejectsWebhookWithoutHookURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "webhook")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with webhook publisher and no DEPLOY_HOOK_URL")
	}
}

func TestLoadAcceptsNamedDeployHooksForWebhookCompatibility(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "webhook")
	t.Setenv("DEPLOY_HOOKS", "netlify=https://example.test/hook")
	t.Setenv("DEPLOY_HOOK_SECRET", "secret")
	if _, err := Load(); err != nil {
		t.Fatalf("Load with DEPLOY_HOOKS and webhook compatibility mode: %v", err)
	}
}

func TestLoadRejectsWebhookWithoutHookSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "webhook")
	t.Setenv("DEPLOY_HOOK_URL", "https://example.test/hook")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with webhook publisher and no DEPLOY_HOOK_SECRET")
	}
}

func TestLoadStaticModeSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_RENDER_MODE", "static")
	t.Setenv("PUBLISHERS", "static,cache")
	t.Setenv("STATIC_OUTPUT_DIR", "/tmp/site-output")
	t.Setenv("WEB_DIR", "/srv/web")
	t.Setenv("STATIC_BUILD_CMD", "./build-site.sh")
	t.Setenv("STATIC_BUILD_TIMEOUT", "2m30s")
	t.Setenv("CMS_API_URL", "http://localhost:9999")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteRenderMode != "static" || cfg.StaticOutputDir != "/tmp/site-output" || cfg.WebDir != "/srv/web" {
		t.Fatalf("static mode settings = %q %q %q", cfg.SiteRenderMode, cfg.StaticOutputDir, cfg.WebDir)
	}
	if cfg.StaticBuildCmd != "./build-site.sh" || cfg.StaticBuildTimeout != 150*time.Second || cfg.CMSAPIURL != "http://localhost:9999" {
		t.Fatalf("static build settings = %q %s %q", cfg.StaticBuildCmd, cfg.StaticBuildTimeout, cfg.CMSAPIURL)
	}
}

func TestLoadRejectsStaticModeWithoutStaticPublisher(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_RENDER_MODE", "static")
	t.Setenv("PUBLISHERS", "cache")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded in static mode without the static publisher")
	}
}

func TestLoadRejectsUnknownRenderMode(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_RENDER_MODE", "hybrid")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with an unknown SITE_RENDER_MODE")
	}
}

func TestLoadParsesPublicAPISettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("SITE_URL", "https://www.example.test")
	t.Setenv("PUBLIC_API_RATE", "12")
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/8, 192.168.1.1/32")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SiteURL != "https://www.example.test" || cfg.PublicAPIRate != 12 {
		t.Fatalf("public API settings = %q %d", cfg.SiteURL, cfg.PublicAPIRate)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0] != "10.0.0.0/8" || cfg.TrustedProxies[1] != "192.168.1.1/32" {
		t.Fatalf("trusted proxies = %#v", cfg.TrustedProxies)
	}
}

func TestLoadRejectsInvalidPublicAPISettings(t *testing.T) {
	for name, env := range map[string]string{
		"SITE_URL":        "not-a-url",
		"PUBLIC_API_RATE": "-1",
		"TRUSTED_PROXIES": "10.0.0.1",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv(name, env)
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with %s=%q", name, env)
			}
		})
	}
}

func TestLoadS3Settings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("MEDIA_DRIVER", "s3")
	t.Setenv("MEDIA_S3_ENDPOINT", "https://account.r2.cloudflarestorage.com")
	t.Setenv("MEDIA_S3_REGION", "auto")
	t.Setenv("MEDIA_S3_BUCKET", "media-prod")
	t.Setenv("MEDIA_S3_PREFIX", "site")
	t.Setenv("MEDIA_S3_ACCESS_KEY_ID", "key")
	t.Setenv("MEDIA_S3_SECRET_ACCESS_KEY", "secret")
	t.Setenv("MEDIA_S3_PATH_STYLE", "true")
	t.Setenv("MEDIA_PUBLIC_URL", "https://media.example.com/base")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MediaDriver != "s3" || cfg.MediaS3Bucket != "media-prod" || cfg.MediaS3Prefix != "site" || !cfg.MediaS3PathStyle || cfg.MediaPublicURL != "https://media.example.com/base" {
		t.Fatalf("s3 settings = %#v", cfg)
	}
}

func TestLoadRejectsIncompleteS3Settings(t *testing.T) {
	for _, missing := range []string{"MEDIA_S3_BUCKET", "MEDIA_S3_ACCESS_KEY_ID", "MEDIA_S3_SECRET_ACCESS_KEY"} {
		t.Run(missing, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("MEDIA_DRIVER", "s3")
			t.Setenv("MEDIA_S3_BUCKET", "media-prod")
			t.Setenv("MEDIA_S3_ACCESS_KEY_ID", "key")
			t.Setenv("MEDIA_S3_SECRET_ACCESS_KEY", "secret")
			t.Setenv(missing, "")
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded without %s", missing)
			}
		})
	}
}

func TestLoadRejectsInvalidS3PrefixAndPublicURL(t *testing.T) {
	base := func() {
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("MEDIA_DRIVER", "s3")
		t.Setenv("MEDIA_S3_BUCKET", "media-prod")
		t.Setenv("MEDIA_S3_ACCESS_KEY_ID", "key")
		t.Setenv("MEDIA_S3_SECRET_ACCESS_KEY", "secret")
	}
	base()
	t.Setenv("MEDIA_S3_PREFIX", "/media")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with a leading-slash MEDIA_S3_PREFIX")
	}
	base()
	t.Setenv("MEDIA_PUBLIC_URL", "https://media.example.com?x=1")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with a MEDIA_PUBLIC_URL query")
	}
}

func TestLoadTokenMaxLifetime(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.TokenMaxLifetime != 0 {
		t.Fatalf("default TokenMaxLifetime = %v, want 0", c.TokenMaxLifetime)
	}
	t.Setenv("TOKEN_MAX_LIFETIME", "720h")
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.TokenMaxLifetime != 720*time.Hour {
		t.Fatalf("TokenMaxLifetime = %v, want 720h", c.TokenMaxLifetime)
	}
	for _, bad := range []string{"0s", "-1h", "soon", "500ns", "999ms"} {
		t.Setenv("TOKEN_MAX_LIFETIME", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("TOKEN_MAX_LIFETIME=%q: want an error", bad)
		}
	}
}

func TestLoadRejectsShortSessionEncryptionKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SESSION_ENCRYPTION_KEY", "short")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with a short SESSION_ENCRYPTION_KEY")
	}
}

func TestLoadRejectsOnlyDominantGuessableSessionEncryptionKeyPieces(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	for _, tt := range []struct {
		name string
		key  string
		load bool
	}{
		{"words around a digit run", "ci-session-key-0123456789abcdef", true},
		{"a project's own digit run", "link-check-session-key-0123456789", true},
		{"a hex key with abcdef in the middle", "9f3a7c1e5b8d42f6abcdef1937d5c8b2e4f607a1c3d5e7b9f0a2c4e6d8b0f1a3", true},
		{"a dominant character run", "0123456789abcdef", false},
		{"a dominant rising letter run", "abcdefghijklmnop", false},
		{"a dominant falling run", "fedcba9876543210", false},
		{"a dominant common word and digit run", "password7x2m9k4p", false},
		{"a dominant keyboard row", "qwertyuiopasdfgh", false},
		{"a repeated pattern", "abababababababab", false},
		{"fewer than four different characters", "aaaaaaaaaaaaaaaa", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SESSION_ENCRYPTION_KEY", tt.key)
			_, err := Load()
			if tt.load && err != nil {
				t.Fatalf("Load refused SESSION_ENCRYPTION_KEY %q: %v", tt.key, err)
			}
			if !tt.load && err == nil {
				t.Fatalf("Load accepted guessable SESSION_ENCRYPTION_KEY %q", tt.key)
			}
		})
	}
}

func TestLoadReadsSessionEncryptionKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	t.Setenv("SESSION_ENCRYPTION_KEY", "k9vW2xQ8zR4yT7uI")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SessionEncryptionKey != "k9vW2xQ8zR4yT7uI" {
		t.Fatal("SESSION_ENCRYPTION_KEY did not load")
	}
}

func TestLoadReadsTOTPEncryptionKeyAndIssuer(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("TOTP_ENCRYPTION_KEY", "k9vW2xQ8zR4yT7uI")
	t.Setenv("TOTP_ISSUER", "Example CMS")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TOTPEncryptionKey != "k9vW2xQ8zR4yT7uI" || cfg.TOTPIssuer != "Example CMS" {
		t.Fatalf("TOTP config = %q %q", cfg.TOTPEncryptionKey, cfg.TOTPIssuer)
	}
	t.Setenv("TOTP_ENCRYPTION_KEY", "short")
	if _, err := Load(); err == nil {
		t.Fatal("Load succeeded with a short TOTP_ENCRYPTION_KEY")
	}
}

func TestLoadRefusesGuessableTOTPEncryptionKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	for _, tt := range []struct {
		name string
		key  string
		load bool
	}{
		{"a random key", "k9vW2xQ8zR4yT7uI", true},
		{"unset", "", true},
		{"a rising digit run", "1234567890123456", false},
		{"a falling run", "fedcba9876543210", false},
		{"a common word", "password7x2m9k4p", false},
		{"a keyboard row", "qwertyuiopasdfgh", false},
		{"a repeated pattern", "abababababababab", false},
		{"fewer than four different characters", "aaaaaaaaaaaaaaaa", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TOTP_ENCRYPTION_KEY", tt.key)
			_, err := Load()
			if tt.load && err != nil {
				t.Fatalf("Load refused TOTP_ENCRYPTION_KEY %q: %v", tt.key, err)
			}
			if !tt.load && (err == nil || !strings.Contains(err.Error(), "TOTP_ENCRYPTION_KEY is too easy to guess")) {
				t.Fatalf("TOTP_ENCRYPTION_KEY %q: err = %v, want a refusal", tt.key, err)
			}
		})
	}
}

func TestLoadEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Environment != "production" {
		t.Fatalf("default environment = %q, want production", cfg.Environment)
	}
	t.Setenv("APP_ENV", "development")
	cfg, err = Load()
	if err != nil || cfg.Environment != "development" {
		t.Fatalf("development environment = %q, %v", cfg.Environment, err)
	}
	t.Setenv("APP_ENV", "stage")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted an unknown APP_ENV")
	}
}

func TestLoadAuditLogDays(t *testing.T) {
	t.Setenv("AUDIT_LOG_DAYS", "")
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AuditLogDays != 365 {
		t.Fatalf("default audit log days = %d, want 365", cfg.AuditLogDays)
	}
	t.Setenv("AUDIT_LOG_DAYS", "30")
	cfg, err = Load()
	if err != nil || cfg.AuditLogDays != 30 {
		t.Fatalf("audit log days = %d, %v; want 30", cfg.AuditLogDays, err)
	}
	for _, bad := range []string{"0", "-1", "1.5", "forever", "36501", "106752"} {
		t.Setenv("AUDIT_LOG_DAYS", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("AUDIT_LOG_DAYS=%q: want an error", bad)
		}
	}
}

func TestLoadSessionRetention(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_TOKEN", "1234567890123456")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SessionRetention != 90*24*time.Hour {
		t.Fatalf("default session retention = %s, want 90 days", cfg.SessionRetention)
	}
	t.Setenv("SESSION_RETENTION", "720h")
	cfg, err = Load()
	if err != nil || cfg.SessionRetention != 720*time.Hour {
		t.Fatalf("session retention = %s, %v; want 720h", cfg.SessionRetention, err)
	}
	for _, bad := range []string{"0s", "-1h", "forever"} {
		t.Setenv("SESSION_RETENTION", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("SESSION_RETENTION=%q: want an error", bad)
		}
	}
}

func TestLoadCDNPurgeSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cache,cdn")
	t.Setenv("CDN_PURGE_URL", "https://api.fastly.com/service/abc/purge")
	t.Setenv("CDN_PURGE_METHOD", "put")
	t.Setenv("CDN_PURGE_AUTH_HEADER", "Fastly-Key")
	t.Setenv("CDN_PURGE_AUTH", "purge-token")
	t.Setenv("CDN_PURGE_FIELD", "surrogate_keys")
	t.Setenv("CDN_TAG_HEADER", "Surrogate-Key")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CDNPurgeURL != "https://api.fastly.com/service/abc/purge" || cfg.CDNPurgeMethod != "PUT" ||
		cfg.CDNPurgeAuthHeader != "Fastly-Key" || cfg.CDNPurgeAuth != "purge-token" ||
		cfg.CDNPurgeField != "surrogate_keys" || cfg.CDNTagHeader != "Surrogate-Key" {
		t.Fatalf("CDN settings: method %q, auth header %q, field %q, tag header %q", cfg.CDNPurgeMethod, cfg.CDNPurgeAuthHeader, cfg.CDNPurgeField, cfg.CDNTagHeader)
	}
}

func TestLoadCDNPurgeDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cdn")
	t.Setenv("CDN_PURGE_URL", "https://api.cloudflare.com/client/v4/zones/z/purge_cache")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CDNPurgeMethod != "POST" || cfg.CDNPurgeAuthHeader != "Authorization" || cfg.CDNPurgeField != "tags" || cfg.CDNTagHeader != "Cache-Tag" {
		t.Fatalf("CDN defaults = %q %q %q %q", cfg.CDNPurgeMethod, cfg.CDNPurgeAuthHeader, cfg.CDNPurgeField, cfg.CDNTagHeader)
	}
}

func TestLoadRejectsCacheControlAsCDNTagHeader(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cdn")
	t.Setenv("CDN_PURGE_URL", "https://api.cloudflare.com/client/v4/zones/z/purge_cache")
	t.Setenv("CDN_TAG_HEADER", "cache-control")
	if _, err := Load(); err == nil || err.Error() != "CDN_TAG_HEADER must not be Cache-Control" {
		t.Fatalf("CDN_TAG_HEADER=cache-control: err = %v, want a CDN_TAG_HEADER error", err)
	}
}

func TestLoadCDNPurgeURLMode(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cache,cdn")
	t.Setenv("SITE_URL", "https://www.example.com")
	t.Setenv("CDN_PURGE_URL", "https://api.cloudflare.com/client/v4/zones/z/purge_cache")
	t.Setenv("CDN_PURGE_MODE", "urls")
	t.Setenv("CDN_PURGE_ALL_URL", "https://api.cloudflare.com/client/v4/zones/z/purge_cache")
	t.Setenv("CDN_PURGE_ALL_BODY", `{"purge_everything":true}`)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CDNPurgeMode != "urls" || cfg.CDNPurgeField != "files" || cfg.CDNPurgeBatch != 30 || cfg.CDNPurgeMaxURLs != 1000 ||
		cfg.CDNPurgeAllURL == "" || cfg.CDNPurgeAllBody != `{"purge_everything":true}` {
		t.Fatalf("URL mode settings: mode %q field %q batch %d max %d body %q", cfg.CDNPurgeMode, cfg.CDNPurgeField, cfg.CDNPurgeBatch, cfg.CDNPurgeMaxURLs, cfg.CDNPurgeAllBody)
	}
	t.Setenv("CDN_PURGE_FIELD", "urls")
	t.Setenv("CDN_PURGE_BATCH", "100")
	t.Setenv("CDN_PURGE_MAX_URLS", "50")
	if cfg, err = Load(); err != nil || cfg.CDNPurgeField != "urls" || cfg.CDNPurgeBatch != 100 || cfg.CDNPurgeMaxURLs != 50 {
		t.Fatalf("overrides: field %q batch %d max %d err %v", cfg.CDNPurgeField, cfg.CDNPurgeBatch, cfg.CDNPurgeMaxURLs, err)
	}
}

func TestLoadRejectsInvalidCDNPurgeSettings(t *testing.T) {
	cases := map[string]map[string]string{
		"missing URL":              {},
		"relative URL":             {"CDN_PURGE_URL": "/purge"},
		"GET method":               {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_METHOD": "GET"},
		"bad auth header":          {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_AUTH_HEADER": "Bad Header"},
		"bad tag header":           {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_TAG_HEADER": "Cache:Tag"},
		"auth with CRLF":           {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_AUTH": "Bearer x\r\nX-Evil: 1"},
		"unknown mode":             {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_MODE": "paths"},
		"urls without SITE_URL":    {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_MODE": "urls"},
		"urls with SITE_URL query": {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_MODE": "urls", "SITE_URL": "https://example.com/?x=1"},
		"zero batch":               {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_BATCH": "0"},
		"bad max URLs":             {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_MAX_URLS": "many"},
		"relative purge-all":       {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_ALL_URL": "/all"},
		"purge-all body not JSON":  {"CDN_PURGE_URL": "https://cdn.example/purge", "CDN_PURGE_ALL_BODY": "purge_everything"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("PUBLISHERS", "cdn")
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded with %v", env)
			}
		})
	}
}

// Anybody could sign reports with an empty or guessable secret.
func TestLoadRefusesAWeakMailWebhookSecret(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/test")
	for name, weak := range map[string][]string{
		"RESEND_WEBHOOK_SECRET":       {"whsec_", "whsec_c2hvcnQ=", "whsec_not base64", "cmVzZW5kLXdlYmhvb2stc2VjcmV0"},
		"MAILGUN_WEBHOOK_SIGNING_KEY": {"short"},
	} {
		for _, value := range weak {
			t.Setenv(name, value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) || value != "whsec_" && strings.Contains(err.Error(), value) {
				t.Errorf("Load with %s=%q = %v, want an error that names the variable and not its value", name, value, err)
			}
		}
		t.Setenv(name, " ")
		if cfg, err := Load(); err != nil || cfg.ResendWebhookSecret != "" || cfg.MailgunWebhookKey != "" {
			t.Errorf("Load with an empty %s = %v, want no secret", name, err)
		}
	}
}

func TestLoadRejectsPagesPublisherWithoutStatic(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cache,pages")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "account")
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	t.Setenv("CLOUDFLARE_PAGES_PROJECT", "site")
	t.Setenv("SITE_URL", "https://site.example")

	_, err := Load()
	if err == nil || err.Error() != "PUBLISHERS must include static when it includes pages" {
		t.Fatalf("Load error = %v, want PUBLISHERS must include static when it includes pages", err)
	}
}

func TestLoadAcceptsPagesPublisherWithStatic(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cache,static,pages")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "account")
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	t.Setenv("CLOUDFLARE_PAGES_PROJECT", "site")
	t.Setenv("SITE_URL", "https://site.example")

	if _, err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestLoadAcceptsPagesPublisherWithoutCloudflareEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLISHERS", "cache,static,pages")
	t.Setenv("SITE_URL", "https://site.example")

	if _, err := Load(); err != nil {
		t.Fatalf("Load without Cloudflare environment = %v, want the stored connection to be allowed", err)
	}
}

func TestLoadRejectsPagesPublisherWithoutARequiredSetting(t *testing.T) {
	for name, tt := range map[string]struct {
		env  map[string]string
		want string
	}{
		"account id": {env: map[string]string{"CLOUDFLARE_ACCOUNT_ID": ""}, want: "CLOUDFLARE_ACCOUNT_ID is required when PUBLISHERS includes pages"},
		"api token":  {env: map[string]string{"CLOUDFLARE_API_TOKEN": ""}, want: "CLOUDFLARE_API_TOKEN is required when PUBLISHERS includes pages"},
		"project":    {env: map[string]string{"CLOUDFLARE_PAGES_PROJECT": ""}, want: "CLOUDFLARE_PAGES_PROJECT is required when PUBLISHERS includes pages"},
		"local site": {env: map[string]string{"SITE_URL": "http://localhost:8080"}, want: "SITE_URL must be set and not be localhost when PUBLISHERS includes pages"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("PUBLISHERS", "cache,static,pages")
			t.Setenv("CLOUDFLARE_ACCOUNT_ID", "account")
			t.Setenv("CLOUDFLARE_API_TOKEN", "token")
			t.Setenv("CLOUDFLARE_PAGES_PROJECT", "site")
			t.Setenv("SITE_URL", "https://site.example")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			_, err := Load()
			if err == nil || err.Error() != tt.want {
				t.Fatalf("Load error = %v, want %s", err, tt.want)
			}
		})
	}
}

func TestLoadReadsPublicInteractiveOrigin(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_INTERACTIVE_ORIGIN", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PublicInteractiveOrigin != "" {
		t.Fatalf("PublicInteractiveOrigin default = %q, want empty", cfg.PublicInteractiveOrigin)
	}

	t.Setenv("RENDER_ORIGIN_URL", "http://127.0.0.1:4321")
	for _, valid := range []string{"https://forms.example.com", "http://localhost:8081", "https://forms.example.com:8443"} {
		t.Setenv("PUBLIC_INTERACTIVE_ORIGIN", valid)
		cfg, err = Load()
		if err != nil || cfg.PublicInteractiveOrigin != valid {
			t.Fatalf("PUBLIC_INTERACTIVE_ORIGIN %q = %q, %v; want exact value", valid, cfg.PublicInteractiveOrigin, err)
		}
	}

	for _, bad := range []string{
		"forms.example.com", "ftp://forms.example.com", "https://forms.example.com/", "https://forms.example.com/forms",
		"https://forms.example.com?q=1", "https://forms.example.com#top", "https://forms.example.com?", "https://forms.example.com#", "https://user@forms.example.com",
		"https://*.example.com", "*",
	} {
		t.Setenv("PUBLIC_INTERACTIVE_ORIGIN", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("Load accepted PUBLIC_INTERACTIVE_ORIGIN %q", bad)
		}
	}
}

func TestLoadRequiresARendererForPublicInteractiveOrigin(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_INTERACTIVE_ORIGIN", "https://forms.example.com")
	t.Setenv("RENDER_ORIGIN_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted PUBLIC_INTERACTIVE_ORIGIN without RENDER_ORIGIN_URL")
	}
	t.Setenv("RENDER_ORIGIN_URL", "http://127.0.0.1:4321")
	if _, err := Load(); err != nil {
		t.Fatalf("Load with a renderer: %v", err)
	}
}

func TestLoadReadsMonitoringAllowPrivateInProduction(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("APP_ENV", "production")
	t.Setenv("MONITORING_ALLOW_PRIVATE_ADDRESSES", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MonitoringAllowPrivate {
		t.Fatal("MonitoringAllowPrivate default = true, want false")
	}
	t.Setenv("MONITORING_ALLOW_PRIVATE_ADDRESSES", "true")
	if cfg, err = Load(); err != nil || !cfg.MonitoringAllowPrivate {
		t.Fatalf("MONITORING_ALLOW_PRIVATE_ADDRESSES=true in production loaded %v, %v", cfg.MonitoringAllowPrivate, err)
	}
	t.Setenv("MONITORING_ALLOW_PRIVATE_ADDRESSES", "perhaps")
	if _, err = Load(); err == nil {
		t.Fatal("Load succeeded with an invalid MONITORING_ALLOW_PRIVATE_ADDRESSES")
	}
}
