// Package config reads the API's settings from the environment.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gocms/api/internal/email"
	"gocms/api/internal/logging"
	"gocms/api/internal/netaccess"
)

// DeployHook is one named deploy hook read from configuration. Its URL is a
// secret and is never written to the database.
type DeployHook struct {
	Name string
	URL  logging.Secret
}

type Config struct {
	AdminNetworkAccessOff    bool
	AdminNetworkAccessRule   *netaccess.Rule
	AdminNetworkAccessSource string
	DatabaseURL              logging.Secret
	ListenAddr               string
	SiteListenAddr           string
	RenderOriginURL          string
	DeployHookURL            logging.Secret
	DeployHooks              []DeployHook
	DeployHookSecret         logging.Secret
	DeployDebounce           time.Duration
	CMSSigningKey            logging.Secret
	SessionEncryptionKey     logging.Secret
	TOTPEncryptionKey        logging.Secret
	TOTPIssuer               string
	TwoFactorEnabled         bool
	PasskeysEnabled          bool
	WebAuthnRPID             string
	WebAuthnOrigins          []string
	PageCache                string
	PageCacheMaxMB           int
	PageCacheTTL             time.Duration // zero when PAGE_CACHE_TTL is not set
	PageCacheRedisURL        logging.Secret
	Publishers               []string
	CDNPurgeURL              logging.Secret
	CDNPurgeMethod           string
	CDNPurgeAuthHeader       string
	CDNPurgeAuth             logging.Secret
	CDNPurgeField            string
	CDNTagHeader             string
	CDNPurgeMode             string
	CDNPurgeBatch            int
	CDNPurgeMaxURLs          int
	CDNPurgeAllURL           logging.Secret
	CDNPurgeAllBody          string
	CloudflareAccountID      string
	CloudflareAPIToken       logging.Secret
	CloudflarePagesProject   string
	CloudflarePagesBranch    string
	AnalyticsAPIKey          logging.Secret
	AnalyticsAPIURL          string
	MediaDriver              string
	MediaDir                 string
	MediaMaxMB               int
	BackupDir                string
	BackupInterval           time.Duration
	BackupRetention          time.Duration
	ExportDir                string
	LogArchiveDir            string
	LogArchiveDays           int
	LogRequests              logging.RequestLog
	WebhookAllowPrivate      bool
	MonitoringAllowPrivate   bool
	MediaS3Endpoint          string
	MediaS3Region            string
	MediaS3Bucket            string
	MediaS3Prefix            string
	MediaS3AccessKeyID       string
	MediaS3SecretAccessKey   logging.Secret
	MediaS3PathStyle         bool
	MediaPublicURL           string

	SiteRenderMode     string
	StaticOutputDir    string
	WebDir             string
	StaticBuildCmd     string
	StaticBuildTimeout time.Duration
	CMSAPIURL          string
	MCPPublicURL       string
	SiteURL            string
	SiteNoindex        bool

	PublicInteractiveOrigin string
	// SiteName is the renderer's fallback site name (SITE_NAME), used when a
	// language has none of its own.
	SiteName      string
	PublicAPIRate int
	// Requests a minute per client (public search) or per user; 0 is no limit.
	PublicSearchRate int
	AdminSearchRate  int
	EntrySaveRate    int
	TrustedProxies   []string
	TokenMaxLifetime time.Duration
	SessionRetention time.Duration
	AuditLogDays     int
	Environment      string
	// MailDriver is "" (no email), smtp or log.
	MailDriver   string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword logging.Secret
	SMTPTLS      string
	MailFrom     string
	// The secrets that sign a mail provider's reports about returned mail. Without
	// one, that provider's webhook answers 404.
	ResendWebhookSecret logging.Secret
	MailgunWebhookKey   logging.Secret
	AdminURL            string
	OIDC                OIDC
	GitHub              GitHub

	// SiteAISearch, SiteAIInput and SiteAITrain are the AI usage policy the
	// renderer applies while agent_settings stores no value; the admin shows them.
	SiteAISearch bool
	SiteAIInput  bool
	SiteAITrain  bool
}

// LoadPasskeyConfig reads only the passkey environment. The CLI uses it for
// commands that need no other service configuration.
func LoadPasskeyConfig() (enabled bool, rpID string, origins []string, err error) {
	if v := os.Getenv("PASSKEYS_ENABLED"); v != "" {
		enabled, err = strconv.ParseBool(v)
		if err != nil {
			return false, "", nil, errors.New("PASSKEYS_ENABLED must be a boolean")
		}
	}
	rpID = strings.TrimSpace(os.Getenv("WEBAUTHN_RP_ID"))
	if v := os.Getenv("WEBAUTHN_ORIGINS"); v != "" {
		for _, value := range strings.Split(v, ",") {
			origin := strings.TrimSuffix(strings.TrimSpace(value), "/")
			if origin != "" {
				origins = append(origins, origin)
			}
		}
	}
	for _, origin := range origins {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return false, "", nil, fmt.Errorf("WEBAUTHN_ORIGINS entry %q must be an absolute http(s) origin without credentials, path, query or fragment", origin)
		}
	}
	if enabled {
		if rpID == "" {
			return false, "", nil, errors.New("WEBAUTHN_RP_ID is required when PASSKEYS_ENABLED=true")
		}
		if len(origins) == 0 {
			return false, "", nil, errors.New("WEBAUTHN_ORIGINS is required when PASSKEYS_ENABLED=true")
		}
	}
	return enabled, rpID, origins, nil
}

