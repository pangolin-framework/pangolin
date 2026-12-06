package redis

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/pangolin-framework/pangolin/platform/ratelimit"
)

var (
	scriptFixedWindow = goredis.NewScript(`
local limit = tonumber(ARGV[1])
local cost = tonumber(ARGV[2])
local ttl_ms = tonumber(ARGV[3])
local cur = tonumber(redis.call("GET", KEYS[1]) or "0")
if cur + cost > limit then
  local rem = limit - cur
  if rem < 0 then rem = 0 end
  return {0, rem}
end
local next_val = redis.call("INCRBY", KEYS[1], cost)
if next_val == cost then
  redis.call("PEXPIRE", KEYS[1], ttl_ms)
end
local rem = limit - next_val
if rem < 0 then rem = 0 end
return {1, rem}
`)

	scriptSlidingWindow = goredis.NewScript(`
local limit = tonumber(ARGV[1])
local cost = tonumber(ARGV[2])
local prev_weight = tonumber(ARGV[3])
local ttl_ms = tonumber(ARGV[4])
local prev_cnt = tonumber(redis.call("GET", KEYS[1]) or "0")
local cur_cnt = tonumber(redis.call("GET", KEYS[2]) or "0")
local effective = prev_cnt * prev_weight + cur_cnt
if effective + cost > limit then
  local rem = limit - math.ceil(effective)
  if rem < 0 then rem = 0 end
  return {0, rem, prev_cnt}
end
local next_cur = redis.call("INCRBY", KEYS[2], cost)
if next_cur == cost then
  redis.call("PEXPIRE", KEYS[2], ttl_ms)
end
local eff_after = prev_cnt * prev_weight + next_cur
local rem = limit - math.ceil(eff_after)
if rem < 0 then rem = 0 end
return {1, rem, prev_cnt}
`)

	scriptTokenBucket = goredis.NewScript(`
local rate_per_ms = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local cost = tonumber(ARGV[3])
local now_ms = tonumber(ARGV[4])
local ttl_ms = tonumber(ARGV[5])

local data = redis.call("HMGET", KEYS[1], "tokens", "ts")
local tokens = tonumber(data[1])
local last_ms = tonumber(data[2])
if tokens == nil or last_ms == nil then
  tokens = burst
  last_ms = now_ms
else
  local delta = now_ms - last_ms
  if delta > 0 then
    tokens = math.min(burst, tokens + delta * rate_per_ms)
    last_ms = now_ms
  end
end

if tokens < cost then
  redis.call("HMSET", KEYS[1], "tokens", tostring(tokens), "ts", tostring(last_ms))
  redis.call("PEXPIRE", KEYS[1], ttl_ms)
  local wait_ms = math.ceil((cost - tokens) / rate_per_ms)
  return {0, math.floor(tokens), wait_ms}
end

tokens = tokens - cost
redis.call("HMSET", KEYS[1], "tokens", tostring(tokens), "ts", tostring(last_ms))
redis.call("PEXPIRE", KEYS[1], ttl_ms)
local full_ms = math.ceil((burst - tokens) / rate_per_ms)
return {1, math.floor(tokens), full_ms}
`)

	// Single atomic Lua script for three-dimensional login brute-force pre-deduction.
	// KEYS: [1]=asKey [2]=srcKey [3]=accKey [4]=famKey
	// ARGV:
	//   1=nowMs
	//   2=asThresh 3=asWinMs 4=asBaseMs 5=asMaxMs
	//   6=srcThresh 7=srcWinMs 8=srcBaseMs 9=srcMaxMs
	//  10=accThresh 11=accWinMs 12=accBaseMs 13=accMaxMs
	scriptLoginReserve = goredis.NewScript(`
local now_ms = tonumber(ARGV[1])
local is_fam = redis.call("EXISTS", KEYS[4]) == 1

local function read_state(k)
  local vals = redis.call("HMGET", k, "attempts", "exp", "next")
  local att = tonumber(vals[1]) or 0
  local exp = tonumber(vals[2]) or 0
  local nxt = tonumber(vals[3]) or 0
  if exp <= now_ms and nxt <= now_ms then
    return 0, 0, 0
  end
  return att, exp, nxt
end

local as_att, as_exp, as_nxt = read_state(KEYS[1])
local src_att, src_exp, src_nxt = read_state(KEYS[2])
local acc_att, acc_exp, acc_nxt = read_state(KEYS[3])

local blocked_dim = ""
local max_retry = 0
local function check(dim, nxt)
  if nxt > now_ms then
    local d = nxt - now_ms
    if d > max_retry then
      max_retry = d
      blocked_dim = dim
    end
  end
end
check("account_source", as_nxt)
check("source", src_nxt)
if not is_fam then
  check("account", acc_nxt)
end
if blocked_dim ~= "" then
  return {0, blocked_dim, max_retry, is_fam and 1 or 0}
end

local function calc_backoff(att, thresh, base_ms, max_ms)
  if att < thresh then return 0 end
  local exp = att - thresh
  if exp > 30 then return max_ms end
  local d = base_ms * (2 ^ exp)
  if d > max_ms then return max_ms end
  return math.floor(d)
end

local function bump(k, att, exp, thresh, win_ms, base_ms, max_ms)
  if att == 0 or exp <= now_ms then
    att = 0
    exp = now_ms + win_ms
  end
  att = att + 1
  local nxt = 0
  local delay = calc_backoff(att, thresh, base_ms, max_ms)
  if delay > 0 then
    nxt = now_ms + delay
    if nxt > exp then exp = nxt end
  end
  local ttl = exp - now_ms
  if ttl < 1 then ttl = 1 end
  redis.call("HMSET", k, "attempts", att, "exp", exp, "next", nxt)
  redis.call("PEXPIRE", k, ttl)
end

bump(KEYS[1], as_att, as_exp, tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4]), tonumber(ARGV[5]))
bump(KEYS[2], src_att, src_exp, tonumber(ARGV[6]), tonumber(ARGV[7]), tonumber(ARGV[8]), tonumber(ARGV[9]))
if not is_fam then
  bump(KEYS[3], acc_att, acc_exp, tonumber(ARGV[10]), tonumber(ARGV[11]), tonumber(ARGV[12]), tonumber(ARGV[13]))
end
return {1, "", 0, is_fam and 1 or 0}
`)

	// Atomically clears account_source streak, refunds 1 attempt from source
	// (and account ONLY if not already familiar), recomputes/clears nextAllowed,
	// and marks familiar.
	// ARGV:
	//   1=nowMs 2=famTTL
	//   3=srcThresh 4=srcBaseMs 5=srcMaxMs
	//   6=accThresh 7=accBaseMs 8=accMaxMs
	scriptLoginSuccess = goredis.NewScript(`
local now_ms = tonumber(ARGV[1])
local fam_ttl = tonumber(ARGV[2])
local was_fam = redis.call("EXISTS", KEYS[4]) == 1
redis.call("DEL", KEYS[1])

local function calc_backoff(att, thresh, base_ms, max_ms)
  if att < thresh then return 0 end
  local exp = att - thresh
  if exp > 30 then return max_ms end
  local d = base_ms * (2 ^ exp)
  if d > max_ms then return max_ms end
  return math.floor(d)
end

local function refund(k, thresh, base_ms, max_ms)
  local vals = redis.call("HMGET", k, "attempts", "exp", "next")
  local att = tonumber(vals[1]) or 0
  local exp = tonumber(vals[2]) or 0
  local nxt = tonumber(vals[3]) or 0
  if exp <= now_ms and nxt <= now_ms then
    redis.call("DEL", k)
    return
  end
  if att <= 1 then
    redis.call("DEL", k)
    return
  end
  att = att - 1
  if att < thresh then
    nxt = 0
  elseif nxt > now_ms then
    local delay = calc_backoff(att, thresh, base_ms, max_ms)
    if delay <= 0 then
      nxt = 0
    elseif now_ms + delay < nxt then
      nxt = now_ms + delay
    end
  end
  redis.call("HMSET", k, "attempts", att, "next", nxt)
end

refund(KEYS[2], tonumber(ARGV[3]), tonumber(ARGV[4]), tonumber(ARGV[5]))
if not was_fam then
  refund(KEYS[3], tonumber(ARGV[6]), tonumber(ARGV[7]), tonumber(ARGV[8]))
end
redis.call("SET", KEYS[4], "1", "PX", fam_ttl)
return 1
`)
)

