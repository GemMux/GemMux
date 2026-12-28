// Package ledger — Redis Lua atomic distributed deposit & concurrency gate.
// Enables horizontal multi-replica GemMux deployments to enforce exact shared
// daily/monthly/total USD budgets and concurrency caps in a single atomic round-trip.
package ledger

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
)

// reserveLua atomically checks concurrency and daily/monthly/total budget caps
// (actual_spent + inflight_deposit + deposit <= limit) and reserves the slot.
//
// KEYS: [1]=dailySpent, [2]=monthlySpent, [3]=totalSpent, [4]=inflightDeposit, [5]=inflightConc
// ARGV: [1]=depositMicro, [2]=dailyLim, [3]=monthlyLim, [4]=totalLim, [5]=maxConc, [6]=leaseTTLSec
// Returns: 0=OK, -1=concurrency exceeded, -2=daily cap, -3=monthly cap, -4=total cap
var reserveLua = redis.NewScript(`
local deposit   = tonumber(ARGV[1])
local dailyLim  = tonumber(ARGV[2])
local monthLim  = tonumber(ARGV[3])
local totalLim  = tonumber(ARGV[4])
local maxConc   = tonumber(ARGV[5])
local leaseTTL  = tonumber(ARGV[6])

local daily   = tonumber(redis.call("GET", KEYS[1]) or "0")
local monthly = tonumber(redis.call("GET", KEYS[2]) or "0")
local total   = tonumber(redis.call("GET", KEYS[3]) or "0")
local infDep  = tonumber(redis.call("GET", KEYS[4]) or "0")
local infConc = tonumber(redis.call("GET", KEYS[5]) or "0")

if maxConc > 0 and (infConc + 1) > maxConc then
  return -1
end
if dailyLim > 0 and (daily + infDep + deposit) > dailyLim then
  return -2
end
if monthLim > 0 and (monthly + infDep + deposit) > monthLim then
  return -3
end
if totalLim > 0 and (total + infDep + deposit) > totalLim then
  return -4
end

if deposit > 0 then
  redis.call("INCRBY", KEYS[4], deposit)
  redis.call("EXPIRE", KEYS[4], leaseTTL)
end
redis.call("INCRBY", KEYS[5], 1)
redis.call("EXPIRE", KEYS[5], leaseTTL)
return 0
`)

// settleLua atomically releases inflight deposit + concurrency slot and adds
// actual settled cost to daily, monthly, and total counters.
//
// KEYS: [1]=dailySpent, [2]=monthlySpent, [3]=totalSpent, [4]=inflightDeposit, [5]=inflightConc
// ARGV: [1]=releaseDeposit, [2]=actualCost, [3]=releaseSlot (0|1), [4]=dailyTTL, [5]=monthlyTTL
// Returns: {daily, monthly, total}
var settleLua = redis.NewScript(`
local relDep   = tonumber(ARGV[1])
local cost     = tonumber(ARGV[2])
local relSlot  = tonumber(ARGV[3])
local dailyTTL = tonumber(ARGV[4])
local monthTTL = tonumber(ARGV[5])

if relDep > 0 then
  local cur = tonumber(redis.call("GET", KEYS[4]) or "0")
  local nxt = cur - relDep
  if nxt < 0 then nxt = 0 end
  redis.call("SET", KEYS[4], nxt)
end
if relSlot == 1 then
  local cur = tonumber(redis.call("GET", KEYS[5]) or "0")
  local nxt = cur - 1
  if nxt < 0 then nxt = 0 end
  redis.call("SET", KEYS[5], nxt)
end

local daily   = tonumber(redis.call("GET", KEYS[1]) or "0")
local monthly = tonumber(redis.call("GET", KEYS[2]) or "0")
local total   = tonumber(redis.call("GET", KEYS[3]) or "0")

if cost > 0 then
  daily = redis.call("INCRBY", KEYS[1], cost)
  redis.call("EXPIRE", KEYS[1], dailyTTL)
  monthly = redis.call("INCRBY", KEYS[2], cost)
  redis.call("EXPIRE", KEYS[2], monthTTL)
  total = redis.call("INCRBY", KEYS[3], cost)
end

return {daily, monthly, total}
`)

