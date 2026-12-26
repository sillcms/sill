package sitecache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
)

// NotifyChannel carries cache purge broadcasts to every front-door instance.
const NotifyChannel = deploy.PurgeChannel

const maxNotifyPayloadBytes = 7000 // PostgreSQL's hard limit is 8000 bytes.

type purgeMessage struct {
	Tags       []string `json:"tags"`
	Generation uint64   `json:"generation,omitempty"`
}

// CachePublisher is the "cache" publisher driver. It only broadcasts; every
// instance's NotifyListener applies the purge to its own store, including the
// instance that sent the notification.
type CachePublisher struct {
	Pool    *pgxpool.Pool
	Channel string
}

func (p CachePublisher) Publish(ctx context.Context, event deploy.PublishEvent) error {
	channel := p.Channel
	if channel == "" {
		channel = NotifyChannel
	}
	var generation uint64
	var err error
	if event.PathsOnly() {
		generation, err = deploy.LatestPurgeGeneration(ctx, p.Pool)
	} else {
		// A republish records no content tag, so without this row a server that
		// missed the broadcast would not know the public API was purged.
		generation, err = deploy.RecordPurge(ctx, p.Pool, publicAPITag)
	}
	if err != nil {
		return err
	}
	return NotifyPurgeAtGeneration(ctx, p.Pool, channel, EventTags(event), generation)
}

// EventTags is the set of tags event purges from the page cache: only its
// path tags for an address purge, PublishTags for any other publish.
func EventTags(event deploy.PublishEvent) []string {
	if event.PathsOnly() {
		return event.Tags
	}
	return PublishTags(event.Tags)
}

// PublishTags is the full set of tags a publish purges: the changed tags plus
// the public API, whose responses are not tagged by what they list.
func PublishTags(tags []string) []string {
	return append(append([]string(nil), tags...), publicAPITag)
}

// NotifyPurge broadcasts tag purges without a durable generation. Tests and
// administrative callers use it for stores that do not share one generation
// sequence; CachePublisher uses NotifyPurgeAtGeneration.
func NotifyPurge(ctx context.Context, pool *pgxpool.Pool, channel string, tags []string) error {
	return NotifyPurgeAtGeneration(ctx, pool, channel, tags, 0)
}

// NotifyPurgeAtGeneration broadcasts tag purges at a durable generation. Tags
// are batched, but every payload stays well below PostgreSQL's NOTIFY payload
// limit.
func NotifyPurgeAtGeneration(ctx context.Context, pool *pgxpool.Pool, channel string, tags []string, generation uint64) error {
	if len(tags) == 0 {
		return nil
	}
	tags = uniqueStrings(tags)
	for _, batch := range tagBatches(tags) {
		payload, err := json.Marshal(purgeMessage{Tags: batch, Generation: generation})
		if err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, string(payload)); err != nil {
			return err
		}
	}
	return nil
}