// RateLimitStore implements platform/ratelimit.Store using atomic Redis Lua scripts.
type RateLimitStore struct {
	client goredis.UniversalClient
	prefix string
}

// NewRateLimitStore creates a Redis Lua rate limit Store.
func NewRateLimitStore(client goredis.UniversalClient, opts ...Option) (*RateLimitStore, error) {
	if client == nil {
		return nil, ratelimit.ErrInvalid
	}
	return &RateLimitStore{
		client: client,
		prefix: resolvePrefix(opts),
	}, nil
}

func (s *RateLimitStore) AllowFixedWindow(ctx context.Context, key string, limit, cost int64, window time.Duration, now time.Time) (ratelimit.Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || cost <= 0 || window <= 0 {
		return ratelimit.Decision{}, ratelimit.ErrInvalid
	}
	winNS := window.Nanoseconds()
	winID := now.UnixNano() / winNS
	resetAt := time.Unix(0, (winID+1)*winNS).UTC()
	ttlMS := max(int64(1), resetAt.Sub(now).Milliseconds()+1000)
	rk := fmt.Sprintf("%srl:fw:%s:%d", s.prefix, key, winID)

	res, err := scriptFixedWindow.Run(ctx, s.client, []string{rk}, limit, cost, ttlMS).Int64Slice()
	if err != nil {
		return ratelimit.Decision{}, err
	}
	allowed := res[0] == 1
	retry := time.Duration(0)
	if !allowed {
		retry = max(time.Duration(0), resetAt.Sub(now))
	}
	return ratelimit.Decision{
		Allowed:    allowed,
		Limit:      limit,
		Remaining:  res[1],
		ResetAt:    resetAt,
		RetryAfter: retry,
	}, nil
}

