// Command server runs the CMS API and its background workers.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/analytics"
	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/botauth"
	"gocms/api/internal/comments"
	"gocms/api/internal/config"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/email"
	"gocms/api/internal/emailsettings"
	"gocms/api/internal/exports"
	"gocms/api/internal/globals"
	"gocms/api/internal/health"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/idempotency"
	"gocms/api/internal/importer"
	"gocms/api/internal/integrations"
	"gocms/api/internal/languages"
	"gocms/api/internal/logarchive"
	"gocms/api/internal/logging"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/metrics"
	"gocms/api/internal/model"
	"gocms/api/internal/model/types"
	monitoringconn "gocms/api/internal/monitoring"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/netaccess/gateway"
	"gocms/api/internal/netaccess/subjects"
	"gocms/api/internal/notifications"
	"gocms/api/internal/previews"
	"gocms/api/internal/redirects"
	"gocms/api/internal/releases"
	"gocms/api/internal/scheduler"
	sitesettings "gocms/api/internal/settings"
	"gocms/api/internal/sitecache"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
	"gocms/api/internal/webhooks"
)

func main() {
	_ = godotenv.Load("../.env")
	_ = godotenv.Load(".env")
	shutdown, monitoring, err := logging.Setup(logging.Config{})
	if err != nil {
		fatal("logging setup", err)
	}
	shutdownLogs = shutdown
	logTime := logFlushTime
	defer func() { flushLogs(logTime) }()
	cfg, err := loadStartupConfig()
	if err != nil {
		fatal("config", err)
	}
	contentModel := mustContentModel(types.Model())
	if err := cfg.CheckExportDir(exports.KeyPrefix); err != nil {
		fatal("export directory", err)
	}
	if err := cfg.CheckExportDir(importer.KeyPrefix); err != nil {
		fatal("export directory", err)
	}
	sessionSecret, err := sessionEncryptionSecret(cfg)
	if err != nil {
		fatal("session encryption key", err)
	}
	var twoFactorSecret string
	if cfg.TwoFactorEnabled {
		twoFactorSecret, err = twoFactorEncryptionSecret(cfg)
		if err != nil {
			fatal("two-factor encryption key", err)
		}
	}
	if cfg.SessionEncryptionKey == "" {
		slog.Warn("SESSION_ENCRYPTION_KEY is not set; generated a random development key for this process", "event", "auth.session_key_generated")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, string(cfg.DatabaseURL))
	if err != nil {
		fatal("database", err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		fatal("migrate", err)
	}
	instruments, err := metrics.New(nil)
	if err != nil {
		fatal("metrics", err)
	}
	if err := monitoring.OnMeterProvider(instruments.Rebind); err != nil {
		fatal("metrics swap registration", err)
	}
	if err := instruments.ObserveJobs(pool); err != nil {
		fatal("job metrics", err)
	}
	if err := instruments.ObservePool(pool); err != nil {
		fatal("pool metrics", err)
	}
	mediaDriver, err := newMediaDriver(cfg)
	if err != nil {
		fatal("media storage", err)
	}
	checkCtx, cancelCheck := context.WithTimeout(ctx, 5*time.Second)
	if err := mediaBucketProblem(checkCtx, mediaDriver); err != nil {
		slog.Warn("media storage bucket check failed; continuing because scoped tokens may not allow it", "event", "media.bucket_check_failed", "err", err)
	}
	cancelCheck()

	var signingKey *botauth.Key
	if cfg.CMSSigningKey != "" {
		signingKey, err = botauth.ParseKey(string(cfg.CMSSigningKey))
		if err != nil {
			fatal("bot auth signing key", err)
		}
	}
	var signer *botauth.Signer
	if signingKey != nil {
		signer, err = botauth.NewSigner(signingKey, cfg.SiteURL)
		if err != nil {
			fatal("bot auth signer", err)
		}
	}
	settings := deploySettings(cfg)
	// The hook store needs the River client so each delivery job and its deploy
	// row commit together; the deploy worker is registered after both exist.
	var settingsStore *sitesettings.Store
	staticActive := func(ctx context.Context, q deploy.RowQuerier) (bool, error) {
		mode, err := settingsStore.RenderModeFrom(ctx, q)
		return mode == sitesettings.RenderStatic, err
	}
	workers := river.NewWorkers()
	logArchiveEnabled := cfg.LogArchiveDir != ""
	var archiveStore *logarchive.Store
	if logArchiveEnabled {
		var err error
		archiveStore, err = logarchive.NewStore(pool, cfg.LogArchiveDir, cfg.LogArchiveDays, logarchive.Retention{
			AuditLog:       time.Duration(cfg.AuditLogDays) * 24 * time.Hour,
			LoginHistory:   cfg.SessionRetention,
			RedirectHits:   30 * 24 * time.Hour,
			NotFoundEvents: 30 * 24 * time.Hour,
		})
		if err != nil {
			fatal("log archive storage", err)
		}
	}
	river.AddWorker(workers, deploy.NewPruneWorker(pool))
	analyticsStore := analytics.NewStore(pool)
	river.AddWorker(workers, analytics.NewSyncWorker(analyticsStore, analytics.NewClient(cfg.AnalyticsAPIURL, cfg.AnalyticsAPIKey)))
	river.AddWorker(workers, media.NewDeletedSweepWorker(pool))
	river.AddWorker(workers, idempotency.NewCleanupWorker(pool))
	var passkeyRP string
	if cfg.PasskeysEnabled {
		passkeyRP = cfg.WebAuthnRPID
	}
	authCleanup := auth.NewCleanupWorker(pool, cfg.SessionRetention, passkeyRP)
	if logArchiveEnabled {
		authCleanup.KeepLoginHistoryForArchive()
	}
	river.AddWorker(workers, authCleanup)
	if logArchiveEnabled {
		river.AddWorker(workers, logarchive.NewWorker(archiveStore))
	} else {
		river.AddWorker(workers, audit.NewCleanupWorker(audit.NewStore(pool), time.Duration(cfg.AuditLogDays)*24*time.Hour))
	}
	webhookSecrets, err := webhooks.NewSecrets(sessionSecret)
	if err != nil {
		fatal("webhook secret key", err)
	}
	// The key generated for development ends with the process, so secrets stored
	// before sealing existed stay as they are until a key is set.
	if cfg.SessionEncryptionKey != "" {
		sealed, err := webhookSecrets.SealStored(ctx, pool)
		if err != nil {
			fatal("webhook secret seal", err)
		}
		if sealed > 0 {
			slog.Info("webhook secrets sealed", "event", "webhook.secrets_sealed", "count", sealed)
		}
	}
	river.AddWorker(workers, webhooks.NewWorker(pool, signer, webhookSecrets, cfg.WebhookAllowPrivate))
	river.AddWorker(workers, webhooks.NewCleanupWorker(pool))
	exportDriver, err := storage.NewLocal(cfg.ExportDir)
	if err != nil {
		fatal("export storage", err)
	}
	river.AddWorker(workers, exports.NewCleanupWorker(pool, exportDriver))
	mailer := newMailer(cfg)
	emailStore := emailsettings.NewStore(pool, emailsettings.Config{
		Driver: cfg.MailDriver, From: cfg.MailFrom, AdminURL: cfg.AdminURL,
		WebhookSecrets: map[string]logging.Secret{
			email.Resend.Key: cfg.ResendWebhookSecret, email.Mailgun.Key: cfg.MailgunWebhookKey,
		},
	}, mailer).WithMetrics(instruments)
	river.AddWorker(workers, emailsettings.NewCleanupWorker(pool))
	notificationStore := notifications.NewStore(pool, cfg.AdminURL)
	river.AddWorker(workers, notifications.NewTokenExpiryWorker(notificationStore))
	river.AddWorker(workers, notifications.NewDraftsDigestWorker(notificationStore))
	river.AddWorker(workers, auth.NewSignInAlertWorker(pool, notificationStore.NotifySignInAlert))
	if mailer != nil {
		river.AddWorker(workers, auth.NewEmailChangeWorker(pool, authMailer{emailStore}, cfg.AdminURL))
		river.AddWorker(workers, auth.NewPasswordResetWorker(pool, authMailer{emailStore}, cfg.AdminURL))
		river.AddWorker(workers, auth.NewInviteWorker(pool, authMailer{emailStore}, cfg.AdminURL))
		river.AddWorker(workers, auth.NewTwoFactorReminderWorker(pool, authMailer{emailStore}, cfg.AdminURL, passkeyRP))
		river.AddWorker(workers, auth.NewTwoFactorResetWorker(pool, authMailer{emailStore}, cfg.AdminURL))
		river.AddWorker(workers, auth.NewOIDCConnectedWorker(pool, authMailer{emailStore}, cfg.AdminURL))
		river.AddWorker(workers, auth.NewOIDCDisconnectedWorker(pool, authMailer{emailStore}, cfg.AdminURL))
		river.AddWorker(workers, notifications.NewMailWorker(pool, emailStore))
	}
	backupDriver, err := storage.NewLocal(cfg.BackupDir)
	if err != nil {
		fatal("backup storage", err)
	}
	periodicJobs := []*river.PeriodicJob{scheduler.PeriodicJob(), analytics.SyncPeriodicJob(), media.CleanupPeriodicJob(), media.DeletedSweepPeriodicJob(), idempotency.CleanupPeriodicJob(), auth.CleanupPeriodicJob(), exports.CleanupPeriodicJob(), backups.MaintenancePeriodicJob(), notifications.TokenExpiryPeriodicJob(), notifications.DraftsDigestPeriodicJob(), deploy.PrunePeriodicJob(), content.TrashPurgePeriodicJob(), comments.PurgePeriodicJob(), content.LinkIndexPeriodicJob(), webhooks.CleanupPeriodicJob(), emailsettings.CleanupPeriodicJob()}
	if logArchiveEnabled {
		periodicJobs = append(periodicJobs, logarchive.PeriodicJob())
	} else {
		periodicJobs = append(periodicJobs, audit.CleanupPeriodicJob())
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		PeriodicJobs: periodicJobs,
		Middleware:   instruments.JobMiddleware(),
		Queues: map[string]river.QueueConfig{
			// Email jobs use the default queue.
			river.QueueDefault:   {MaxWorkers: 2},
			"deploy":             {MaxWorkers: 1},
			deploy.HookQueue:     {MaxWorkers: 1},
			media.PurgeQueue:     {MaxWorkers: 2},
			scheduler.Queue:      {MaxWorkers: 1},
			"webhooks":           {MaxWorkers: 4},
			webhooks.ManualQueue: {MaxWorkers: 2},
			webhooks.TestQueue:   {MaxWorkers: 2},
			exports.Queue:        {MaxWorkers: 1},
			deploy.SiteZipQueue:  {MaxWorkers: 1},
			importer.Queue:       {MaxWorkers: 1},
			backups.Queue:        {MaxWorkers: 1},
			logarchive.Queue:     {MaxWorkers: 1},
		},
		Workers:                     workers,
		DiscardedJobRetentionPeriod: media.DiscardedJobRetention,
	})
	if err != nil {
		fatal("river", err)
	}
	hookConfigs := make([]deploy.HookConfig, 0, len(cfg.DeployHooks))
	for _, hook := range cfg.DeployHooks {
		hookConfigs = append(hookConfigs, deploy.HookConfig{Name: hook.Name, URL: hook.URL})
	}
	hookStore := deploy.NewHookStore(pool, jobs, hookConfigs)
	publishers := newPublishers(cfg, pool, staticActive, hookStore, mediaDriver)
	river.AddWorker(workers, deploy.NewWorker(pool, settings, publishers...).WithModel(contentModel.Manifest().ModelHash).WithMetrics(instruments))
	zipMedia := mediaDriver
	if cfg.MediaPublicURL != "" {
		zipMedia = nil
	}
	siteZips := deploy.NewSiteZipStore(pool, jobs, &deploy.StaticPublisher{
		Pool: pool, OutputDir: cfg.StaticOutputDir, WebDir: cfg.WebDir,
		BuildCmd: cfg.StaticBuildCmd, Timeout: cfg.StaticBuildTimeout,
		APIURL: cfg.CMSAPIURL, RendererOrigin: cfg.RenderOriginURL, Media: zipMedia,
	}, cfg.SiteURL)
	river.AddWorker(workers, deploy.NewSiteZipWorker(siteZips))
	river.AddWorker(workers, deploy.NewHookWorker(pool, hookConfigs, cfg.DeployHookSecret, signer).WithMetrics(instruments))
	if mailer != nil {
		notificationStore.SetEmailJobs(jobs)
	}
	notifier := deploy.NewNotifier(jobs, settings)
	entryEvents := webhooks.NewNotifier(jobs, cfg.SiteURL).WithModel(contentModel)
	river.AddWorker(workers, media.NewPurgeWorker(pool, mediaDriver, notifier))
	river.AddWorker(workers, media.NewCleanupWorker(pool, mediaDriver, notifier, jobs))
	mediaStore := media.NewStore(pool, mediaDriver, notifier, jobs)
	river.AddWorker(workers, scheduler.NewWorker(pool, notifier).WithEntryEvents(entryEvents))
	contentStore := content.NewStore(pool, notifier).WithEntryEvents(entryEvents).WithModel(contentModel)
	// Until this has run, public search leaves out entries with outdated text.
	if err := contentStore.RefreshSearchText(ctx); err != nil {
		slog.Warn("search text refresh", "event", "content.search_text_refresh_failed", "err", err)
	}
	if err := contentStore.SyncMediaFields(ctx); err != nil {
		fatal("media fields", err)
	}
	if mailer != nil {
		river.AddWorker(workers, notifications.NewDigestMailWorker(pool, contentStore, emailStore, cfg.AdminURL))
	}
	river.AddWorker(workers, content.NewTrashPurgeWorker(contentStore))
	river.AddWorker(workers, comments.NewPurgeWorker(pool))
	river.AddWorker(workers, content.NewLinkIndexWorker(contentStore))
	river.AddWorker(workers, exports.NewWorker(pool, contentStore, exportDriver, cfg.SiteURL))
	river.AddWorker(workers, importer.NewWorker(pool, exportDriver))
	termStore := terms.NewStore(pool, notifier).WithModel(contentModel)
	menuStore := menus.NewStore(pool, notifier)
	redirectStore := redirects.NewStore(pool, notifier)
	if logArchiveEnabled {
		redirectStore.KeepNotFoundEventsForArchive()
	}
	river.AddWorker(workers, importer.NewExecuteWorker(pool, exportDriver, auth.NewStore(pool), contentStore, termStore, menuStore, mediaStore, redirectStore, int64(cfg.MediaMaxMB)<<20))
	settingsStore = sitesettings.NewStore(pool, notifier).WithModel(contentModel)
	settingsStore.DefaultRenderMode = cfg.SiteRenderMode
	settingsStore.StaticBuilds = slices.Contains(cfg.Publishers, "static")
	settingsStore.AIPolicyDefault = sitesettings.AIPolicyDefault{Search: cfg.SiteAISearch, AIInput: cfg.SiteAIInput, AITrain: cfg.SiteAITrain}
	settingsStore.CDNTest = cdnConnectionTest(cfg)
	settingsStore.PageTTL = cfg.PageCacheTTL
	backupStore := backups.NewStore(pool, jobs, backupDriver, backups.Config{
		Dir: cfg.BackupDir, Interval: cfg.BackupInterval, Retention: cfg.BackupRetention,
		Media: mediaDriver, Maintenance: settingsStore,
	})
	river.AddWorker(workers, backups.NewBackupWorker(backupStore))
	river.AddWorker(workers, backups.NewRunWorker(backupStore))
	river.AddWorker(workers, backups.NewMaintenanceWorker(backupStore))
	recoverFailed := func(err error) {
		slog.Warn("backup recovery", "event", "backups.recover_failed", "err", err)
	}
	if err := backupStore.Recover(ctx); err != nil {
		recoverFailed(err)
	}
	// Started before the heartbeat, whose registration waits for the fence.
	go backupStore.KeepRecovering(ctx, backups.RecoverInterval, recoverFailed)
	// The heartbeat has its own context: it must keep running while shutdown
	// waits for writers, and its row must survive a failed shutdown.
	heartbeat, cancelHeartbeat := context.WithCancel(context.Background())
	heartbeatDone := make(chan struct{})
	if err := registerHeartbeat(ctx, backupStore.RegisterHeartbeat, 5*time.Second, 10*time.Minute); err != nil {
		fatal("server heartbeat registration", err)
	}
	go func() {
		defer close(heartbeatDone)
		if err := backupStore.Heartbeat(heartbeat, heartbeatFailed); err != nil {
			slog.Warn("server heartbeat cleanup", "event", "backups.heartbeat_cleanup_failed", "err", err)
		}
	}()
	stopHeartbeat := func() {
		cancelHeartbeat()
		<-heartbeatDone
	}
	if err := jobs.Start(ctx); err != nil {
		fatal("river start", err)
	}

	redirectCache, err := sitecache.NewRedirectCache(ctx, redirectStore)
	if err != nil {
		fatal("redirect cache", err)
	}
	var redirectLookup sitecache.RedirectLookup = redirectCache
	go redirectCache.Run(ctx, func(err error) {
		slog.Warn("redirect cache reload", "event", "cache.redirect_reload_failed", "err", err)
	})
	redirectHits := redirects.NewHitCounter(pool)
	if logArchiveEnabled {
		redirectHits.KeepDaysForArchive()
	}
	go redirectHits.Run(ctx, 30*time.Second, func(err error) {
		slog.Warn("redirect hit flush", "event", "redirects.hit_flush_failed", "err", err)
	})

	networkAccessStore := netaccess.NewStore(pool, nil)
	networkAccess := newNetworkAccessFollower(ctx, networkAccessStore, cfg)
	go func() {
		if err := networkAccess.Run(ctx); err != nil && ctx.Err() == nil {
			slog.Error("network access follower stopped", "event", "netaccess.follower_stopped", "err", err)
		}
	}()
	networkAccessCounter := netaccess.NewCounter(pool)
	go networkAccessCounter.Run(ctx, time.Minute, func(err error) {
		slog.Warn("network access count flush", "event", "netaccess.count_flush_failed", "err", err)
	})
	stopNetworkAccessCounts := func(ctx context.Context) error { return networkAccessCounter.Flush(ctx) }

	signedBots := botauth.NewSeenStore(pool)
	stopSignedBots := signedBots.Start(15*time.Second, func(err error) {
		slog.Warn("signed bot flush", "event", "botauth.seen_flush_failed", "err", err)
	})

	cacheHits := sitecache.NewHitCounter(pool)
	stopCacheHits := cacheHits.Start(time.Minute, func(err error) {
		slog.Warn("cache hit count flush", "event", "cache.hit_flush_failed", "err", err)
	})

	var publicSettings sitesettings.PublicSource = settingsStore
	// The front door reads maintenance mode and robots.txt from this cache on
	// every request, so it exists even when the page cache is off.
	settingsCache, err := sitesettings.NewCache(ctx, settingsStore)
	if err != nil {
		fatal("settings cache", err)
	}
	go settingsCache.Run(ctx, func(err error) {
		slog.Warn("settings cache reload", "event", "cache.redirect_reload_failed", "err", err)
	})
	if cfg.PageCache != "off" {
		publicSettings = settingsCache
	}

	cacheStore, err := sitecache.OpenStore(cfg.PageCache, cfg.PageCacheMaxMB, string(cfg.PageCacheRedisURL))
	if err != nil {
		fatal("page cache", err)
	}
	var purgeGate *sitecache.PurgeGate
	var cachePing health.Check
	if redisStore, ok := cacheStore.(*sitecache.RedisStore); ok {
		purgeGate = redisStore.PurgeGate()
		cachePing = redisStore.Ping
	}
	sectionStyles := &httpapi.SectionStylesCache{}
	listener := &sitecache.NotifyListener{
		Pool: pool, Store: cacheStore, Redirects: redirectCache, Settings: settingsCache, PurgeGate: purgeGate,
		OnSettingsChange: sectionStyles.Forget,
		OnError: func(err error) {
			slog.Warn("cache reload after purge", "event", "cache.redirect_reload_failed", "err", err)
		},
	}
	go func() {
		if err := listener.Run(ctx); err != nil && ctx.Err() == nil {
			slog.Error("page cache listener stopped", "event", "cache.purge_listener_stopped", "err", err)
		}
	}()

	adminEventsHub := adminevents.NewHub()
	adminEventsListener := &adminevents.Listener{
		Pool: pool,
		Hub:  adminEventsHub,
		OnError: func(err error) {
			slog.Warn("admin event listener reconnect", "event", "adminevents.listener_failed", "err", err)
		},
	}
	go func() {
		if err := adminEventsListener.Run(ctx); err != nil && ctx.Err() == nil {
			slog.Error("admin event listener stopped", "event", "adminevents.listener_stopped", "err", err)
		}
	}()

	monitoringStore, err := monitoringconn.NewStore(pool, sessionSecret, cfg.MonitoringAllowPrivate)
	if err != nil {
		fatal("monitoring connection store", err)
	}
	monitoringEnvironment := logging.EnvironmentConfiguresMonitoring()
	monitoringTransport := monitoringconn.ExportTransport(cfg.MonitoringAllowPrivate)
	var monitoringFollows func(uuid.UUID) bool
	if !monitoringEnvironment {
		follower := monitoringconn.NewFollower(monitoringStore, monitoring, monitoringTransport)
		monitoringFollows = follower.Follows
		go func() { _ = follower.Run(ctx) }()
	}

	networkGateway := gateway.NewVerifier(nil, nil, nil)
	// The front door and the API share this key in memory, so the API can tell
	// the door's own requests from direct callers.
	siteKey := sitecache.NewSiteKey()
	networkKey := sitecache.NewSiteKey()
	siteConfig := sitecache.Config{
		NetworkAccess:        networkAccess,
		NetworkAccessCounter: networkAccessCounter,
		NetworkAccessOff:     cfg.AdminNetworkAccessOff,
		NetworkGateway:       networkGateway,
		SiteKey:              siteKey,
		NetworkKey:           networkKey,
		Origin:               cfg.RenderOriginURL,
		APIOrigin:            cfg.CMSAPIURL,
		SiteURL:              cfg.SiteURL,
		MCPPublicURL:         cfg.MCPPublicURL,
		Cache:                cacheStore,
		PurgeGate:            purgeGate,
		Redirects:            redirectLookup,
		RedirectHits:         redirectHits,
		BotSeen:              signedBots,
		NotFound:             redirectStore,
		PageTTL:              cfg.PageCacheTTL,
		CDNTagHeader:         cdnTagHeader(cfg),
		CDNPurgesByURL:       slices.Contains(cfg.Publishers, "cdn") && cfg.CDNPurgeMode == "urls",
		Media:                mediaDriver,
		Noindex:              cfg.SiteNoindex,
		PublicAPIRate:        cfg.PublicAPIRate,
		PublicAPIOff:         cfg.PublicAPIRate == 0,
		TrustedProxies:       cfg.TrustedProxies,
		LogRequests:          cfg.LogRequests,
		ReadyCheck:           pool.Ping,
		MeterProvider:        logging.MeterProvider(),
		MeterProviderFollow:  monitoring.OnMeterProvider,
		Hits:                 cacheHits,
		BotAuthKey:           signingKey,
		DevRenderer:          cfg.Environment == "development",

		PublicInteractiveOrigin: cfg.PublicInteractiveOrigin,
		SiteBehavior: func(ctx context.Context) (sitecache.SiteBehavior, error) {
			p, err := settingsCache.Public(ctx)
			icon := sitecache.SiteIcon{}
			if p.SiteIcon != nil {
				icon = sitecache.SiteIcon{URL: p.SiteIcon.URL, Version: p.SiteIcon.Version}
			}
			return sitecache.SiteBehavior{
				MaintenanceMode: p.MaintenanceMode, RobotsTxt: p.RobotsTxt, SiteIcon: icon,
				Static:          p.RenderMode == sitesettings.RenderStatic,
				SearchForAgents: p.AgentSettings != nil && p.AgentSettings.Surfaces.SearchForAgents != nil && *p.AgentSettings.Surfaces.SearchForAgents,
				CacheLifetimes:  p.CacheLifetimes, LanguageRoots: p.LanguageRoots, CDNPurgeOff: p.CDNPurgeOff,
			}, err
		},
	}
	if settingsStore.StaticBuilds {
		siteConfig.StaticDir = cfg.StaticOutputDir
	}
	trustedProxies, err := sitecache.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		fatal("trusted proxies", err)
	}
	authStore := auth.NewStore(pool)
	networkAccessSubjects := subjects.New(authStore, backupStore.ReadsStopped)
	siteConfig.NetworkAccessSubjects = networkAccessSubjects
	authStore.MaxTokenLifetime = cfg.TokenMaxLifetime
	authStore.AdminURL = cfg.AdminURL
	authStore.SetSignInAlertJobs(jobs)
	if mailer != nil {
		authStore.SetEmailJobs(jobs)
	}
	if err := authStore.EnableSessionRotation(sessionSecret); err != nil {
		fatal("session encryption key", err)
	}
	if cfg.TwoFactorEnabled {
		if err := authStore.ConfigureTwoFactor(twoFactorSecret, cfg.TOTPIssuer); err != nil {
			fatal("two-factor encryption key", err)
		}
		// Sign-in opens only the labelled key, so secrets sealed before #340
		// must move before the first request.
		// https://github.com/sillcms/sill/issues/347
		resealed, unreadable, err := authStore.ResealLegacyTwoFactorSecrets(ctx)
		if err != nil {
			fatal("two-factor secret re-seal", err)
		}
		if resealed > 0 || unreadable > 0 {
			slog.Info("two-factor secrets re-sealed", "event", "auth.two_factor_resealed", "resealed", resealed, "unreadable", unreadable)
		}
	}
	if cfg.PasskeysEnabled {
		if err := authStore.ConfigurePasskeys(cfg.WebAuthnRPID, cfg.WebAuthnOrigins); err != nil {
			fatal("passkey configuration", err)
		}
	}
	if cfg.OIDC.IssuerURL != "" {
		providers := make([]auth.OIDCProviderConfig, 0, len(cfg.OIDC.Providers))
		for _, provider := range cfg.OIDC.Providers {
			providers = append(providers, auth.OIDCProviderConfig{
				Key: provider.Key,
				Config: auth.OIDCConfig{
					Name:              provider.ProviderName,
					IssuerURL:         provider.IssuerURL,
					ClientID:          provider.ClientID,
					ClientSecret:      string(provider.ClientSecret),
					CallbackURL:       provider.CallbackURL,
					AdminURL:          cfg.AdminURL,
					ReturnOrigins:     cfg.OIDC.ReturnOrigins,
					OmitSelectAccount: !provider.SelectAccount,
				},
			})
		}
		if err := authStore.ConfigureOIDCProviders(auth.OIDCConfig{
			Name:              cfg.OIDC.ProviderName,
			IssuerURL:         cfg.OIDC.IssuerURL,
			ClientID:          cfg.OIDC.ClientID,
			ClientSecret:      string(cfg.OIDC.ClientSecret),
			CallbackURL:       cfg.OIDC.CallbackURL,
			AdminURL:          cfg.AdminURL,
			ReturnOrigins:     cfg.OIDC.ReturnOrigins,
			OmitSelectAccount: !cfg.OIDC.SelectAccount,
		}, providers); err != nil {
			fatal("single sign-on configuration", err)
		}
	}
	if cfg.GitHub.ClientID != "" {
		if err := authStore.ConfigureGitHub(auth.GitHubConfig{
			ClientID:      cfg.GitHub.ClientID,
			ClientSecret:  string(cfg.GitHub.ClientSecret),
			CallbackURL:   cfg.GitHub.CallbackURL,
			AdminURL:      cfg.AdminURL,
			ReturnOrigins: cfg.OIDC.ReturnOrigins,
		}); err != nil {
			fatal("GitHub sign-in configuration", err)
		}
	}
	previewStore := previews.NewStore(pool)
	previewStore.MaxTokenLifetime = cfg.TokenMaxLifetime
	pagesProject, pagesOutputDir := "", ""
	if slices.Contains(cfg.Publishers, "pages") {
		pagesProject, pagesOutputDir = cfg.CloudflarePagesProject, cfg.StaticOutputDir
	}
	// Read once here, so no visitor request queries for it.
	commentTokens, err := commentSigner(ctx, pool, sessionSecret)
	if err != nil {
		fatal("comment form key", err)
	}
	apiDeps := httpapi.Deps{
		NetworkAccess:               networkAccess,
		NetworkAccessStore:          networkAccessStore,
		NetworkAccessCounter:        networkAccessCounter,
		NetworkAccessSubjects:       networkAccessSubjects,
		NetworkAccessOff:            cfg.AdminNetworkAccessOff,
		NetworkGateway:              networkGateway,
		Metrics:                     instruments,
		Pool:                        pool,
		Store:                       contentStore,
		ContentModel:                contentModel,
		Releases:                    releases.NewStore(pool, contentStore),
		Redirects:                   redirectStore,
		Auth:                        authStore,
		TwoFactorEnabled:            cfg.TwoFactorEnabled,
		PasskeysEnabled:             cfg.PasskeysEnabled,
		Deploys:                     notifier,
		DeployHooks:                 hookStore,
		SiteURL:                     cfg.SiteURL,
		RenderOrigin:                cfg.RenderOriginURL,
		SectionStyles:               sectionStyles,
		SiteName:                    cfg.SiteName,
		Media:                       mediaStore,
		MediaMaxBytes:               int64(cfg.MediaMaxMB) << 20,
		LogRequests:                 cfg.LogRequests,
		Menus:                       menuStore,
		Globals:                     globals.NewStore(pool, notifier),
		Terms:                       termStore,
		Webhooks:                    webhooks.NewStore(pool, jobs, webhookSecrets, cfg.WebhookAllowPrivate),
		Previews:                    previewStore,
		TrustedProxies:              trustedProxies,
		PublicSearchRate:            cfg.PublicSearchRate,
		SiteKey:                     siteKey,
		NetworkKey:                  networkKey,
		CommentTokens:               commentTokens,
		AdminSearchRate:             cfg.AdminSearchRate,
		EntrySaveRate:               cfg.EntrySaveRate,
		Settings:                    settingsStore,
		Languages:                   languages.NewStore(pool, notifier),
		Integrations:                integrations.NewStore(pool),
		Email:                       emailStore,
		Backups:                     backupStore,
		Exports:                     exports.NewStore(pool, jobs, exportDriver),
		Imports:                     importer.NewStore(pool, jobs, exportDriver),
		SiteZips:                    siteZips,
		SiteSettings:                publicSettings,
		SettingsCache:               settingsCache,
		Notifications:               notificationStore,
		Events:                      adminEventsHub,
		CachePing:                   cachePing,
		CacheOff:                    cfg.PageCache == "off",
		AnalyticsAPIKeySet:          cfg.AnalyticsAPIKey != "",
		Analytics:                   analyticsStore,
		ReadinessLocal:              cfg.Environment != "production",
		SignedBots:                  signedBots,
		CacheHits:                   cacheHits,
		CloudflarePagesProject:      pagesProject,
		CloudflarePagesOutputDir:    pagesOutputDir,
		PublishingHostEnv:           publishingHostEnvironment(cfg),
		PublishingUploadsConfigured: slices.Contains(cfg.Publishers, "static") && slices.Contains(cfg.Publishers, "pages"),
		Monitoring:                  monitoring,
		MonitoringConnections:       monitoringStore,
		MonitoringEnvironment:       monitoringEnvironment,
		MonitoringTransport:         monitoringTransport,
		MonitoringFollows:           monitoringFollows,
	}
	if hostConnections := hostConnectionsFor(cfg, pool); hostConnections != nil {
		apiDeps.HostConnections = hostConnections
	}
	app := httpapi.New(apiDeps)
	siteConfig.OAuthAPITransport = sitecache.NewInProcessAPITransport(app)
	siteApp, err := sitecache.NewApp(siteConfig)
	if err != nil {
		fatal("site front door", err)
	}
	publishModelOnListen(ctx, app, contentStore)
	if settingsStore.StaticBuilds {
		app.Hooks().OnListen(func(fiber.ListenData) error {
			if p, err := settingsCache.Public(ctx); err != nil || p.RenderMode != sitesettings.RenderStatic {
				return nil
			}
			if _, err := os.Stat(filepath.Join(cfg.StaticOutputDir, "current")); err != nil {
				if err := notifier.Trigger(ctx); err != nil {
					slog.Error("queue initial static build", "event", "deploy.queue_failed", "err", err)
				}
			}
			return nil
		})
	}

	shutdownDone := make(chan struct{})
	defer func() {
		stop()
		<-shutdownDone
	}()
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		logTime = shutDown(defaultShutdown, shutdownSteps{
			adminEvents: adminEventsHub.Close,
			api:         app.ShutdownWithContext,
			site:        siteApp.ShutdownWithContext,
			counts:      []stopFunc{stopSignedBots, stopCacheHits, stopNetworkAccessCounts},
			jobs:        jobs.Stop,
			heartbeat:   stopHeartbeat,
			storage: func() {
				_ = cacheStore.Close()
				pool.Close()
			},
		})
	}()

	go func() {
		if err := siteApp.Listen(cfg.SiteListenAddr); err != nil && ctx.Err() == nil {
			slog.Error("site front door stopped", "event", "server.stopped", "err", err)
		}
	}()
	if err := app.Listen(cfg.ListenAddr); err != nil {
		slog.Error("server stopped", "event", "server.stopped", "err", err)
	}
}

