package sitecache

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"gocms/api/internal/deploy"
)

const (
	redisPrefix = "sill:pagecache:"
	// redisRetention is how long an entry, fresh or purged, stays in Redis
	// for stale-if-error, or until it expires when that is later. Redis's own
	// maxmemory policy bounds the size.
	redisRetention = 24 * time.Hour
	// redisPurgeLimit bounds how many tags keep a purge record. Past it the
	// oldest records are dropped and the floor rises to cover them.
	redisPurgeLimit = 100_000
	// redisOpTimeout is the whole budget of one cache call, connection wait
	// and dial included. Retries are off, so it is not per attempt.
	redisOpTimeout = 500 * time.Millisecond
	// redisPause is how long every call skips Redis after one fails, so an
	// unreachable server costs one timeout per pause, not one per call.
	redisPause = time.Second
)

// errRedisPaused is returned while calls skip Redis after a failure. The front
// door treats it like any other cache error: as a miss.
var errRedisPaused = errors.New("page cache redis is paused after a failure")

// RedisStore is the shared page cache driver: every instance pointing at one
// Redis (or Valkey) server reads and writes the same entries. Keys:
//
//	sill:pagecache:gen      purge generation high-water mark
//	sill:pagecache:purges   sorted set: tag scored by the generation of its last purge
//	sill:pagecache:floor    entries rendered before this generation count as purged
//	sill:pagecache:e:<key>  hash: d = gob-encoded Entry, g = render generation,
//	                        t = tags, one per line, p = 1 if stored purged
//
// A read compares the entry's generation with its tags' purge records, so a
// purge touches only its tags and never walks the cached pages. PostgreSQL is
// the durable source of those generations; Redis only keeps the reconciled
// copy. gen, purges and floor have no expiry, so the volatile-lru policy the
// docs ask for never evicts them; only entries, which expire, are evicted.
// The scripts span keys in different slots, so Redis Cluster is not supported.
type RedisStore struct {
	client redisClient
	// prefix is redisPrefix; integration tests give each case its own.
	prefix string
	// purgeLimit is redisPurgeLimit; tests lower it.
	purgeLimit int
	// pausedUntil is the UnixNano time until which calls skip Redis.
	pausedUntil atomic.Int64
	// failures counts real Redis call failures. The listener reconciles the
	// durable generations whenever it changes, because a failover can lose a
	// purge that Redis once acknowledged.
	failures  atomic.Uint64
	purgeGate *PurgeGate
}

// NewRedisStore builds a client for rawURL (redis:// or rediss://). It does not
// connect: an unreachable server makes every read a miss instead of stopping
// the API from starting.
func NewRedisStore(rawURL string) (*RedisStore, error) {
	options, err := redis.ParseURL(rawURL)
	if err != nil {
		// The parse error can quote the URL, password included.
		return nil, errors.New("PAGE_CACHE_REDIS_URL is not a valid redis:// or rediss:// URL")
	}
	// A slow Redis must not hold visitors: each call gets one attempt within
	// redisOpTimeout, and a failed read is a miss.
	options.ContextTimeoutEnabled = true
	options.MaxRetries = -1
	options.DialerRetries = 1
	options.DialTimeout = redisOpTimeout
	options.ReadTimeout = redisOpTimeout
	options.WriteTimeout = redisOpTimeout
	options.PoolTimeout = redisOpTimeout
	return newRedisStore(redis.NewClient(options)), nil
}

func newRedisStore(client redisClient) *RedisStore {
	return &RedisStore{client: client, prefix: redisPrefix, purgeLimit: redisPurgeLimit, purgeGate: NewPurgeGate()}
}

// redisClient is the Redis access RedisStore uses: plain GET and DEL, and Lua
// scripts through EVALSHA with EVAL as the fallback. *redis.Client implements
// it; the tests use an in-memory fake.
type redisClient interface {
	Get(ctx context.Context, key string) *redis.StringCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
	EvalSha(ctx context.Context, sha1 string, keys []string, args ...any) *redis.Cmd
	Eval(ctx context.Context, script string, keys []string, args ...any) *redis.Cmd
	Close() error
}

// redisScript is a Lua script run by its SHA1, sent in full only when the
// server does not have it cached yet.
type redisScript struct {
	src  string
	hash string
}

func newRedisScript(src string) redisScript {
	return redisScript{src: src, hash: redis.NewScript(src).Hash()}
}