func tagBatches(tags []string) [][]string {
	var batches [][]string
	batch := []string{}
	for _, tag := range tags {
		candidate := append(append([]string{}, batch...), tag)
		payload, _ := json.Marshal(purgeMessage{Tags: candidate})
		if len(batch) > 0 && len(payload) > maxNotifyPayloadBytes {
			batches = append(batches, batch)
			batch = []string{tag}
		} else {
			batch = candidate
		}
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
}

// RedirectReloader is implemented by RedirectCache.
type RedirectReloader interface {
	Reload(ctx context.Context) error
}

// NotifyListener listens on the PostgreSQL purge channel and applies every
// broadcast to this instance's store.
type NotifyListener struct {
	Pool      *pgxpool.Pool
	Store     Store
	Channel   string
	Redirects RedirectReloader
	// Settings is reloaded on every purge notification, before the pages.
	Settings RedirectReloader
	// OnSettingsChange runs when a settings-change broadcast arrives and after
	// every connect, the first included, before Settings is reloaded.
	OnSettingsChange func()
	// PurgeGate is the front door's in-memory barrier for a shared store with
	// durable generations. It is nil on the memory driver path.
	PurgeGate *PurgeGate
	OnError   func(error)
	// CheckInterval is how often the listener looks for purges it did not hear;
	// zero means a minute.
	CheckInterval time.Duration

	listened           bool
	reconciledFailures uint64
	// checked is the newest durable generation the last check read, and heard
	// the generation of each tag broadcast since then.
	checked uint64
	heard   map[string]uint64
}

func (l *NotifyListener) Run(ctx context.Context) error {
	for {
		err := l.runOnce(ctx)
		if l.PurgeGate != nil {
			// A dropped LISTEN connection can have missed notifications, so the
			// shared store stays closed to hits until the next reconciliation.
			l.PurgeGate.block()
		}
		if ctx.Err() != nil {
			return err
		}
		// PostgreSQL connections can drop on failovers and deploys. Cache
		// invalidation is critical, so keep listening instead of silently
		// turning this instance into a permanently stale cache.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (l *NotifyListener) runOnce(ctx context.Context) error {
	channel := l.Channel
	if channel == "" {
		channel = NotifyChannel
	}
	applier, durable := l.generationApplier()
	conn, err := l.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `LISTEN `+pgx.Identifier{channel}.Sanitize()); err != nil {
		return err
	}
	if durable {
		l.PurgeGate.block()
	}
	// Notifications sent while the connection was down are lost, so settings
	// reload after every reconnect. The first connect reloads none: the cache
	// was loaded at startup. What OnSettingsChange clears may have been filled
	// between startup and this connect, so that runs every time.
	if l.listened {
		l.settingsChanged(ctx)
	} else if l.OnSettingsChange != nil {
		l.OnSettingsChange()
	}
	l.listened = true
	if durable {
		if err := l.reconcileDurableWithRetry(ctx, applier); err != nil {
			return err
		}
	}
	interval := l.CheckInterval
	if interval <= 0 {
		interval = time.Minute
	}
	nextCheck := time.Now()
	for {
		if durable && l.redisRecoveryNeeded() {
			if err := l.reconcileDurableWithRetry(ctx, applier); err != nil {
				return err
			}
			continue
		}
		var message purgeMessage
		if wait := time.Until(nextCheck); wait <= 0 {
			if message, err = l.missedPurges(ctx); err != nil {
				return err
			}
			nextCheck = time.Now().Add(interval)
			if len(message.Tags) == 0 {
				continue
			}
		} else {
			if durable {
				wait = min(wait, redisReconcilePoll)
			}
			notification, err := waitForPurgeNotification(ctx, conn.Conn(), wait)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
					continue
				}
				return err
			}
			if notification.Payload == deploy.SettingsChanged {
				l.settingsChanged(ctx)
				continue
			}
			if err := json.Unmarshal([]byte(notification.Payload), &message); err != nil {
				continue // a malformed payload is not a reason to stop invalidating content
			}
			l.noteHeard(message)
		}
		if durable && message.Generation > 0 {
			l.requirePurged(message.Tags, message.Generation)
		}
		// Settings reload before the purge: a page rendered between the two
		// would otherwise be cached with the old settings.
		l.reloadSettings(ctx)
		if durable && message.Generation > 0 {
			err = l.purgeDurableWithRetry(ctx, applier, message.Tags, message.Generation)
		} else {
			err = purgeWithRetry(ctx, l.Store, message.Tags, l.OnError)
		}
		if err != nil {
			return err
		}
		if l.Redirects != nil && reloadsRedirects(message.Tags) {
			if err := l.Redirects.Reload(ctx); err != nil && !errors.Is(err, context.Canceled) && l.OnError != nil {
				l.OnError(err)
			}
		}
	}
}

func (l *NotifyListener) settingsChanged(ctx context.Context) {
	if l.OnSettingsChange != nil {
		l.OnSettingsChange()
	}
	l.reloadSettings(ctx)
}

func (l *NotifyListener) reloadSettings(ctx context.Context) {
	if l.Settings == nil {
		return
	}
	if err := reloadWithRetry(ctx, l.Settings); err != nil && !errors.Is(err, context.Canceled) && l.OnError != nil {
		l.OnError(err)
	}
}

func (l *NotifyListener) noteHeard(message purgeMessage) {
	if l.heard == nil {
		l.heard = map[string]uint64{}
	}
	for _, tag := range message.Tags {
		l.heard[tag] = max(l.heard[tag], message.Generation)
	}
}