func newNetworkAccessFollower(ctx context.Context, store *netaccess.Store, cfg config.Config) *netaccess.Follower {
	if cfg.AdminNetworkAccessRule == nil {
		follower := netaccess.NewFollower(store, nil)
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := follower.Refresh(readCtx); err != nil {
			slog.WarnContext(ctx, "initial network access read failed", "event", "netaccess.initial_read_failed", "err", err)
		}
		return follower
	}
	rule := *cfg.AdminNetworkAccessRule
	slog.Info("network access rule loaded", "event", "netaccess.configuration_loaded", "source", cfg.AdminNetworkAccessSource, "mode", rule.Mode, "networks", len(rule.Networks))
	if rule.Mode == "on" && !slices.ContainsFunc(rule.Networks, func(network netaccess.Network) bool { return network.Use == "all" }) {
		slog.Warn("network access rule has no network for people", "event", "netaccess.configuration_without_people", "source", cfg.AdminNetworkAccessSource)
	}
	return netaccess.NewConfiguredFollower(store, nil, rule)
}

// mustContentModel stops the server when a declared type, field or taxonomy is
// wrong.
func mustContentModel(m *model.Model, err error) *model.Model {
	if err != nil {
		fatal("content model", err)
	}
	return m
}

// publishModelOnListen makes store's content model the published one when app
// has its port. Static builds run only on a server with the published model, so
// a server that fails while it starts must not take that over.
func publishModelOnListen(ctx context.Context, app *fiber.App, store *content.Store) {
	app.Hooks().OnListen(func(fiber.ListenData) error {
		if err := store.NoteModelChange(ctx); err != nil {
			fatal("content model", err)
		}
		go store.KeepPublishingModelChange(ctx, time.Minute, func(err error) {
			slog.WarnContext(ctx, "publish after a content model change", "event", "content.model_change_publish_failed", "err", err)
		})
		return nil
	})
}

func loadStartupConfig() (config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return cfg, err
	}
	if err := cfg.CheckPrivateDirs(); err != nil {
		return cfg, err
	}
	if cfg.Environment == "production" && os.Getenv("ADMIN_URL") == "" {
		slog.Warn("ADMIN_URL is not set; copied invite and password links point to http://localhost:5173", "event", "config.admin_url_fallback")
	}
	return cfg, nil
}

var shutdownLogs = func(context.Context) error { return nil }

// logFlushTime bounds the last log flush when no shutdown limits it further.
const logFlushTime = 5 * time.Second

func flushLogs(limit time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if err := shutdownLogs(ctx); err != nil {
		slog.Error("log shutdown", "err", err)
	}
}

// os.Exit skips deferred calls, so the OTLP batch is flushed here first.
func fatal(msg string, err error) {
	slog.Error(msg, "err", err)
	flushLogs(logFlushTime)
	exit(1)
}

var exit = os.Exit
