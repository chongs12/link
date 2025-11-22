// internal/middleware/rate_limit.go
package middlewares

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	DefaultLimit     = 100
	DefaultWindowSec = 60

	// 预定义 Lua 脚本（滑动窗口限流）
	rateLimitScript = `
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
local count = redis.call('ZCARD', KEYS[1])
if count >= tonumber(ARGV[2]) then
    return -1
end
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[4])
redis.call('EXPIRE', KEYS[1], ARGV[5])
return count + 1
`
)

var (
	// 全局单调递增计数器，用于生成轻量唯一 ID
	globalCounter int64
)

// isValidIP 检查是否为合法公网或私网 IPv4/IPv6 地址
func isValidIP(ip string) bool {
	if ip == "" || ip == "unknown" {
		return false
	}
	parsed := net.ParseIP(ip)
	return parsed != nil
}

type RateLimiter struct {
	redis     *redis.Client
	limit     int
	window    time.Duration
	logger    *zap.Logger
	scriptSHA string // 预加载的脚本 SHA1
}

func NewRateLimiter(redis *redis.Client, limit int, windowSec int, logger *zap.Logger) *RateLimiter {
	rl := &RateLimiter{
		redis:  redis,
		limit:  limit,
		window: time.Duration(windowSec) * time.Second,
		logger: logger,
	}

	// 预加载 Lua 脚本，获取 SHA1
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if sha, err := rl.redis.ScriptLoad(ctx, rateLimitScript).Result(); err == nil {
		rl.scriptSHA = sha
		logger.Info("Rate limit Lua script loaded", zap.String("sha1", sha))
	} else {
		logger.Warn("Failed to preload rate limit script, fallback to EVAL", zap.Error(err))
	}

	return rl
}

func (rl *RateLimiter) Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if c.Request().URL.Path == "/metrics" {
				return next(c)
			}

			ip := c.RealIP()
			var key string

			// 对非法或无法识别的 IP，使用固定兜底 key（防止 DoS 利用 unknown）
			if !isValidIP(ip) {
				key = "rate_limit:invalid_ip"
				rl.logger.Debug("Invalid or missing IP, using fallback key", zap.String("raw_ip", ip))
			} else {
				key = fmt.Sprintf("rate_limit:%s", ip)
			}

			// ✅ 使用请求上下文，支持客户端取消或超时
			ctx := c.Request().Context()

			nowMs := time.Now().UnixMilli()
			windowStartMs := nowMs - rl.window.Milliseconds()
			expireSec := int(rl.window.Seconds()) * 2

			// ✅ 轻量唯一 member：时间戳 + 全局原子计数器
			member := fmt.Sprintf("%d-%d", nowMs, atomic.AddInt64(&globalCounter, 1))

			// 执行限流脚本（优先用 EVALSHA，失败则回退到 EVAL）
			var result interface{}
			var err error

			if rl.scriptSHA != "" {
				result, err = rl.redis.EvalSha(ctx, rl.scriptSHA, []string{key},
					windowStartMs, rl.limit, nowMs, member, expireSec,
				).Result()
				// 如果 SHA 不存在（如 Redis 重启），回退到 EVAL
				if err != nil && isNOSCRIPTError(err) {
					rl.logger.Debug("Redis script SHA missing, falling back to EVAL")
					result, err = rl.redis.Eval(ctx, rateLimitScript, []string{key},
						windowStartMs, rl.limit, nowMs, member, expireSec,
					).Result()
				}
			} else {
				result, err = rl.redis.Eval(ctx, rateLimitScript, []string{key},
					windowStartMs, rl.limit, nowMs, member, expireSec,
				).Result()
			}

			if err != nil {
				rl.logger.Error("Redis rate limit execution failed",
					zap.String("ip", ip),
					zap.String("key", key),
					zap.Error(err))
				return c.JSON(http.StatusTooManyRequests, map[string]any{
					"error":               "system busy, please try again later",
					"retry_after_seconds": int(rl.window.Seconds()),
				})
			}

			if result == int64(-1) {
				rl.logger.Warn("Rate limit exceeded",
					zap.String("ip", ip),
					zap.String("key", key))
				return c.JSON(http.StatusTooManyRequests, map[string]any{
					"error":               "too many requests",
					"retry_after_seconds": int(rl.window.Seconds()),
				})
			}

			return next(c)
		}
	}
}

// isNOSCRIPTError 判断是否为 Redis 的 NOSCRIPT 错误（脚本未加载）
func isNOSCRIPTError(err error) bool {
	return err != nil && redis.HasErrorPrefix(err, "NOSCRIPT")
}