// missedPurges returns the purges PostgreSQL has recorded since the last check
// that no broadcast delivered. A connection can die without an error, and a
// broadcast sent meanwhile is lost; pages stay fresh for hours, so this check
// is what bounds how long an old one can show. A purge still waiting for its
// publish counts as missed too: its change is committed, and dropping the pages
// twice only renders them once more.
func (l *NotifyListener) missedPurges(ctx context.Context) (purgeMessage, error) {
	generations, err := deploy.ReadPurgeGenerations(ctx, l.Pool)
	if err != nil {
		return purgeMessage{}, err
	}
	var missed purgeMessage
	oldest := uint64(purgeGateBlocked)
	for _, g := range generations {
		missed.Generation = max(missed.Generation, g.Generation)
		oldest = min(oldest, g.Generation)
		if g.Generation > l.checked && l.heard[g.Tag] < g.Generation {
			missed.Tags = append(missed.Tags, g.Tag)
		}
	}
	if len(generations) >= deploy.PurgeGenerationsKept && oldest > l.checked {
		// Rows newer than the last check may have been pruned.
		missed.Tags = append(missed.Tags, "site")
	}
	if slices.ContainsFunc(missed.Tags, purgesPublicAPI) {
		missed.Tags = append(missed.Tags, publicAPITag)
	}
	l.checked = missed.Generation
	clear(l.heard)
	return missed, nil
}

type purgeGenerationApplier interface {
	applyPurgeGenerations(context.Context, []deploy.PurgeGeneration) error
}

type failureCounter interface {
	failureCount() uint64
}

func (l *NotifyListener) generationApplier() (purgeGenerationApplier, bool) {
	if l.PurgeGate == nil {
		return nil, false
	}
	applier, ok := l.Store.(purgeGenerationApplier)
	return applier, ok
}

func (l *NotifyListener) failureCount() uint64 {
	counter, ok := l.Store.(failureCounter)
	if !ok {
		return 0
	}
	return counter.failureCount()
}

func (l *NotifyListener) redisRecoveryNeeded() bool {
	counter, ok := l.Store.(failureCounter)
	if !ok {
		return false
	}
	return counter.failureCount() != l.reconciledFailures || l.PurgeGate.minimum() == purgeGateBlocked
}

// requirePurged raises the gate for a purge of tags at generation.
func (l *NotifyListener) requirePurged(tags []string, generation uint64) {
	if slices.ContainsFunc(tags, purgesPublicAPI) {
		l.PurgeGate.requirePublicAPI(generation)
	}
	l.PurgeGate.require(generation)
}

// purgesPublicAPI reports whether a purge of tag also purges the public API:
// every tag does except a page address's.
func purgesPublicAPI(tag string) bool {
	return !strings.HasPrefix(tag, deploy.PathTagPrefix)
}

// publicAPIGeneration returns the generation at which the public API was last
// purged. It reads every content tag's row, not only the public API's own: a
// server of an older version records content changes without moving that row.
// When address purges have pushed every such row out of the pruned table, the
// oldest row left is the bound, since pruning drops the oldest rows first. A
// table smaller than a prune leaves has lost no row: without a content tag in
// it, nothing has purged the public API yet and the result is zero.
func publicAPIGeneration(generations []deploy.PurgeGeneration) uint64 {
	var newest, oldest uint64
	for _, generation := range generations {
		if purgesPublicAPI(generation.Tag) {
			newest = max(newest, generation.Generation)
		}
		if oldest == 0 || generation.Generation < oldest {
			oldest = generation.Generation
		}
	}
	if newest == 0 && len(generations) >= deploy.PurgeGenerationsKept {
		return oldest
	}
	return newest
}

var errRedisChangedDuringPurge = errors.New("redis failed while purge generations were applied")