func Load() (Config, error) {
	networkAccess := os.Getenv("ADMIN_NETWORK_ACCESS")
	networkAccessFile := os.Getenv("ADMIN_NETWORK_ACCESS_FILE")
	networkAccessOff := strings.TrimSpace(networkAccess) == "off"
	if !networkAccessOff && networkAccess != "" && networkAccessFile != "" {
		return Config{}, errors.New("ADMIN_NETWORK_ACCESS and ADMIN_NETWORK_ACCESS_FILE must not both be set")
	}
	c := Config{
		AdminNetworkAccessOff:  networkAccessOff,
		DatabaseURL:            logging.Secret(os.Getenv("DATABASE_URL")),
		ListenAddr:             getenv("LISTEN_ADDR", ":8795"),
		SiteListenAddr:         getenv("SITE_LISTEN_ADDR", ":8080"),
		RenderOriginURL:        getenv("RENDER_ORIGIN_URL", "http://localhost:4321"),
		DeployHookURL:          logging.Secret(os.Getenv("DEPLOY_HOOK_URL")),
		DeployHookSecret:       logging.Secret(os.Getenv("DEPLOY_HOOK_SECRET")),
		DeployDebounce:         30 * time.Second,
		CMSSigningKey:          logging.Secret(os.Getenv("CMS_SIGNING_KEY")),
		SessionEncryptionKey:   logging.Secret(os.Getenv("SESSION_ENCRYPTION_KEY")),
		TOTPEncryptionKey:      logging.Secret(os.Getenv("TOTP_ENCRYPTION_KEY")),
		TOTPIssuer:             getenv("TOTP_ISSUER", "Sill"),
		PageCache:              getenv("PAGE_CACHE", "memory"),
		PageCacheMaxMB:         256,
		PageCacheRedisURL:      logging.Secret(os.Getenv("PAGE_CACHE_REDIS_URL")),
		Publishers:             []string{"cache"},
		CDNPurgeURL:            logging.Secret(os.Getenv("CDN_PURGE_URL")),
		CDNPurgeMethod:         strings.ToUpper(getenv("CDN_PURGE_METHOD", "POST")),
		CDNPurgeAuthHeader:     getenv("CDN_PURGE_AUTH_HEADER", "Authorization"),
		CDNPurgeAuth:           logging.Secret(os.Getenv("CDN_PURGE_AUTH")),
		CDNTagHeader:           getenv("CDN_TAG_HEADER", "Cache-Tag"),
		CDNPurgeMode:           getenv("CDN_PURGE_MODE", "tags"),
		CDNPurgeMaxURLs:        1000,
		CDNPurgeAllURL:         logging.Secret(os.Getenv("CDN_PURGE_ALL_URL")),
		CDNPurgeAllBody:        os.Getenv("CDN_PURGE_ALL_BODY"),
		CloudflareAccountID:    os.Getenv("CLOUDFLARE_ACCOUNT_ID"),
		CloudflareAPIToken:     logging.Secret(os.Getenv("CLOUDFLARE_API_TOKEN")),
		CloudflarePagesProject: os.Getenv("CLOUDFLARE_PAGES_PROJECT"),
		CloudflarePagesBranch:  getenv("CLOUDFLARE_PAGES_BRANCH", "main"),
		AnalyticsAPIKey:        logging.Secret(os.Getenv("ANALYTICS_API_KEY")),
		AnalyticsAPIURL:        strings.TrimRight(getenv("ANALYTICS_API_URL", "https://plausible.io"), "/"),
		MediaDriver:            getenv("MEDIA_DRIVER", "local"),
		MediaDir:               getenv("MEDIA_DIR", "./data/media"),
		MediaMaxMB:             10,
		BackupDir:              getenv("BACKUP_DIR", "./data/backups"),
		BackupRetention:        30 * 24 * time.Hour,
		ExportDir:              getenv("EXPORT_DIR", "./data/exports"),
		LogArchiveDir:          os.Getenv("LOG_ARCHIVE_DIR"),
		LogRequests:            logging.RequestLogAll,
		MediaS3Endpoint:        os.Getenv("MEDIA_S3_ENDPOINT"),
		MediaS3Region:          os.Getenv("MEDIA_S3_REGION"),
		MediaS3Bucket:          os.Getenv("MEDIA_S3_BUCKET"),
		MediaS3Prefix:          os.Getenv("MEDIA_S3_PREFIX"),
		MediaS3AccessKeyID:     os.Getenv("MEDIA_S3_ACCESS_KEY_ID"),
		MediaS3SecretAccessKey: logging.Secret(os.Getenv("MEDIA_S3_SECRET_ACCESS_KEY")),
		MediaPublicURL:         os.Getenv("MEDIA_PUBLIC_URL"),

		SiteRenderMode:     getenv("SITE_RENDER_MODE", "live"),
		StaticOutputDir:    getenv("STATIC_OUTPUT_DIR", "./data/site"),
		WebDir:             getenv("WEB_DIR", "../web"),
		StaticBuildCmd:     getenv("STATIC_BUILD_CMD", "bun run build"),
		StaticBuildTimeout: 10 * time.Minute,
		CMSAPIURL:          getenv("CMS_API_URL", "http://localhost:8795"),
		MCPPublicURL:       os.Getenv("MCP_PUBLIC_URL"),
		SiteURL:            getenv("SITE_URL", "http://localhost:8080"),
		SiteNoindex:        os.Getenv("SITE_NOINDEX") == "1",
		SiteName:           getenv("SITE_NAME", "Sill"),
		PublicAPIRate:      120,
		PublicSearchRate:   60,
		AdminSearchRate:    120,
		EntrySaveRate:      120,
		SessionRetention:   90 * 24 * time.Hour,
		AuditLogDays:       365,
		Environment:        getenv("APP_ENV", "production"),
		MailDriver:         os.Getenv("MAIL_DRIVER"),
		SMTPHost:           os.Getenv("SMTP_HOST"),
		SMTPPort:           587,
		SMTPUsername:       os.Getenv("SMTP_USERNAME"),
		SMTPPassword:       logging.Secret(os.Getenv("SMTP_PASSWORD")),
		SMTPTLS:            getenv("SMTP_TLS", "starttls"),
		MailFrom:           os.Getenv("MAIL_FROM"),

		PublicInteractiveOrigin: os.Getenv("PUBLIC_INTERACTIVE_ORIGIN"),

		ResendWebhookSecret: logging.Secret(strings.TrimSpace(os.Getenv("RESEND_WEBHOOK_SECRET"))),
		MailgunWebhookKey:   logging.Secret(strings.TrimSpace(os.Getenv("MAILGUN_WEBHOOK_SIGNING_KEY"))),

		AdminURL: getenv("ADMIN_URL", "http://localhost:5173"),
	}
	if u, err := url.Parse(c.AnalyticsAPIURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return c, errors.New("ANALYTICS_API_URL must be an http or https URL")
	}
	if v := os.Getenv("DEPLOY_DEBOUNCE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("DEPLOY_DEBOUNCE: " + err.Error())
		}
		c.DeployDebounce = d
	}
	// Cloudflare's purge by tag takes 100 tags a request and its purge by URL
	// takes 30 URLs in a "files" list.
	c.CDNPurgeField, c.CDNPurgeBatch = getenv("CDN_PURGE_FIELD", "tags"), 100
	if c.CDNPurgeMode == "urls" {
		c.CDNPurgeField, c.CDNPurgeBatch = getenv("CDN_PURGE_FIELD", "files"), 30
	}
	for name, dst := range map[string]*int{"CDN_PURGE_BATCH": &c.CDNPurgeBatch, "CDN_PURGE_MAX_URLS": &c.CDNPurgeMaxURLs} {
		if v := os.Getenv(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return c, fmt.Errorf("%s must be a positive integer", name)
			}
			*dst = n
		}
	}
	if v := os.Getenv("PAGE_CACHE_MAX_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c, fmt.Errorf("PAGE_CACHE_MAX_MB must be a positive integer")
		}
		c.PageCacheMaxMB = n
	}
	if v := os.Getenv("PAGE_CACHE_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("PAGE_CACHE_TTL: " + err.Error())
		}
		if d < time.Second {
			return c, errors.New("PAGE_CACHE_TTL must be at least 1s")
		}
		c.PageCacheTTL = d
	}
	if v := os.Getenv("STATIC_BUILD_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("STATIC_BUILD_TIMEOUT: " + err.Error())
		}
		if d <= 0 {
			return c, errors.New("STATIC_BUILD_TIMEOUT must be positive")
		}
		c.StaticBuildTimeout = d
	}
	if v := os.Getenv("TOKEN_MAX_LIFETIME"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("TOKEN_MAX_LIFETIME: " + err.Error())
		}
		// The token query compares whole microseconds and treats 0 as "no
		// limit", so a tiny value would silently switch the limit off.
		if d < time.Second {
			return c, errors.New("TOKEN_MAX_LIFETIME must be at least 1s")
		}
		c.TokenMaxLifetime = d
	}
	if v := os.Getenv("SESSION_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("SESSION_RETENTION: " + err.Error())
		}
		if d <= 0 {
			return c, errors.New("SESSION_RETENTION must be positive")
		}
		c.SessionRetention = d
	}
	if v := os.Getenv("AUDIT_LOG_DAYS"); v != "" {
		days, err := strconv.Atoi(v)
		if err != nil {
			return c, errors.New("AUDIT_LOG_DAYS: " + err.Error())
		}
		// A hundred years; a far larger number would not fit a time.Duration.
		if days < 1 || days > 36500 {
			return c, errors.New("AUDIT_LOG_DAYS must be between 1 and 36500")
		}
		c.AuditLogDays = days
	}
	if v := os.Getenv("LOG_ARCHIVE_DAYS"); v != "" {
		days, err := strconv.Atoi(v)
		if err != nil {
			return c, errors.New("LOG_ARCHIVE_DAYS: " + err.Error())
		}
		// The same limit as AUDIT_LOG_DAYS; a far larger number would overflow the
		// date it is counted back to.
		if days < 0 || days > 36500 {
			return c, errors.New("LOG_ARCHIVE_DAYS must be between 0 (keep archives) and 36500")
		}
		c.LogArchiveDays = days
	}
	if v := os.Getenv("BACKUP_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("BACKUP_INTERVAL: " + err.Error())
		}
		if d != 0 && d < time.Hour {
			return c, errors.New("BACKUP_INTERVAL must be 0 (off) or at least 1h")
		}
		c.BackupInterval = d
	}
	if v := os.Getenv("BACKUP_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, errors.New("BACKUP_RETENTION: " + err.Error())
		}
		if d < time.Hour {
			return c, errors.New("BACKUP_RETENTION must be at least 1h")
		}
		c.BackupRetention = d
	}
	if v := os.Getenv("MEDIA_MAX_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c, errors.New("MEDIA_MAX_MB must be a positive integer")
		}
		c.MediaMaxMB = n
	}
	if v := os.Getenv("LOG_REQUESTS"); v != "" {
		if v == "problems" {
			c.LogRequests = logging.RequestLogProblems
		} else {
			enabled, err := strconv.ParseBool(v)
			if err != nil {
				return c, errors.New("LOG_REQUESTS must be true, false or problems")
			}
			if enabled {
				c.LogRequests = logging.RequestLogAll
			} else {
				c.LogRequests = logging.RequestLogNone
			}
		}
	}
	if v := os.Getenv("WEBHOOK_ALLOW_PRIVATE_ADDRESSES"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return c, errors.New("WEBHOOK_ALLOW_PRIVATE_ADDRESSES must be a boolean")
		}
		c.WebhookAllowPrivate = enabled
	}
	if v := os.Getenv("MONITORING_ALLOW_PRIVATE_ADDRESSES"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return c, errors.New("MONITORING_ALLOW_PRIVATE_ADDRESSES must be a boolean")
		}
		c.MonitoringAllowPrivate = enabled
	}
	if v := os.Getenv("TWO_FACTOR_ENABLED"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return c, errors.New("TWO_FACTOR_ENABLED must be a boolean")
		}
		c.TwoFactorEnabled = enabled
	}
	var err error
	if c.PasskeysEnabled, c.WebAuthnRPID, c.WebAuthnOrigins, err = LoadPasskeyConfig(); err != nil {
		return c, err
	}
	if v := os.Getenv("PUBLIC_API_RATE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return c, errors.New("PUBLIC_API_RATE must be a non-negative integer")
		}
		c.PublicAPIRate = n
	}
	for _, rate := range []struct {
		name string
		to   *int
	}{{"PUBLIC_SEARCH_RATE", &c.PublicSearchRate}, {"ADMIN_SEARCH_RATE", &c.AdminSearchRate}, {"ENTRY_SAVE_RATE", &c.EntrySaveRate}} {
		if v := os.Getenv(rate.name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return c, errors.New(rate.name + " must be a non-negative integer")
			}
			*rate.to = n
		}
	}
	if v := os.Getenv("TRUSTED_PROXIES"); v != "" {
		for _, proxy := range strings.Split(v, ",") {
			proxy = strings.TrimSpace(proxy)
			if proxy == "" {
				continue
			}
			if _, _, err := net.ParseCIDR(proxy); err != nil {
				return c, fmt.Errorf("TRUSTED_PROXIES entry %q must be a CIDR", proxy)
			}
			c.TrustedProxies = append(c.TrustedProxies, proxy)
		}
	}
	if !c.AdminNetworkAccessOff {
		var document []byte
		source := ""
		if networkAccessFile != "" {
			var err error
			document, err = readNetworkAccessFile(networkAccessFile)
			if err != nil {
				return c, fmt.Errorf("ADMIN_NETWORK_ACCESS_FILE: %w", err)
			}
			source = "ADMIN_NETWORK_ACCESS_FILE"
		} else if networkAccess != "" {
			document = []byte(networkAccess)
			source = "ADMIN_NETWORK_ACCESS"
		}
		if source != "" {
			trusted := make([]netip.Prefix, 0, len(c.TrustedProxies))
			for _, proxy := range c.TrustedProxies {
				prefix, err := netip.ParsePrefix(proxy)
				if err != nil {
					return c, fmt.Errorf("TRUSTED_PROXIES entry %q must be a CIDR", proxy)
				}
				trusted = append(trusted, prefix)
			}
			rule, err := netaccess.ParseRule(document, trusted)
			if err != nil {
				return c, fmt.Errorf("%s: %w", source, err)
			}
			c.AdminNetworkAccessRule = &rule
			c.AdminNetworkAccessSource = source
		}
	}
	if v := os.Getenv("MEDIA_S3_PATH_STYLE"); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return c, errors.New("MEDIA_S3_PATH_STYLE must be true or false")
		}
		c.MediaS3PathStyle = on
	}
	hooks, err := parseDeployHooks(os.Getenv("DEPLOY_HOOKS"))
	if err != nil {
		return c, err
	}
	c.DeployHooks = hooks
	if c.DeployHookURL != "" {
		if !validDeployHookURL(string(c.DeployHookURL)) {
			return c, errors.New("DEPLOY_HOOK_URL must be an absolute http(s) URL")
		}
		for _, hook := range c.DeployHooks {
			if hook.Name == "default" {
				return c, errors.New("DEPLOY_HOOKS name default conflicts with DEPLOY_HOOK_URL")
			}
		}
		c.DeployHooks = append(c.DeployHooks, DeployHook{Name: "default", URL: c.DeployHookURL})
	}
	if v := os.Getenv("PUBLISHERS"); v != "" {
		c.Publishers = nil
		for _, name := range strings.Split(v, ",") {
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "" {
				c.Publishers = append(c.Publishers, name)
			}
		}
		if len(c.Publishers) == 0 {
			return c, errors.New("PUBLISHERS must name at least one publisher")
		}
	}
	// Dropping cached pages costs next to nothing, so visitors need not wait
	// for a batch as they do for a build, a hook or a CDN's rate limit.
	if os.Getenv("DEPLOY_DEBOUNCE") == "" && len(c.DeployHooks) == 0 && !slices.ContainsFunc(c.Publishers, func(name string) bool { return name != "cache" }) {
		c.DeployDebounce = time.Second
	}
	switch c.PageCache {
	case "memory", "off":
	case "redis":
		if c.PageCacheRedisURL == "" {
			return c, errors.New("PAGE_CACHE_REDIS_URL is required when PAGE_CACHE=redis")
		}
	default:
		return c, errors.New("PAGE_CACHE must be memory, redis or off")
	}
	switch c.MediaDriver {
	case "local":
	case "s3":
		if c.MediaS3Bucket == "" {
			return c, errors.New("MEDIA_S3_BUCKET is required when MEDIA_DRIVER=s3")
		}
		if c.MediaS3AccessKeyID == "" {
			return c, errors.New("MEDIA_S3_ACCESS_KEY_ID is required when MEDIA_DRIVER=s3")
		}
		if c.MediaS3SecretAccessKey == "" {
			return c, errors.New("MEDIA_S3_SECRET_ACCESS_KEY is required when MEDIA_DRIVER=s3")
		}
		if strings.HasPrefix(c.MediaS3Prefix, "/") || strings.HasSuffix(c.MediaS3Prefix, "/") {
			return c, errors.New("MEDIA_S3_PREFIX must not have a leading or trailing slash")
		}
		if strings.Contains(c.MediaS3Endpoint, "://") {
			u, err := url.Parse(c.MediaS3Endpoint)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return c, errors.New("MEDIA_S3_ENDPOINT must be a host or an absolute http(s) URL")
			}
		}
		if c.MediaPublicURL != "" {
			u, err := url.Parse(c.MediaPublicURL)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return c, errors.New("MEDIA_PUBLIC_URL must be an absolute http(s) URL without credentials, query or fragment")
			}
		}
	default:
		return c, fmt.Errorf("unknown MEDIA_DRIVER %q (supported: local, s3)", c.MediaDriver)
	}
	for _, name := range c.Publishers {
		switch name {
		case "cache":
		case "static":
		case "pages":
			if !slices.Contains(c.Publishers, "static") {
				return c, errors.New("PUBLISHERS must include static when it includes pages")
			}
			envConnection := c.CloudflareAccountID != "" || c.CloudflareAPIToken != "" || c.CloudflarePagesProject != ""
			if envConnection && c.CloudflareAccountID == "" {
				return c, errors.New("CLOUDFLARE_ACCOUNT_ID is required when PUBLISHERS includes pages")
			}
			if envConnection && c.CloudflareAPIToken == "" {
				return c, errors.New("CLOUDFLARE_API_TOKEN is required when PUBLISHERS includes pages")
			}
			if envConnection && c.CloudflarePagesProject == "" {
				return c, errors.New("CLOUDFLARE_PAGES_PROJECT is required when PUBLISHERS includes pages")
			}
			site, err := url.Parse(c.SiteURL)
			if err != nil || site.Host == "" || strings.EqualFold(site.Hostname(), "localhost") || net.ParseIP(site.Hostname()).IsLoopback() {
				return c, errors.New("SITE_URL must be set and not be localhost when PUBLISHERS includes pages")
			}
		case "cdn":
			u, err := url.Parse(string(c.CDNPurgeURL))
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return c, errors.New("CDN_PURGE_URL must be an absolute http(s) URL when PUBLISHERS includes cdn")
			}
			switch c.CDNPurgeMethod {
			case "POST", "PUT", "PATCH", "DELETE":
			default:
				return c, errors.New("CDN_PURGE_METHOD must be POST, PUT, PATCH or DELETE")
			}
			if !isHeaderName(c.CDNPurgeAuthHeader) || !isHeaderName(c.CDNTagHeader) {
				return c, errors.New("CDN_PURGE_AUTH_HEADER and CDN_TAG_HEADER must be HTTP header names")
			}
			// The front door writes the tag header on public responses, so a
			// tag header named Cache-Control would clobber their cache control.
			if strings.EqualFold(c.CDNTagHeader, "Cache-Control") {
				return c, errors.New("CDN_TAG_HEADER must not be Cache-Control")
			}
			if strings.ContainsFunc(string(c.CDNPurgeAuth), func(r rune) bool { return r < ' ' || r == 0x7f }) {
				return c, errors.New("CDN_PURGE_AUTH must not contain control characters")
			}
			switch c.CDNPurgeMode {
			case "tags":
			case "urls":
				if os.Getenv("SITE_URL") == "" {
					return c, errors.New("SITE_URL is required when CDN_PURGE_MODE=urls")
				}
			default:
				return c, errors.New("CDN_PURGE_MODE must be tags or urls")
			}
			if c.CDNPurgeAllURL != "" {
				u, err := url.Parse(string(c.CDNPurgeAllURL))
				if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
					return c, errors.New("CDN_PURGE_ALL_URL must be an absolute http(s) URL")
				}
			}
			if c.CDNPurgeAllBody != "" && !json.Valid([]byte(c.CDNPurgeAllBody)) {
				return c, errors.New("CDN_PURGE_ALL_BODY must be JSON")
			}
		case "webhook":
			if len(c.DeployHooks) == 0 {
				return c, errors.New("DEPLOY_HOOKS or DEPLOY_HOOK_URL is required when PUBLISHERS includes webhook")
			}
			if c.DeployHookSecret == "" {
				return c, errors.New("DEPLOY_HOOK_SECRET is required when PUBLISHERS includes webhook")
			}
		default:
			return c, fmt.Errorf("unknown publisher %q", name)
		}
	}
	switch c.SiteRenderMode {
	case "live":
	case "static":
		found := false
		for _, name := range c.Publishers {
			if name == "static" {
				found = true
			}
		}
		if !found {
			return c, errors.New("PUBLISHERS must include static when SITE_RENDER_MODE=static")
		}
	default:
		return c, errors.New("SITE_RENDER_MODE must be live or static")
	}
	for _, p := range []struct {
		name     string
		fallback string
		dst      *bool
	}{
		{"SITE_AI_SEARCH", "yes", &c.SiteAISearch},
		{"SITE_AI_INPUT", "yes", &c.SiteAIInput},
		{"SITE_AI_TRAIN", "no", &c.SiteAITrain},
	} {
		// The defaults and values of web/aipolicy-env.mjs, which reads the same variables.
		switch getenv(p.name, p.fallback) {
		case "yes":
			*p.dst = true
		case "no":
			*p.dst = false
		default:
			return c, fmt.Errorf("%s must be yes or no", p.name)
		}
	}
	if c.PublicInteractiveOrigin != "" {
		if os.Getenv("RENDER_ORIGIN_URL") == "" {
			return c, errors.New("RENDER_ORIGIN_URL must be set when PUBLIC_INTERACTIVE_ORIGIN is set: the comment form is rendered by the Astro renderer")
		}
		u, err := url.Parse(c.PublicInteractiveOrigin)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || strings.ContainsAny(c.PublicInteractiveOrigin, "?#*") {
			return c, errors.New("PUBLIC_INTERACTIVE_ORIGIN must be an absolute http(s) origin without credentials, path, query or fragment")
		}
	}
	siteURL, err := url.Parse(c.SiteURL)
	if err != nil || siteURL.Host == "" || (siteURL.Scheme != "http" && siteURL.Scheme != "https") {
		return c, errors.New("SITE_URL must be an absolute http(s) URL")
	}
	// Page addresses are SITE_URL with a path appended, which would land in the query or fragment.
	if strings.ContainsAny(c.SiteURL, "?#") {
		return c, errors.New("SITE_URL must have no query or fragment")
	}
	if c.MCPPublicURL != "" {
		mcpURL, err := url.Parse(c.MCPPublicURL)
		if err != nil || mcpURL.Host == "" || (mcpURL.Scheme != "http" && mcpURL.Scheme != "https") {
			return c, errors.New("MCP_PUBLIC_URL must be an absolute http(s) URL")
		}
	}
	switch c.Environment {
	case "production", "development":
	default:
		return c, errors.New("APP_ENV must be production or development")
	}
	if v := os.Getenv("SMTP_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 || n > 65535 {
			return c, errors.New("SMTP_PORT must be a port number")
		}
		c.SMTPPort = n
	}
	switch c.MailDriver {
	case "":
	case "log":
		if c.Environment != "development" {
			return c, errors.New("MAIL_DRIVER=log requires APP_ENV=development")
		}
	case "smtp":
		if c.SMTPHost == "" {
			return c, errors.New("SMTP_HOST is required when MAIL_DRIVER=smtp")
		}
		if c.SMTPTLS != "starttls" && c.SMTPTLS != "tls" {
			return c, errors.New("SMTP_TLS must be starttls or tls")
		}
	default:
		return c, fmt.Errorf("unknown MAIL_DRIVER %q (supported: smtp, log)", c.MailDriver)
	}
	if c.MailDriver != "" {
		a, err := mail.ParseAddress(c.MailFrom)
		if err != nil || strings.ContainsAny(c.MailFrom, "\r\n") || a.Address == "" {
			return c, fmt.Errorf("MAIL_FROM must be an email address when MAIL_DRIVER=%s", c.MailDriver)
		}
		if !email.FromLineFits(*a) {
			return c, errors.New("MAIL_FROM makes a From line over the 998 bytes that mail allows; use a shorter name")
		}
		if c.Environment == "production" && os.Getenv("ADMIN_URL") == "" {
			return c, fmt.Errorf("ADMIN_URL is required when MAIL_DRIVER=%s in production", c.MailDriver)
		}
	}
	if c.ResendWebhookSecret != "" {
		if _, err := email.ResendKey(c.ResendWebhookSecret); err != nil {
			return c, fmt.Errorf("RESEND_WEBHOOK_SECRET %w", err)
		}
	}
	if c.MailgunWebhookKey != "" && len(c.MailgunWebhookKey) < 16 {
		return c, errors.New("MAILGUN_WEBHOOK_SIGNING_KEY must be the HTTP webhook signing key of your Mailgun account, at least 16 characters")
	}
	adminURL, err := url.Parse(c.AdminURL)
	if err != nil || adminURL.Host == "" || (adminURL.Scheme != "http" && adminURL.Scheme != "https") || adminURL.User != nil || adminURL.RawQuery != "" || adminURL.Fragment != "" {
		return c, errors.New("ADMIN_URL must be an absolute http(s) URL without credentials, query or fragment")
	}
	if c.OIDC, err = loadOIDC(c.AdminURL); err != nil {
		return c, err
	}
	if c.OIDC.IssuerURL != "" && c.Environment == "production" && os.Getenv("ADMIN_URL") == "" {
		return c, errors.New("ADMIN_URL is required when OIDC_ISSUER_URL is set in production")
	}
	if c.GitHub, err = loadGitHub(c.AdminURL); err != nil {
		return c, err
	}
	if c.GitHub.ClientID != "" && slices.ContainsFunc(c.OIDC.Providers, func(provider OIDCFurtherProvider) bool {
		return provider.Key == "github"
	}) {
		return c, errors.New(`OIDC_PROVIDERS key "github" conflicts with GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET; rename the OIDC_PROVIDERS key`)
	}
	if c.GitHub.ClientID != "" && c.Environment == "production" && os.Getenv("ADMIN_URL") == "" {
		return c, errors.New("ADMIN_URL is required when GITHUB_CLIENT_ID is set in production")
	}
	if c.WebhookAllowPrivate && c.Environment == "production" {
		return c, errors.New("WEBHOOK_ALLOW_PRIVATE_ADDRESSES requires APP_ENV=development")
	}
	if c.SessionEncryptionKey != "" && len(c.SessionEncryptionKey) < 16 {
		return c, errors.New("SESSION_ENCRYPTION_KEY must be at least 16 characters")
	}
	if c.SessionEncryptionKey != "" && guessableEncryptionKey(string(c.SessionEncryptionKey)) {
		return c, errors.New("SESSION_ENCRYPTION_KEY is too easy to guess; use a long random value")
	}
	if c.TOTPEncryptionKey != "" && len(c.TOTPEncryptionKey) < 16 {
		return c, errors.New("TOTP_ENCRYPTION_KEY must be at least 16 characters")
	}
	if c.TOTPEncryptionKey != "" && guessableEncryptionKey(string(c.TOTPEncryptionKey)) {
		return c, errors.New("TOTP_ENCRYPTION_KEY is too easy to guess; use a long random value")
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	return c, nil
}

