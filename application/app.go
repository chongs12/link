package application

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"shortlink/config"
	"shortlink/database"
	"shortlink/internal/api"
	"shortlink/internal/cache"
	"shortlink/internal/metrics"
	"shortlink/internal/middlewares"
	"sync"

	"shortlink/internal/service"
	"shortlink/pkg/logger"
	"shortlink/pkg/shortcode"
	"shortlink/pkg/validator"
	"syscall"
	"time"

	// 🔻 删除了 github.com/bits-and-blooms/bloom/v3

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

type Application struct {
	e                  *echo.Echo
	db                 *sql.DB
	redisClient        *cache.RedisCache
	urlService         *service.URLService
	urlHandler         *api.URLHandler
	cfg                *config.Config
	shortCodeGenerator service.ShortCodeGenerator
	logger             *zap.Logger
	metrics            *metrics.Metrics
	ctx                context.Context
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
}

func (a *Application) Init(filePath string) error {
	// 1. 加载配置
	cfg, err := config.LoadConfig(filePath)
	if err != nil {
		return fmt.Errorf("配置加载错误: %w", err)
	}
	a.cfg = cfg

	// 2. 初始化日志
	a.logger = logger.NewLogger(cfg.App.LogPath, zap.InfoLevel)

	// 3. 初始化数据库
	db, err := database.NewDB(cfg.Database)
	if err != nil {
		return err
	}
	a.db = db

	// 4. 初始化 Redis 客户端
	redisClient, err := cache.NewRedisCache(cfg.Redis, cfg.App.CacheTTL)
	if err != nil {
		return err
	}
	a.redisClient = redisClient

	// if err := a.initBloomFilter(context.Background()); err != nil {
	// 	return fmt.Errorf("bloom filter 初始化失败: %w", err)
	// }

	// 5. 初始化短码生成器
	var shortCodeGen service.ShortCodeGenerator
	if a.cfg.ShortCode.Type == "snowflake" {
		shortCodeGen = shortcode.NewSnowflakeShortCode(a.cfg.ShortCode.MachineID)
		a.logger.Info("使用 Snowflake 短码生成器", zap.Int64("machine_id", a.cfg.ShortCode.MachineID))
	} else {
		shortCodeGen = shortcode.NewShortCode(a.cfg.ShortCode.Length)
		a.logger.Info("使用随机短码生成器", zap.Int("length", a.cfg.ShortCode.Length))
	}
	a.shortCodeGenerator = shortCodeGen

	// 🔸 关键修改：不再创建本地 BloomFilter！
	// 直接传入 redisClient 的底层 client 给 URLService
	a.urlService = service.NewURLService(
		db,
		a.shortCodeGenerator,
		cfg.App.DefaultDuration,
		redisClient,
		cfg.App.BaseURL,
		redisClient.Client(), // 👈 传入 *redis.Client
		a.logger,
	)

	// 6. 初始化处理器和中间件
	a.metrics = metrics.NewMetrics()
	customValidator := validator.NewCustomValidator()
	a.urlHandler = api.NewURLHandler(a.urlService, customValidator, a.logger, a.metrics)

	// 7. 配置 Echo
	e := echo.New()
	e.Server.WriteTimeout = cfg.Server.WriteTimeout
	e.Server.ReadTimeout = cfg.Server.ReadTimeout
	e.Use(middleware.RequestID())

	rateLimiter := middlewares.NewRateLimiter(
		a.redisClient.Client(),
		a.cfg.Other.BaseLimit,
		a.cfg.Other.BaseWindowSec,
		a.logger,
	)
	strictRateLimiter := middlewares.NewRateLimiter(
		a.redisClient.Client(),
		a.cfg.Other.StrictLimit,
		a.cfg.Other.StrictWindowSec,
		a.logger,
	)

	e.Use(rateLimiter.Middleware())
	// 替换原来的复杂 LogValuesFunc
    e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
        LogURI:       true,
        LogStatus:    true,
        LogLatency:   true,
        LogMethod:    true,
        LogRemoteIP:  true,
        LogRequestID: true,
        Skipper: func(c echo.Context) bool {
            if c.Path() == "/metrics" {
                return true
            }
            ua := c.Request().UserAgent()
            if ua != "" && (ua == "Prometheus" || ua == "Prometheus/" || ua == "curl/" ) {
                return true
            }
            return false
        },
        LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
            // 🟢 纯通用日志：不区分业务，统一 Info 级别
            a.logger.Info("HTTP 请求",
                zap.String("request_id", v.RequestID),
                zap.String("method", v.Method),
                zap.String("uri", v.URI),
                zap.Int("status", v.Status),
                zap.Duration("latency", v.Latency),
                zap.String("remote_ip", v.RemoteIP),
            )
            return nil
        },
    }))
	e.Use(middleware.Recover())
	e.Use(middleware.CORS())

	// 8. 注册路由
	e.POST("/api/url", a.urlHandler.CreateURL, strictRateLimiter.Middleware())
	e.GET("/:code", a.urlHandler.Redirect)
	e.GET("/metrics", echo.WrapHandler(promhttp.Handler()))
	a.e = e

	return nil
}