// purgeDurableWithRetry applies one broadcast at its durable generation. The
// gate is raised before the first attempt; while it is high, the front door
// cannot serve a render that started before the publish as fresh.
func (l *NotifyListener) purgeDurableWithRetry(ctx context.Context, applier purgeGenerationApplier, tags []string, generation uint64) error {
	l.requirePurged(tags, generation)
	purges := make([]deploy.PurgeGeneration, 0, len(tags))
	for _, tag := range tags {
		purges = append(purges, deploy.PurgeGeneration{Tag: tag, Generation: generation})
	}
	for attempt := 0; ; attempt++ {
		if l.redisRecoveryNeeded() {
			return l.reconcileDurableWithRetry(ctx, applier)
		}
		failures := l.failureCount()
		err := applier.applyPurgeGenerations(ctx, purges)
		if err == nil && l.failureCount() != failures {
			err = errRedisChangedDuringPurge
		}
		if err == nil {
			err = l.trustIfRedisStable(failures, generation)
			if err == nil {
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.PurgeGate.block()
		if attempt == 0 && l.OnError != nil {
			l.OnError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(purgeRetryWaits[min(attempt, len(purgeRetryWaits)-1)]):
		}
	}
}

// reconcileDurableWithRetry reapplies every durable purge generation. It is
// the recovery path after startup, a LISTEN reconnect or a Redis failure,
// because either one can have missed an invalidation that PostgreSQL did keep.
func (l *NotifyListener) reconcileDurableWithRetry(ctx context.Context, applier purgeGenerationApplier) error {
	l.PurgeGate.block()
	for attempt := 0; ; attempt++ {
		err := l.reconcileDurable(ctx, applier)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		l.PurgeGate.block()
		if attempt == 0 && l.OnError != nil {
			l.OnError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(purgeRetryWaits[min(attempt, len(purgeRetryWaits)-1)]):
		}
	}
}

func (l *NotifyListener) reconcileDurable(ctx context.Context, applier purgeGenerationApplier) error {
	failures := l.failureCount()
	// The store only holds generations PostgreSQL has committed, so it is ahead
	// only after the database was replaced by an older copy. Every cached page
	// is then from before that.
	seen, err := l.Store.Generation(ctx)
	if err != nil {
		return fmt.Errorf("read the store's purge generation: %w", err)
	}
	if err := deploy.RaisePurgeGeneration(ctx, l.Pool, seen, "site"); err != nil {
		return err
	}
	generations, err := deploy.ReadPurgeGenerations(ctx, l.Pool)
	if err != nil {
		return err
	}
	var newest uint64
	for _, generation := range generations {
		newest = max(newest, generation.Generation)
	}
	// The store keeps the newest generation of a tag, so the table's own public
	// API row, when it has one, does not lower this.
	publicAPI := publicAPIGeneration(generations)
	if publicAPI > 0 {
		generations = append(generations, deploy.PurgeGeneration{Tag: publicAPITag, Generation: publicAPI})
	}
	if err := applier.applyPurgeGenerations(ctx, generations); err != nil {
		return fmt.Errorf("apply durable purge generations: %w", err)
	}
	if l.failureCount() != failures {
		return errRedisChangedDuringPurge
	}
	l.PurgeGate.requirePublicAPI(publicAPI)
	if err := l.trustIfRedisStable(failures, newest); err != nil {
		return err
	}
	l.reconciledFailures = failures
	l.checked = newest
	return nil
}

// trustIfRedisStable rechecks the failure count after opening the gate: the
// count is incremented before a failure closes the gate, so a count that still
// matches cannot have been overwritten by the opening store.
func (l *NotifyListener) trustIfRedisStable(failures, generation uint64) error {
	l.PurgeGate.trust(generation)
	if l.failureCount() != failures {
		l.PurgeGate.block()
		return errRedisChangedDuringPurge
	}
	return nil
}

// redisReconcilePoll bounds how long a Redis failure reported outside the
// listener (usually by a front-door read) waits for the next reconciliation.
const redisReconcilePoll = time.Second

func waitForPurgeNotification(ctx context.Context, conn *pgx.Conn, wait time.Duration) (*pgconn.Notification, error) {
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return conn.WaitForNotification(waitCtx)
}

// purgeRetryWaits space out retries of a failed purge; the last one repeats.
var purgeRetryWaits = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second}

// purgeWithRetry runs the purge until it succeeds or ctx ends. A notification
// is delivered once, so giving up on a purge that failed (a shared cache server
// that is down) would leave its pages fresh once the server is back. Later
// notifications wait in the PostgreSQL connection meanwhile. It reports only
// the first failure of a run to onError.
func purgeWithRetry(ctx context.Context, store Store, tags []string, onError func(error)) error {
	for attempt := 0; ; attempt++ {
		err := store.PurgeTags(ctx, tags)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == 0 && onError != nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(purgeRetryWaits[min(attempt, len(purgeRetryWaits)-1)]):
		}
	}
}

func reloadsRedirects(tags []string) bool {
	for _, tag := range tags {
		if tag == "site" || tag == "redirects" {
			return true
		}
	}
	return false
}

func uniqueStrings(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// settingsReloadWaits space out retries of a failed settings reload. The purge
// still runs after the last one: skipping it would leave content stale too, and
// when the database is really down renders fail and stale-if-error serves the
// cached pages instead of caching new ones.
var settingsReloadWaits = []time.Duration{100 * time.Millisecond, 400 * time.Millisecond}

func reloadWithRetry(ctx context.Context, r RedirectReloader) error {
	err := r.Reload(ctx)
	for _, wait := range settingsReloadWaits {
		if err == nil || errors.Is(err, context.Canceled) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		err = r.Reload(ctx)
	}
	return err
}