// guessableEncryptionKey catches the keys a person types from a row, a repeated
// pattern or a common password. It cannot measure how random a machine-made key
// was, so it refuses only these shapes.
func guessableEncryptionKey(key string) bool {
	lower := strings.ToLower(key)
	distinct := map[rune]bool{}
	for _, r := range lower {
		distinct[r] = true
	}
	if len(distinct) < 4 {
		return true
	}
	for size := 1; size <= len(lower)/2; size++ {
		if len(lower)%size == 0 && strings.Repeat(lower[:size], len(lower)/size) == lower {
			return true
		}
	}
	up, down, longestRun := 1, 1, 1
	for i := 1; i < len(lower); i++ {
		if lower[i] == lower[i-1]+1 {
			up++
		} else {
			up = 1
		}
		if lower[i] == lower[i-1]-1 {
			down++
		} else {
			down = 1
		}
		longestRun = max(longestRun, up, down)
	}
	if longestRun*2 >= len(lower) {
		return true
	}
	for _, row := range []string{"qwertyuiop", "asdfghjkl", "zxcvbnm", "poiuytrewq", "lkjhgfdsa", "mnbvcxz"} {
		run := 1
		for i := 1; i < len(lower); i++ {
			before, after := strings.IndexByte(row, lower[i-1]), strings.IndexByte(row, lower[i])
			if before >= 0 && after == before+1 {
				run++
			} else {
				run = 1
			}
			if run*2 >= len(lower) {
				return true
			}
		}
	}
	return slices.ContainsFunc([]string{"password", "qwerty", "letmein", "changeme", "secret"}, func(word string) bool {
		return len(word)*2 >= len(lower) && strings.Contains(lower, word)
	})
}

