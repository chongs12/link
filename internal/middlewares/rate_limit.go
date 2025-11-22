// internal/middleware/rate_limit.go
package middlewares

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

// var globalCounter uint64 // 全局单调递增计数器，用于生成唯一后缀

const (
	DefaultLimit     = 100
	DefaultWindowSec = 60
)

type RateLimiter struct {
	redis         *redis.Client
	limit         int
	window        time.Duration
	logger        *zap.Logger
	localLimiters sync.Map // map[string]*rate.Limiter
}

func NewRateLimiter(redis *redis.Client, limit int, windowSec int, logger *zap.Logger) *RateLimiter {
	return &RateLimiter{
		redis:  redis,
		limit:  limit,
		window: time.Duration(windowSec) * time.Second,
		logger: logger,
	}
}

// getLocalLimiter 获取或创建基于 IP 的本地令牌桶限流器
func (rl *RateLimiter) getLocalLimiter(ip string) *rate.Limiter {
	key := "local:" + ip
	if limiter, ok := rl.localLimiters.Load(key); ok {
		return limiter.(*rate.Limiter)
	}

	// 计算每秒速率：例如 100 次 / 60 秒 ≈ 1.67 req/s
	r := float64(rl.limit) / rl.window.Seconds()
	// 限制 burst 防止过大突发（可选优化）
	maxBurst := rl.limit
	if maxBurst > 50 {
		maxBurst = 50
	}

	newLimiter := rate.NewLimiter(rate.Limit(r), maxBurst)

	actual, loaded := rl.localLimiters.LoadOrStore(key, newLimiter)
	if loaded {
		return actual.(*rate.Limiter)
	}
	return newLimiter
}

func (rl *RateLimiter) Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if c.Request().URL.Path == "/metrics" {
				return next(c)
			}

			ip := c.RealIP()
			if ip == "" {
				ip = "unknown"
			}

			// 使用 IP 作为限流键（简单可靠）
			key := fmt.Sprintf("rate_limit:%s", ip)

			ctx := context.Background()
			nowMs := time.Now().UnixMilli()
			windowStartMs := nowMs - rl.window.Milliseconds()
			expireSec := int(rl.window.Seconds()) * 2

			member := uuid.New().String()

			script := `
-- 清理窗口外的记录（score < windowStartMs）
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
-- 获取当前窗口内请求数
local count = redis.call('ZCARD', KEYS[1])
if count < tonumber(ARGV[2]) then
    -- 添加唯一 member，score = 当前毫秒时间戳
    redis.call('ZADD', KEYS[1], ARGV[3], ARGV[4])
    redis.call('EXPIRE', KEYS[1], ARGV[5])
    return count + 1
else
    return -1
end
`

			result, err := rl.redis.Eval(ctx, script, []string{key},
				windowStartMs, // ARGV[1]: 清理阈值
				rl.limit,      // ARGV[2]: 最大请求数
				nowMs,         // ARGV[3]: score
				member,        // ARGV[4]: 唯一 member
				expireSec,     // ARGV[5]: 过期时间（秒）
			).Result()

			if err != nil {
				// ❗ Redis 限流失败：降级到本地令牌桶（Fail-Closed with fallback）
				rl.logger.Warn("Redis 限流失效，降级到本地限流", zap.String("ip", ip), zap.Error(err))

				localLimiter := rl.getLocalLimiter(ip)
				if !localLimiter.Allow() {
					rl.logger.Warn("本地限流触发", zap.String("ip", ip))
					return c.JSON(http.StatusTooManyRequests, map[string]any{
						"error":               "too many requests",
						"retry_after_seconds": int(rl.window.Seconds()),
					})
				}
				// 本地限流未满，允许请求通过
				return next(c)
			}

			if result == int64(-1) {
				rl.logger.Warn("Redis 限流触发", zap.String("ip", ip))
				return c.JSON(http.StatusTooManyRequests, map[string]any{
					"error":               "too many requests",
					"retry_after_seconds": int(rl.window.Seconds()),
				})
			}

			return next(c)
		}
	}
}
