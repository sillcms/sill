package sitecache

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	redisPrefix = "sill:pagecache:"
	// redisRetention bounds how long an entry, fresh or purged, stays in Redis
	// for stale-if-error. Redis's own maxmemory policy bounds the size.
	redisRetention = 24 * time.Hour
	// redisPurgeMemory is how long a tag's purge generation is kept. It only
	// has to outlive a render that started before the purge.
	redisPurgeMemory = time.Hour
)

// RedisStore is the shared page cache driver: every instance pointing at one
// Redis (or Valkey) server reads and writes the same entries. Keys:
//
//	sill:pagecache:gen      purge generation counter
//	sill:pagecache:e:<key>  hash: d = gob-encoded Entry, p = 1 once purged
//	sill:pagecache:t:<tag>  set of entry keys carrying the tag
//	sill:pagecache:x:<tag>  generation of the tag's last purge
//
// Only gen has no expiry: if it were evicted and restarted at 0, every render
// would look older than the remembered purges and be stored as purged, which
// is why the docs ask for volatile-lru. The scripts build key names at run
// time, so Redis Cluster is not supported.
type RedisStore struct {
	client *redis.Client
}

// NewRedisStore connects to rawURL (redis:// or rediss://) and checks it answers.
func NewRedisStore(ctx context.Context, rawURL string) (*RedisStore, error) {
	options, err := redis.ParseURL(rawURL)
	if err != nil {
		// The parse error can quote the URL, password included.
		return nil, errors.New("PAGE_CACHE_REDIS_URL is not a valid redis:// or rediss:// URL")
	}
	// A slow Redis must not hold visitors for long: a failed read is a miss.
	options.DialTimeout = time.Second
	options.ReadTimeout = 500 * time.Millisecond
	options.WriteTimeout = 500 * time.Millisecond
	client := redis.NewClient(options)
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("page cache redis ping: %w", err)
	}
	return &RedisStore{client: client}, nil
}

func (s *RedisStore) Generation(ctx context.Context) (uint64, error) {
	n, err := s.client.Get(ctx, redisPrefix+"gen").Uint64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return n, err
}

func (s *RedisStore) Get(ctx context.Context, key string) (Entry, bool, error) {
	values, err := s.client.HMGet(ctx, redisPrefix+"e:"+key, "d", "p").Result()
	if err != nil {
		return Entry{}, false, err
	}
	data, ok := values[0].(string)
	if !ok {
		return Entry{}, false, nil
	}
	var entry Entry
	if err := gob.NewDecoder(bytes.NewReader([]byte(data))).Decode(&entry); err != nil {
		return Entry{}, false, err
	}
	if purged, _ := values[1].(string); purged == "1" {
		entry.Purged = true
		entry.Tags = nil
	}
	return entry, true, nil
}

// redisSet stores an entry and indexes its tags, unless one of them was purged
// after the render started: then it is kept only as a purged copy, as in
// MemoryStore.Set. A key's old tag memberships are left behind; a later purge
// of one of them marks the newer copy stale too, which costs one extra render.
var redisSet = redis.NewScript(`
local prefix, generation, retention = ARGV[1], tonumber(ARGV[2]), ARGV[3]
local purged = 0
if ARGV[4] == '1' then purged = 1 end
for i = 6, #ARGV do
  if tonumber(redis.call('GET', prefix .. 'x:' .. ARGV[i]) or '0') > generation then
    purged = 1
    break
  end
end
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1], 'd', ARGV[5], 'p', purged)
redis.call('EXPIRE', KEYS[1], retention)
if purged == 0 then
  for i = 6, #ARGV do
    local tag = prefix .. 't:' .. ARGV[i]
    redis.call('SADD', tag, KEYS[1])
    redis.call('EXPIRE', tag, retention)
  end
end
return purged
`)

func (s *RedisStore) Set(ctx context.Context, key string, entry Entry) error {
	tags := entry.Tags
	purged := "0"
	if entry.Purged {
		purged = "1"
	}
	var data bytes.Buffer
	if err := gob.NewEncoder(&data).Encode(entry); err != nil {
		return err
	}
	args := make([]any, 0, 5+len(tags))
	args = append(args, redisPrefix, strconv.FormatUint(entry.Generation, 10),
		int64(redisRetention/time.Second), purged, data.Bytes())
	for _, tag := range tags {
		args = append(args, tag)
	}
	return redisSet.Run(ctx, s.client, []string{redisPrefix + "e:" + key}, args...).Err()
}

var redisPurge = redis.NewScript(`
local prefix, memory = ARGV[1], ARGV[2]
local generation = redis.call('INCR', prefix .. 'gen')
for i = 3, #ARGV do
  redis.call('SET', prefix .. 'x:' .. ARGV[i], generation, 'EX', memory)
  local tag = prefix .. 't:' .. ARGV[i]
  for _, key in ipairs(redis.call('SMEMBERS', tag)) do
    if redis.call('EXISTS', key) == 1 then
      redis.call('HSET', key, 'p', 1)
    end
  end
  redis.call('DEL', tag)
end
return generation
`)

// PurgeTags marks every entry carrying one of tags as purged. Each instance's
// NotifyListener runs it for every broadcast, so one publish purges the shared
// store once per instance. That is deliberate: each instance purges only after
// reloading its own settings, so a page another instance rendered with old
// settings in between is purged again.
func (s *RedisStore) PurgeTags(ctx context.Context, tags []string) error {
	args := make([]any, 0, 2+len(tags))
	args = append(args, redisPrefix, int64(redisPurgeMemory/time.Second))
	for _, tag := range tags {
		args = append(args, tag)
	}
	return redisPurge.Run(ctx, s.client, nil, args...).Err()
}

// Delete drops a key outright, stale copy included.
func (s *RedisStore) Delete(ctx context.Context, key string) error {
	return s.client.Del(ctx, redisPrefix+"e:"+key).Err()
}

func (s *RedisStore) Close() error { return s.client.Close() }