// CheckPrivateDirs compares the backup and log archive directories with the
// directories served to anyone. Symlinks are resolved for the comparison, and
// the error names the setting whose path cannot be resolved.
func (c Config) CheckPrivateDirs() error {
	served, err := c.servedDirs()
	if err != nil {
		return err
	}
	// The files are written to this directory below BACKUP_DIR (see backups.backupKey).
	backups, err := locate("BACKUP_DIR", filepath.Join(c.BackupDir, "backups"))
	if err != nil {
		return err
	}
	for _, public := range served {
		if backups.within(public) {
			return errors.New("BACKUP_DIR and its backups directory must not be inside MEDIA_DIR, STATIC_OUTPUT_DIR or WEB_DIR, which are served publicly")
		}
	}
	if c.LogArchiveDir != "" {
		archive, err := locate("LOG_ARCHIVE_DIR", c.LogArchiveDir)
		if err != nil {
			return err
		}
		for _, public := range served {
			// A parent is refused too: the archive directory becomes private, which
			// would close the served directory to a separate web server.
			if archive.within(public) || public.within(archive) {
				return errors.New("LOG_ARCHIVE_DIR must not overlap MEDIA_DIR, STATIC_OUTPUT_DIR or WEB_DIR, which are served publicly")
			}
		}
	}
	return nil
}