// Run / startServer / Cleanup / Shutdown 保持不变（无需修改）
func (a *Application) Run() {
	ctx, cancel := context.WithCancel(context.Background())
	a.ctx = ctx
	a.cancel = cancel

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		if err := a.e.Start(a.cfg.Server.Addr); err != nil && err != http.ErrServerClosed {
			a.logger.Error("HTTP 服务启动失败", zap.Error(err))
		}
	}()

	// 启动 Cleanup 前 Add(1)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done() // 退出时 Done()
		a.Cleanup(ctx)
	}()

	a.Shutdown()
}

func (a *Application) Cleanup(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.App.CleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.logger.Info("Cleanup 任务已停止")
			return
		case <-ticker.C:
			if err := a.urlService.DeleteURL(ctx); err != nil {
				a.logger.Error("清理过期链接失败", zap.Error(err))
			}
		}
	}
}
func (a *Application) Shutdown() {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	a.logger.Info("正在关闭服务...")

	// 1. 取消所有后台任务（包括 Cleanup）
	a.cancel()

	// 2. ⭐ 等待所有后台 goroutine 完全退出（特别是 Cleanup）
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		a.logger.Info("所有后台任务已安全退出")
	case <-time.After(10 * time.Second): // 可根据需要调整超时
		a.logger.Warn("等待后台任务退出超时，强制继续关闭")
	}

	// 3. 关闭 HTTP 服务
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.e.Shutdown(ctx); err != nil {
		a.logger.Error("HTTP 服务关闭异常", zap.Error(err))
	}

	// 4. 关闭 Redis 和 DB（此时可确保没有并发访问）
	if err := a.redisClient.Close(); err != nil {
		a.logger.Error("关闭 Redis 失败", zap.Error(err))
	}
	if err := a.db.Close(); err != nil {
		a.logger.Error("关闭数据库失败", zap.Error(err))
	}

	a.logger.Info("服务已优雅关闭")
}

// initBloomFilter 确保 Redis 中存在名为 "shortcodes_bf" 的 Bloom Filter
// 使用配置中的容量和误判率（若未配置，则使用合理默认值）
// func (a *Application) initBloomFilter(ctx context.Context) error {
// 	// 从配置读取 Bloom 参数（建议后续加到 config.App 下）
// 	capacity := int64(1_000_000) // 默认支持 100 万短码
// 	errorRate := 0.01            // 默认 1% 误判率

// 	// 可选：未来可扩展为 a.cfg.App.BloomCapacity / BloomErrorRate

// 	// 尝试创建 Bloom Filter
// 	err := a.redisClient.Client().Do(ctx, "BF.RESERVE", "shortcodes_bf", errorRate, capacity).Err()
// 	if err != nil {
// 		// 如果已存在，属于正常情况，忽略
// 		if strings.Contains(err.Error(), "item exists") {
// 			a.logger.Info("Bloom filter 'shortcodes_bf' 已存在，跳过创建")
// 			return nil
// 		}
// 		// 其他错误（如命令不存在）需上报
// 		if strings.Contains(err.Error(), "unknown command") ||
// 			strings.Contains(err.Error(), "module not loaded") {
// 			a.logger.Warn("Redis 未加载 RedisBloom 模块，Bloom Filter 功能将降级")
// 			return nil // 降级：不影响启动，URLService 会 fallback 到缓存层
// 		}
// 		return err
// 	}

// 	a.logger.Info("✅ Bloom filter 'shortcodes_bf' 创建成功",
// 		zap.Int64("capacity", capacity),
// 		zap.Float64("error_rate", errorRate))
// 	return nil
// }