func (s *RateLimitStore) AllowSlidingWindow(ctx context.Context, key string, limit, cost int64, window time.Duration, now time.Time) (ratelimit.Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || cost <= 0 || window <= 0 {
		return ratelimit.Decision{}, ratelimit.ErrInvalid
	}
	winNS := window.Nanoseconds()
	nowNS := now.UnixNano()
	winID := nowNS / winNS
	elapsed := float64(nowNS%winNS) / float64(winNS)
	prevWeight := 1.0 - elapsed
	resetAt := time.Unix(0, (winID+1)*winNS).UTC()
	ttlMS := max(int64(1), (2*window).Milliseconds()+1000)

	// Hash-tag {key} (with {/} escaped) ensures previous and current window keys live on the same Redis Cluster slot.
	tag := escapeHashTag(key)
	prevKey := fmt.Sprintf("%srl:sw:{%s}:%d", s.prefix, tag, winID-1)
	curKey := fmt.Sprintf("%srl:sw:{%s}:%d", s.prefix, tag, winID)

	res, err := scriptSlidingWindow.Run(ctx, s.client, []string{prevKey, curKey}, limit, cost, strconv.FormatFloat(prevWeight, 'f', 12, 64), ttlMS).Int64Slice()
	if err != nil {
		return ratelimit.Decision{}, err
	}
	allowed := res[0] == 1
	retry := time.Duration(0)
	if !allowed {
		retry = time.Duration(math.Ceil(prevWeight * float64(window)))
		if res[2] == 0 || retry <= 0 {
			retry = resetAt.Sub(now)
		}
		if retry < 0 {
			retry = 0
		}
	}
	return ratelimit.Decision{
		Allowed:    allowed,
		Limit:      limit,
		Remaining:  res[1],
		ResetAt:    resetAt,
		RetryAfter: retry,
	}, nil
}

func (s *RateLimitStore) AllowTokenBucket(ctx context.Context, key string, limit, burst, cost int64, refillWindow time.Duration, now time.Time) (ratelimit.Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || burst <= 0 || cost <= 0 || refillWindow <= 0 {
		return ratelimit.Decision{}, ratelimit.ErrInvalid
	}
	windowMS := float64(refillWindow) / float64(time.Millisecond)
	ratePerMS := float64(limit) / windowMS
	if ratePerMS <= 0 || math.IsInf(ratePerMS, 0) || math.IsNaN(ratePerMS) {
		return ratelimit.Decision{}, ratelimit.ErrInvalid
	}
	fullRefillF := math.Ceil(float64(burst) / ratePerMS)
	var fullRefillMS int64
	if math.IsInf(fullRefillF, 0) || math.IsNaN(fullRefillF) || fullRefillF > float64(math.MaxInt64/4) {
		fullRefillMS = math.MaxInt64 / 4
	} else {
		fullRefillMS = int64(fullRefillF)
	}
	ttlMS := max(int64(1000), fullRefillMS*2)
	rk := s.prefix + "rl:tb:" + key

	res, err := scriptTokenBucket.Run(ctx, s.client, []string{rk},
		strconv.FormatFloat(ratePerMS, 'g', 17, 64), burst, cost, now.UnixMilli(), ttlMS,
	).Int64Slice()
	if err != nil {
		return ratelimit.Decision{}, err
	}
	allowed := res[0] == 1
	waitDur := time.Duration(res[2]) * time.Millisecond
	dec := ratelimit.Decision{
		Allowed:   allowed,
		Limit:     burst,
		Remaining: res[1],
		ResetAt:   now.Add(waitDur).UTC(),
	}
	if !allowed {
		dec.RetryAfter = waitDur
	}
	return dec, nil
}