func (r redisScript) run(ctx context.Context, c redisClient, keys []string, args ...any) *redis.Cmd {
	cmd := c.EvalSha(ctx, r.hash, keys, args...)
	if redis.HasErrorPrefix(cmd.Err(), "NOSCRIPT") {
		return c.Eval(ctx, r.src, keys, args...)
	}
	return cmd
}

// purgeKeys returns the generation, purge record and floor keys.
func (s *RedisStore) purgeKeys() []string {
	return []string{s.prefix + "gen", s.prefix + "purges", s.prefix + "floor"}
}

// call runs op within redisOpTimeout and pauses Redis use for redisPause when
// it fails. A miss (redis.Nil) and the caller's own cancellation do not pause.
func (s *RedisStore) call(ctx context.Context, op func(context.Context) error) error {
	if time.Now().UnixNano() < s.pausedUntil.Load() {
		return errRedisPaused
	}
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	err := op(opCtx)
	if err != nil && !errors.Is(err, redis.Nil) && ctx.Err() == nil {
		s.pausedUntil.Store(time.Now().Add(redisPause).UnixNano())
		s.failures.Add(1)
		s.purgeGate.block()
	}
	return err
}

// PurgeGate returns the invalidation barrier the listener shares with the
// front door for this store.
func (s *RedisStore) PurgeGate() *PurgeGate {
	return s.purgeGate
}

func (s *RedisStore) failureCount() uint64 {
	return s.failures.Load()
}

func (s *RedisStore) Generation(ctx context.Context) (uint64, error) {
	var n uint64
	err := s.call(ctx, func(ctx context.Context) error {
		var err error
		n, err = s.client.Get(ctx, s.prefix+"gen").Uint64()
		return err
	})
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return n, err
}

// redisGet returns an entry's data and whether it is purged: stored purged, or
// rendered before the floor or before the last purge of one of its tags. An
// entry with no g field counts as generation 0, which errs on purged.
var redisGet = newRedisScript(`
local v = redis.call('HMGET', KEYS[1], 'd', 'p', 'g', 't')
if not v[1] then return false end
local purged = 0
if v[2] == '1' then purged = 1 end
local generation = tonumber(v[3] or '0') or 0
if purged == 0 and generation < (tonumber(redis.call('GET', KEYS[3]) or '0') or 0) then
  purged = 1
end
if purged == 0 and v[4] then
  for tag in string.gmatch(v[4], '[^\n]+') do
    local score = redis.call('ZSCORE', KEYS[2], tag)
    if score and tonumber(score) > generation then
      purged = 1
      break
    end
  end
end
return {v[1], purged}
`)

func (s *RedisStore) Get(ctx context.Context, key string) (Entry, bool, error) {
	var values []any
	err := s.call(ctx, func(ctx context.Context) error {
		var err error
		values, err = redisGet.run(ctx, s.client,
			[]string{s.prefix + "e:" + key, s.prefix + "purges", s.prefix + "floor"}).Slice()
		return err
	})
	if errors.Is(err, redis.Nil) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, err
	}
	data, ok := values[0].(string)
	if !ok || len(values) < 2 {
		return Entry{}, false, nil
	}
	var entry Entry
	if err := gob.NewDecoder(strings.NewReader(data)).Decode(&entry); err != nil {
		return Entry{}, false, err
	}
	if purged, _ := values[1].(int64); purged == 1 {
		entry.Purged = true
		entry.Tags = nil
	}
	return entry, true, nil
}

// redisSet replaces an entry's hash and sets its expiry in one step.
var redisSet = newRedisScript(`
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1], 'd', ARGV[1], 'p', ARGV[2], 'g', ARGV[3], 't', ARGV[4])
redis.call('EXPIRE', KEYS[1], ARGV[5])
return 1
`)

// Set stores an entry with its render generation and tags. Whether a purge
// raced the render is decided when the entry is read, not here.
func (s *RedisStore) Set(ctx context.Context, key string, entry Entry) error {
	var data bytes.Buffer
	if err := gob.NewEncoder(&data).Encode(entry); err != nil {
		return err
	}
	purged := 0
	if entry.Purged {
		purged = 1
	}
	// An entry fresh for longer than the retention, such as a resized image,
	// stays until it expires.
	retention := max(redisRetention, time.Until(entry.ExpiresAt))
	keys := []string{s.prefix + "e:" + key}
	return s.call(ctx, func(ctx context.Context) error {
		return redisSet.run(ctx, s.client, keys, data.Bytes(), purged,
			strconv.FormatUint(entry.Generation, 10), strings.Join(entry.Tags, "\n"),
			int64(retention/time.Second)).Err()
	})
}