var deployHookName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func parseDeployHooks(value string) ([]DeployHook, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	hooks := []DeployHook{}
	seen := map[string]bool{}
	for i, entry := range strings.Split(value, ",") {
		name, rawURL, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || strings.TrimSpace(rawURL) == "" {
			return nil, fmt.Errorf("DEPLOY_HOOKS entry %d must be name=url", i+1)
		}
		if !deployHookName.MatchString(name) {
			return nil, fmt.Errorf("DEPLOY_HOOKS entry %d has an invalid name", i+1)
		}
		if seen[name] {
			return nil, fmt.Errorf("DEPLOY_HOOKS name %q is repeated", name)
		}
		rawURL = strings.TrimSpace(rawURL)
		if !validDeployHookURL(rawURL) {
			return nil, fmt.Errorf("DEPLOY_HOOKS entry %d must be an absolute http(s) URL", i+1)
		}
		seen[name] = true
		hooks = append(hooks, DeployHook{Name: name, URL: logging.Secret(rawURL)})
	}
	return hooks, nil
}

func validDeployHookURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
}

// isHeaderName accepts letters, digits and hyphens, which covers every CDN
// purge and tag header in use.
func isHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// CheckExportDir creates the directory export files are written to
// (EXPORT_DIR/objectPrefix), the local media directory and, with the static
// publisher, the static output directory, then refuses an export directory
// that overlaps either of the other two or WEB_DIR: they are served to
// anyone, and exports can hold drafts and private entries. Symlinks are
// resolved for the comparison, so creating the directories first is what
// makes a link to a missing target resolvable or an error. Without the static
// publisher nothing is written to or served from the static output directory,
// so it is skipped when it does not exist. Any other error, such as a parent
// that can't be entered, is returned.
func (c Config) CheckExportDir(objectPrefix string) error {
	objects, err := createdDir("EXPORT_DIR", filepath.Join(c.ExportDir, objectPrefix))
	if err != nil {
		return err
	}
	var public []struct{ name, dir string }
	_, err = os.Stat(c.StaticOutputDir)
	missing := errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	if !missing || slices.Contains(c.Publishers, "static") {
		public = append(public, struct{ name, dir string }{"STATIC_OUTPUT_DIR", c.StaticOutputDir})
	}
	if c.MediaDriver == "local" {
		public = append(public, struct{ name, dir string }{"MEDIA_DIR", c.MediaDir})
	}
	if c.WebDir != "" {
		web, err := locate("WEB_DIR", c.WebDir)
		if err != nil {
			return err
		}
		if objects.within(web) || web.within(objects) {
			return errors.New("EXPORT_DIR must not overlap WEB_DIR, which is served publicly")
		}
	}
	for _, p := range public {
		dir, err := createdDir(p.name, p.dir)
		if err != nil {
			return err
		}
		if objects.within(dir) || dir.within(objects) {
			return fmt.Errorf("EXPORT_DIR must not overlap %s, which is served publicly", p.name)
		}
	}
	return nil
}