func (s *RateLimitStore) AllowCalendarWindow(ctx context.Context, key string, limit, cost int64, windowEnd, now time.Time) (ratelimit.Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || cost <= 0 || !windowEnd.After(now) {
		return ratelimit.Decision{}, ratelimit.ErrInvalid
	}
	ttlMS := max(int64(1), windowEnd.Sub(now).Milliseconds()+1000)
	rk := s.prefix + "rl:cal:" + key

	res, err := scriptFixedWindow.Run(ctx, s.client, []string{rk}, limit, cost, ttlMS).Int64Slice()
	if err != nil {
		return ratelimit.Decision{}, err
	}
	allowed := res[0] == 1
	retry := time.Duration(0)
	if !allowed {
		retry = max(time.Duration(0), windowEnd.Sub(now))
	}
	return ratelimit.Decision{
		Allowed:    allowed,
		Limit:      limit,
		Remaining:  res[1],
		ResetAt:    windowEnd.UTC(),
		RetryAfter: retry,
	}, nil
}

var _ ratelimit.Store = (*RateLimitStore)(nil)

// LoginThrottleStore implements platform/ratelimit.LoginThrottleStore using a
// single atomic Redis Lua script across all three dimensions + familiar source.
type LoginThrottleStore struct {
	client goredis.UniversalClient
	prefix string
}

// NewLoginThrottleStore creates a Redis Lua LoginThrottleStore.
func NewLoginThrottleStore(client goredis.UniversalClient, opts ...Option) (*LoginThrottleStore, error) {
	if client == nil {
		return nil, ratelimit.ErrInvalid
	}
	return &LoginThrottleStore{
		client: client,
		prefix: resolvePrefix(opts),
	}, nil
}

func (s *LoginThrottleStore) keys(tenantID, accountHash, sourceKey string) []string {
	tenantPart := "g"
	if tenantID != "" {
		tenantPart = "t_" + escapeHashTag(tenantID)
	}
	accPart := escapeHashTag(accountHash)
	srcPart := escapeHashTag(sourceKey)
	// Hash-tag {tenantPart} keeps all 4 keys on one Redis Cluster slot for atomic Lua execution.
	tag := "{" + tenantPart + "}"
	return []string{
		s.prefix + "lt:" + tag + ":as:" + accPart + ":" + srcPart,
		s.prefix + "lt:" + tag + ":src:" + srcPart,
		s.prefix + "lt:" + tag + ":acc:" + accPart,
		s.prefix + "lt:" + tag + ":fam:" + accPart + ":" + srcPart,
	}
}

func (s *LoginThrottleStore) Reserve(ctx context.Context, tenantID, accountHash, sourceKey string, p ratelimit.LoginThrottlePolicy, now time.Time) (ratelimit.LoginDecision, error) {
	if ctx == nil || accountHash == "" || sourceKey == "" {
		return ratelimit.LoginDecision{}, ratelimit.ErrInvalid
	}
	raw, err := scriptLoginReserve.Run(ctx, s.client, s.keys(tenantID, accountHash, sourceKey),
		now.UnixMilli(),
		p.AccountSourceThreshold, p.AccountSourceWindow.Milliseconds(), p.AccountSourceBaseDelay.Milliseconds(), p.AccountSourceMaxDelay.Milliseconds(),
		p.SourceThreshold, p.SourceWindow.Milliseconds(), p.SourceBaseDelay.Milliseconds(), p.SourceMaxDelay.Milliseconds(),
		p.AccountThreshold, p.AccountWindow.Milliseconds(), p.AccountBaseDelay.Milliseconds(), p.AccountMaxDelay.Milliseconds(),
	).Slice()
	if err != nil {
		return ratelimit.LoginDecision{}, err
	}
	if len(raw) != 4 {
		return ratelimit.LoginDecision{}, ratelimit.ErrInvalid
	}
	allowed, _ := raw[0].(int64)
	dim, _ := raw[1].(string)
	retryMS, _ := raw[2].(int64)
	fam, _ := raw[3].(int64)
	return ratelimit.LoginDecision{
		Allowed:        allowed == 1,
		Dimension:      dim,
		RetryAfter:     time.Duration(retryMS) * time.Millisecond,
		FamiliarSource: fam == 1,
	}, nil
}

func (s *LoginThrottleStore) RecordSuccess(ctx context.Context, tenantID, accountHash, sourceKey string, p ratelimit.LoginThrottlePolicy, now time.Time) error {
	if ctx == nil || accountHash == "" || sourceKey == "" {
		return ratelimit.ErrInvalid
	}
	_, err := scriptLoginSuccess.Run(ctx, s.client, s.keys(tenantID, accountHash, sourceKey),
		now.UnixMilli(), max(int64(1), p.FamiliarTTL.Milliseconds()),
		p.SourceThreshold, p.SourceBaseDelay.Milliseconds(), p.SourceMaxDelay.Milliseconds(),
		p.AccountThreshold, p.AccountBaseDelay.Milliseconds(), p.AccountMaxDelay.Milliseconds(),
	).Result()
	return err
}

var _ ratelimit.LoginThrottleStore = (*LoginThrottleStore)(nil)