// redisPurge records the purge of each tag at a new generation. Past
// redisPurgeLimit records it drops the oldest and raises the floor to the
// newest generation it dropped, so entries those records covered still read
// as purged.
var redisPurge = newRedisScript(`
local generation = redis.call('INCR', KEYS[1])
for i = 2, #ARGV do
  redis.call('ZADD', KEYS[2], generation, ARGV[i])
end
local over = redis.call('ZCARD', KEYS[2]) - tonumber(ARGV[1])
if over > 0 then
  local last = redis.call('ZRANGE', KEYS[2], over - 1, over - 1, 'WITHSCORES')
  redis.call('ZREMRANGEBYRANK', KEYS[2], 0, over - 1)
  local floor = tonumber(last[2])
  if floor > (tonumber(redis.call('GET', KEYS[3]) or '0') or 0) then
    redis.call('SET', KEYS[3], floor)
  end
end
return generation
`)

// PurgeTags marks every entry carrying one of tags as purged. Its cost grows
// with the number of tags, not with the number of cached pages. Each
// instance's NotifyListener runs it for every broadcast, so one publish purges
// the shared store once per instance. That is deliberate: each instance purges
// only after reloading its own settings, so a page another instance rendered
// with old settings in between is purged again.
func (s *RedisStore) PurgeTags(ctx context.Context, tags []string) error {
	args := make([]any, 0, 1+len(tags))
	args = append(args, s.purgeLimit)
	for _, tag := range tags {
		args = append(args, tag)
	}
	keys := s.purgeKeys()
	return s.call(ctx, func(ctx context.Context) error {
		return redisPurge.run(ctx, s.client, keys, args...).Err()
	})
}

// redisApplyPurge records purges at their durable PostgreSQL generations. The
// generation key moves only up to a generation this script actually applied,
// so a render that starts afterwards still races a later purge correctly.
var redisApplyPurge = newRedisScript(`
local stored = tonumber(redis.call('GET', KEYS[1]) or '0') or 0
local highest = stored
for i = 2, #ARGV, 2 do
  local generation = tonumber(ARGV[i + 1])
  local score = redis.call('ZSCORE', KEYS[2], ARGV[i])
  if generation and ((not score) or tonumber(score) < generation) then
    redis.call('ZADD', KEYS[2], generation, ARGV[i])
  end
  if generation and generation > highest then
    highest = generation
  end
end
if highest > stored then
  redis.call('SET', KEYS[1], highest)
end
local over = redis.call('ZCARD', KEYS[2]) - tonumber(ARGV[1])
if over > 0 then
  local last = redis.call('ZRANGE', KEYS[2], over - 1, over - 1, 'WITHSCORES')
  redis.call('ZREMRANGEBYRANK', KEYS[2], 0, over - 1)
  local floor = tonumber(last[2])
  if floor > (tonumber(redis.call('GET', KEYS[3]) or '0') or 0) then
    redis.call('SET', KEYS[3], floor)
  end
end
return highest
`)

// redisPurgeBatch bounds one Lua call during reconciliation. A failure before
// the last batch leaves the gate closed and the whole reconciliation retries.
const redisPurgeBatch = 500

func (s *RedisStore) applyPurgeGenerations(ctx context.Context, purges []deploy.PurgeGeneration) error {
	keys := s.purgeKeys()
	for start := 0; start < len(purges); start += redisPurgeBatch {
		batch := purges[start:min(start+redisPurgeBatch, len(purges))]
		args := make([]any, 0, 1+2*len(batch))
		args = append(args, s.purgeLimit)
		for _, purge := range batch {
			if purge.Tag == "" || purge.Generation == 0 {
				continue
			}
			args = append(args, purge.Tag, strconv.FormatUint(purge.Generation, 10))
		}
		if len(args) == 1 {
			continue
		}
		if err := s.call(ctx, func(ctx context.Context) error {
			return redisApplyPurge.run(ctx, s.client, keys, args...).Err()
		}); err != nil {
			return err
		}
	}
	return nil
}

// Delete drops a key outright, stale copy included.
func (s *RedisStore) Delete(ctx context.Context, key string) error {
	return s.call(ctx, func(ctx context.Context) error {
		return s.client.Del(ctx, s.prefix+"e:"+key).Err()
	})
}

func (s *RedisStore) Close() error { return s.client.Close() }

// Ping reports whether the Redis server answers. It skips the failure pause
// so an admin health check always asks the server itself.
func (s *RedisStore) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	err := s.client.Get(ctx, s.prefix+"gen").Err()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	return err
}