// RedisGate coordinates atomic cross-replica spend & concurrency limits in Redis.
type RedisGate struct {
	client   *redis.Client
	prefix   string
	leaseTTL int
}

// NewRedisGate connects to redisURL (redis:// or rediss://) and validates reachability.
func NewRedisGate(ctx context.Context, redisURL, keyPrefix string, leaseTTLSec int) (*RedisGate, error) {
	opts, err := redis.ParseURL(strings.TrimSpace(redisURL))
	if err != nil {
		return nil, fmt.Errorf("parse redis_url: %w", err)
	}
	client := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	if keyPrefix == "" {
		keyPrefix = "gemmux:"
	}
	if leaseTTLSec <= 0 {
		leaseTTLSec = 900
	}
	return &RedisGate{
		client:   client,
		prefix:   keyPrefix,
		leaseTTL: leaseTTLSec,
	}, nil
}

// Close closes the underlying Redis connection pool.
func (g *RedisGate) Close() error {
	if g == nil || g.client == nil {
		return nil
	}
	return g.client.Close()
}

func (g *RedisGate) keys(scopeKey, dayKey, monthKey string, isBG bool) []string {
	concSuffix := "conc"
	if isBG {
		concSuffix = "bg_conc"
	}
	return []string{
		g.prefix + "spent:daily:" + scopeKey + ":" + dayKey,
		g.prefix + "spent:monthly:" + scopeKey + ":" + monthKey,
		g.prefix + "spent:total:" + scopeKey,
		g.prefix + "inflight:deposit:" + scopeKey,
		g.prefix + "inflight:" + concSuffix + ":" + scopeKey,
	}
}

// TryReserve executes the atomic Redis Lua reservation check for one scope.
func (g *RedisGate) TryReserve(ctx context.Context, sKey string, now time.Time, depositMicro int64, isBG bool, budget config.BudgetConfig) error {
	dayKey := now.Format("2006-01-02")
	monthKey := now.Format("2006-01")
	maxConc := budget.MaxConcurrency
	if isBG {
		maxConc = budget.MaxBGConcurrency
	}
	res, err := reserveLua.Run(
		ctx, g.client,
		g.keys(sKey, dayKey, monthKey, isBG),
		depositMicro,
		catalog.USDToMicro(budget.DailyUSD),
		catalog.USDToMicro(budget.MonthlyUSD),
		catalog.USDToMicro(budget.TotalUSD),
		maxConc,
		g.leaseTTL,
	).Int64()
	if err != nil {
		return fmt.Errorf("redis reserve script: %w", err)
	}
	switch res {
	case 0:
		return nil
	case -1:
		return ErrConcurrencyExceeded
	case -2:
		return fmt.Errorf("%w: daily cap $%.2f reached (cluster)", ErrBudgetExceeded, budget.DailyUSD)
	case -3:
		return fmt.Errorf("%w: monthly cap $%.2f reached (cluster)", ErrBudgetExceeded, budget.MonthlyUSD)
	case -4:
		return fmt.Errorf("%w: total cap $%.2f reached (cluster)", ErrBudgetExceeded, budget.TotalUSD)
	default:
		return fmt.Errorf("unexpected redis reserve result %d", res)
	}
}

// ReleaseAndSettle atomically releases inflight deposit/slot and records settled spend in Redis.
func (g *RedisGate) ReleaseAndSettle(
	ctx context.Context,
	sKey string,
	now time.Time,
	releaseDeposit, actualCost int64,
	isBG, releaseSlot bool,
) (daily, monthly, total int64, err error) {
	dayKey := now.Format("2006-01-02")
	monthKey := now.Format("2006-01")
	slotFlag := 0
	if releaseSlot {
		slotFlag = 1
	}
	raw, err := settleLua.Run(
		ctx, g.client,
		g.keys(sKey, dayKey, monthKey, isBG),
		releaseDeposit,
		actualCost,
		slotFlag,
		int((48 * time.Hour).Seconds()),
		int((40 * 24 * time.Hour).Seconds()),
	).Slice()
	if err != nil {
		return 0, 0, 0, fmt.Errorf("redis settle script: %w", err)
	}
	if len(raw) == 3 {
		daily = toInt64(raw[0])
		monthly = toInt64(raw[1])
		total = toInt64(raw[2])
	}
	return daily, monthly, total, nil
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	default:
		return 0
	}
}
