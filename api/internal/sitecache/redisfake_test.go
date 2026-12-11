package sitecache

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/redis/go-redis/v9"
)

// fakeRedis is an in-memory redisClient. It runs RedisStore's Lua scripts as
// Go code, keeps a script cache so EVALSHA answers NOSCRIPT until a script was
// sent with EVAL, and fails every command while err is set. The shared cases
// in redisstore_test.go run against it and against a real Redis, so the two
// must agree.
type fakeRedis struct {
	mu      sync.Mutex
	strs    map[string]string
	hashes  map[string]map[string]string
	zsets   map[string]map[string]uint64
	expires map[string]int64
	loaded  map[string]bool
	err     error
	// commands counts commands that reached the fake; evals counts full EVALs.
	commands int
	evals    int
}

func newFakeRedis() *fakeRedis {
	return &fakeRedis{
		strs:    map[string]string{},
		hashes:  map[string]map[string]string{},
		zsets:   map[string]map[string]uint64{},
		expires: map[string]int64{},
		loaded:  map[string]bool{},
	}
}

// setErr makes every later command fail with err, or succeed again on nil.
func (f *fakeRedis) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeRedis) counts() (commands, evals int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commands, f.evals
}

// fakeRedisError is a server error reply, which redis.HasErrorPrefix inspects.
type fakeRedisError string

func (e fakeRedisError) Error() string { return string(e) }
func (fakeRedisError) RedisError()     {}

// begin counts a command and returns the error it must fail with, if any.
// The caller holds f.mu.
func (f *fakeRedis) begin(ctx context.Context) error {
	f.commands++
	if err := ctx.Err(); err != nil {
		return err
	}
	return f.err
}

func (f *fakeRedis) Get(ctx context.Context, key string) *redis.StringCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(ctx); err != nil {
		return redis.NewStringResult("", err)
	}
	v, ok := f.strs[key]
	if !ok {
		return redis.NewStringResult("", redis.Nil)
	}
	return redis.NewStringResult(v, nil)
}

func (f *fakeRedis) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(ctx); err != nil {
		return redis.NewIntResult(0, err)
	}
	var n int64
	for _, key := range keys {
		n += f.del(key)
	}
	return redis.NewIntResult(n, nil)
}

func (f *fakeRedis) del(key string) int64 {
	_, isStr := f.strs[key]
	_, isHash := f.hashes[key]
	_, isZset := f.zsets[key]
	delete(f.strs, key)
	delete(f.hashes, key)
	delete(f.zsets, key)
	delete(f.expires, key)
	if isStr || isHash || isZset {
		return 1
	}
	return 0
}

func (f *fakeRedis) EvalSha(ctx context.Context, sha1 string, keys []string, args ...any) *redis.Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(ctx); err != nil {
		return redis.NewCmdResult(nil, err)
	}
	if !f.loaded[sha1] {
		return redis.NewCmdResult(nil, fakeRedisError("NOSCRIPT No matching script."))
	}
	return f.run(sha1, keys, args)
}

func (f *fakeRedis) Eval(ctx context.Context, script string, keys []string, args ...any) *redis.Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin(ctx); err != nil {
		return redis.NewCmdResult(nil, err)
	}
	f.evals++
	sha1 := redis.NewScript(script).Hash()
	f.loaded[sha1] = true
	return f.run(sha1, keys, args)
}

func (f *fakeRedis) Close() error { return nil }

func (f *fakeRedis) run(sha1 string, keys []string, args []any) *redis.Cmd {
	switch sha1 {
	case redisGet.hash:
		return f.get(keys)
	case redisSet.hash:
		return f.set(keys, args)
	case redisPurge.hash:
		return f.purge(keys, args)
	case redisApplyPurge.hash:
		return f.applyPurge(keys, args)
	}
	return redis.NewCmdResult(nil, fakeRedisError("ERR unknown script "+sha1))
}

