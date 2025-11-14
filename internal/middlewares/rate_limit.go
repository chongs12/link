// internal/middleware/rate_limit.go
package middlewares

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	// 滑动窗口：60秒内最多100次请求（可配置）
	DefaultLimit     = 100
	DefaultWindowSec = 60
)

type RateLimiter struct {
	redis  *redis.Client
	limit  int
	window time.Duration
	logger *zap.Logger
}

func NewRateLimiter(redis *redis.Client, limit int, windowSec int, logger *zap.Logger) *RateLimiter {
	return &RateLimiter{
		redis:  redis,
		limit:  limit,
		window: time.Duration(windowSec) * time.Second,
		logger: logger,
	}
}

func (rl *RateLimiter) Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if c.Request().URL.Path == "/metrics" {
				return next(c)
			} //后续可排除其他不需要限流的接口
			ip := c.RealIP()
			ua := c.Request().UserAgent()
			rl.logger.Info("【RATE LIMIT】请求进入限流中间件", zap.String("ip", ip), zap.String("user_agent", ua))
			key := fmt.Sprintf("rate_limit:%s", ip)

			ctx := context.Background()
			nowMs := time.Now().UnixMilli()           // ✅ 毫秒
			windowMs := rl.window.Milliseconds()      // 窗口毫秒数
			windowStartMs := nowMs - windowMs         // 窗口开始时间（毫秒）
			expireSec := int(rl.window.Seconds()) * 2 // 过期时间（秒）

			script := `
-- 清理窗口外的记录
redis.call('ZREMRANGEBYSCORE', KEYS[1], 0, ARGV[1])
-- 获取当前请求数
local count = redis.call('ZCARD', KEYS[1])
if count < tonumber(ARGV[2]) then
    -- 添加当前请求（score = 当前毫秒时间戳）
    redis.call('ZADD', KEYS[1], ARGV[3], ARGV[3])
    redis.call('EXPIRE', KEYS[1], ARGV[4])
    return count + 1
else
    return -1
end
`

			result, err := rl.redis.Eval(ctx, script, []string{key},
				windowStartMs, // ARGV[1]: 清理阈值（< windowStartMs 的都删）
				rl.limit,      // ARGV[2]: 最大请求数
				nowMs,         // ARGV[3]: 当前时间戳（作为 score 和 member）
				expireSec,     // ARGV[4]: 过期时间（秒）
			).Result()

			if err != nil {
				rl.logger.Warn("限流检查失败，放行", zap.Error(err))
				return next(c)
			}

			if result == int64(-1) {
				rl.logger.Warn("触发速率限制", zap.String("ip", ip))
				return c.JSON(http.StatusTooManyRequests, map[string]string{
					"error":               "too many requests",
					"retry_after_seconds": strconv.Itoa(int(rl.window.Seconds())),
				})
			}

			return next(c)
		}
	}
}