// servedDirs returns the directories that are served to anyone.
func (c Config) servedDirs() ([]location, error) {
	dirs := []struct{ name, dir string }{{"STATIC_OUTPUT_DIR", c.StaticOutputDir}, {"WEB_DIR", c.WebDir}}
	if c.MediaDriver == "local" {
		dirs = append(dirs, struct{ name, dir string }{"MEDIA_DIR", c.MediaDir})
	}
	var out []location
	for _, d := range dirs {
		if d.dir == "" {
			continue
		}
		l, err := locate(d.name, d.dir)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// location is where a directory setting leads: the directory itself with every
// symlink resolved, then each directory and link passed on the way there.
type location []string

// locate finds the directory of the named setting, which may not exist yet.
func locate(name, dir string) (location, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	// This refuses link loops, so the walk below ends.
	real, err := resolvedPath(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	const sep = string(filepath.Separator)
	l := location{real}
	at := filepath.VolumeName(path) + sep
	rest := strings.Split(strings.TrimPrefix(path, at), sep)
	for len(rest) > 0 {
		next := filepath.Join(at, rest[0])
		rest = rest[1:]
		l = append(l, next)
		target, err := os.Readlink(next)
		if err != nil {
			// Not a link, or not created yet.
			at = next
			continue
		}
		if filepath.IsAbs(target) {
			at = filepath.VolumeName(target) + sep
			target = strings.TrimPrefix(target, at)
		}
		rest = append(strings.Split(target, sep), rest...)
	}
	return l, nil
}

func createdDir(name, dir string) (location, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return locate(name, dir)
}

// within reports whether l is root or below it. A link inside root counts even
// when it leads out of root, because a server that serves root follows it.
func (l location) within(root location) bool {
	return slices.ContainsFunc(l, func(dir string) bool { return within(dir, root[0]) })
}

// resolvedPath returns p as an absolute path with every symlink resolved. The
// part of p that does not exist yet is kept as written. A link to a missing
// target is an error, because where it will lead is not known.
func resolvedPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	missing := ""
	for {
		real, err := filepath.EvalSymlinks(abs)
		if err == nil {
			return filepath.Join(real, missing), nil
		}
		if _, statErr := os.Lstat(abs); !errors.Is(statErr, os.ErrNotExist) {
			return "", err
		}
		missing = filepath.Join(filepath.Base(abs), missing)
		abs = filepath.Dir(abs)
	}
}

// within reports whether dir is root or below it. Letter case is ignored: some
// disks do, and the directories may not exist yet.
func within(dir, root string) bool {
	rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readNetworkAccessFile stops one byte past the limit, which ParseRule refuses,
// so a wrong path to a huge file can't fill the memory.
func readNetworkAccessFile(name string) ([]byte, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, netaccess.MaxDocumentBytes+1))
}