// get mirrors redisGet.
func (f *fakeRedis) get(keys []string) *redis.Cmd {
	h, ok := f.hashes[keys[0]]
	if !ok {
		return redis.NewCmdResult(nil, redis.Nil)
	}
	purged := h["p"] == "1"
	generation := fakeUint(h["g"])
	if !purged && generation < fakeUint(f.strs[keys[2]]) {
		purged = true
	}
	if !purged {
		for tag := range strings.SplitSeq(h["t"], "\n") {
			if score, ok := f.zsets[keys[1]][tag]; ok && tag != "" && score > generation {
				purged = true
				break
			}
		}
	}
	var flag int64
	if purged {
		flag = 1
	}
	return redis.NewCmdResult([]any{h["d"], flag}, nil)
}

// set mirrors redisSet.
func (f *fakeRedis) set(keys []string, args []any) *redis.Cmd {
	f.del(keys[0])
	f.hashes[keys[0]] = map[string]string{
		"d": fakeArg(args[0]), "p": fakeArg(args[1]), "g": fakeArg(args[2]), "t": fakeArg(args[3]),
	}
	ttl, err := strconv.ParseInt(fakeArg(args[4]), 10, 64)
	if err != nil {
		return redis.NewCmdResult(nil, fakeRedisError("ERR value is not an integer"))
	}
	f.expires[keys[0]] = ttl
	return redis.NewCmdResult(int64(1), nil)
}

// purge mirrors redisPurge.
func (f *fakeRedis) purge(keys []string, args []any) *redis.Cmd {
	generation := fakeUint(f.strs[keys[0]]) + 1
	f.strs[keys[0]] = strconv.FormatUint(generation, 10)
	records := f.zset(keys[1])
	for _, tag := range args[1:] {
		records[fakeArg(tag)] = generation
	}
	f.trim(keys, args[0])
	return redis.NewCmdResult(int64(generation), nil) //nolint:gosec // test generations are small
}

// applyPurge mirrors redisApplyPurge.
func (f *fakeRedis) applyPurge(keys []string, args []any) *redis.Cmd {
	stored := fakeUint(f.strs[keys[0]])
	highest := stored
	records := f.zset(keys[1])
	for i := 1; i+1 < len(args); i += 2 {
		tag := fakeArg(args[i])
		generation, err := strconv.ParseUint(fakeArg(args[i+1]), 10, 64)
		if err != nil {
			continue
		}
		if score, ok := records[tag]; !ok || score < generation {
			records[tag] = generation
		}
		highest = max(highest, generation)
	}
	if highest > stored {
		f.strs[keys[0]] = strconv.FormatUint(highest, 10)
	}
	f.trim(keys, args[0])
	return redis.NewCmdResult(int64(highest), nil) //nolint:gosec // test generations are small
}

// trim drops the oldest purge records past limit and raises the floor to the
// newest generation it dropped, as both purge scripts do.
func (f *fakeRedis) trim(keys []string, limit any) {
	n, err := strconv.Atoi(fakeArg(limit))
	if err != nil {
		panic(fmt.Sprintf("fake redis: purge limit %v", limit))
	}
	records := f.zset(keys[1])
	over := len(records) - n
	if over <= 0 {
		return
	}
	tags := make([]string, 0, len(records))
	for tag := range records {
		tags = append(tags, tag)
	}
	sort.Slice(tags, func(i, j int) bool {
		if records[tags[i]] != records[tags[j]] {
			return records[tags[i]] < records[tags[j]]
		}
		return tags[i] < tags[j]
	})
	floor := records[tags[over-1]]
	for _, tag := range tags[:over] {
		delete(records, tag)
	}
	if floor > fakeUint(f.strs[keys[2]]) {
		f.strs[keys[2]] = strconv.FormatUint(floor, 10)
	}
}

func (f *fakeRedis) zset(key string) map[string]uint64 {
	z, ok := f.zsets[key]
	if !ok {
		z = map[string]uint64{}
		f.zsets[key] = z
	}
	return z
}

// fakeArg renders a script argument the way go-redis sends it.
func fakeArg(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return fmt.Sprint(v)
}

// fakeUint reads a stored number; a missing or bad one is 0, as Lua's
// tonumber(x or '0') or 0 makes it.
func fakeUint(s string) uint64 {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
