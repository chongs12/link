package application

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/signal"
	"shortlink/config"
	"shortlink/database"
	"shortlink/internal/api"
	"shortlink/internal/cache"
	"shortlink/internal/metrics"
	"shortlink/internal/middlewares"
	"shortlink/internal/repo"
	"shortlink/internal/service"
	"shortlink/pkg/logger"
	"shortlink/pkg/shortcode"
	"shortlink/pkg/validator"
	"strings"
	"syscall"
	"time"

	"github.com/bits-and-blooms/bloom/v3"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

// Application 是整个短链接服务的核心应用结构体，聚合所有组件
type Application struct {
	e                  *echo.Echo
	db                 *sql.DB
	redisClient        *cache.RedisCache
	urlService         *service.URLService
	urlHandler         *api.URLHandler
	cfg                *config.Config
	shortCodeGenerator service.ShortCodeGenerator // ✅ 改为接口类型！
	logger             *zap.Logger
	metrics            *metrics.Metrics
}

// Init 初始化应用：加载配置、连接数据库/Redis、注册路由等
func (a *Application) Init(filePath string) error {
	// 1. 加载配置文件
	cfg, err := config.LoadConfig(filePath)
	if err != nil {
		return fmt.Errorf("配置加载错误 ,%w", err)
	}
	a.cfg = cfg

	// 添加的日志初始化

	a.logger = logger.NewLogger(cfg.App.LogPath, zap.InfoLevel)

	// 2. 初始化数据库连接
	db, err := database.NewDB(cfg.Database)
	if err != nil {
		return err
	}
	a.db = db

	// 3. 初始化 Redis 客户端
	redisClient, err := cache.NewRedisCache(cfg.Redis)
	if err != nil {
		return err
	}
	a.redisClient = redisClient

	var shortCodeGen service.ShortCodeGenerator

	if a.cfg.ShortCode.Type == "snowflake" {
		shortCodeGen = shortcode.NewSnowflakeShortCode(a.cfg.ShortCode.MachineID)
	} else {
		shortCodeGen = shortcode.NewShortCode(a.cfg.ShortCode.Length)
	}
	if a.cfg.ShortCode.Type == "snowflake" {
		a.logger.Info("使用 Snowflake 短码生成器", zap.Int64("machine_id", a.cfg.ShortCode.MachineID))
	} else {
		a.logger.Info("使用随机短码生成器", zap.Int("length", a.cfg.ShortCode.Length))
	}

	bloomFilter := bloom.NewWithEstimates(100_000_000, 0.001)

	// 👇 从数据库加载现有有效短码
	activeCodes, err := repo.New(a.db).ListAllActiveShortCodes(context.Background())
	if err != nil {
		return fmt.Errorf("加载活跃短码失败: %w", err)
	}

	a.logger.Info("正在初始化布隆过滤器...", zap.Int("count", len(activeCodes)))
	for _, code := range activeCodes {
		bloomFilter.AddString(code)
	}
	a.logger.Info("布隆过滤器初始化完成", zap.Int("loaded", len(activeCodes)))

	a.shortCodeGenerator = shortCodeGen
	a.urlService = service.NewURLService(db, a.shortCodeGenerator, cfg.App.DefaultDuration, redisClient, cfg.App.BaseURL, bloomFilter)

	// 5. 初始化 HTTP 处理器
	a.metrics = metrics.NewMetrics()
	customValidator := validator.NewCustomValidator()
	a.urlHandler = api.NewURLHandler(a.urlService, customValidator, a.logger, a.metrics)

	// 6. 配置 Echo Web 服务器
	e := echo.New()
	e.Server.WriteTimeout = cfg.Server.WriteTimeout
	e.Server.ReadTimeout = cfg.Server.ReadTimeout
	e.Use(middleware.RequestID())
	// 全局限流中间件（每 IP 60 秒 100 次）
	rateLimiter := middlewares.NewRateLimiter(
		a.redisClient.Client(), // 注意：你需要暴露 re dis.Client()
		100,
		60,
		a.logger,
	)
	// 新增一个更严格的中间件（例如：每 IP 1 小时最多 50 次创建）
	strictRateLimiter := middlewares.NewRateLimiter(
		a.redisClient.Client(),
		50,
		3600, // 1小时
		a.logger,
	)
	e.Use(rateLimiter.Middleware())

	// 注册中间件
	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogURI:       true,
		LogStatus:    true,
		LogLatency:   true,
		LogMethod:    true,
		LogRemoteIP:  true,
		LogRequestID: true,
		LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
			method := v.Method
			uri := v.URI
			status := v.Status

			// 默认使用 Info
			logFunc := a.logger.Info

			// 判断是否是关键业务路径
			isImportant := false
			prefix := ""

			if method == "POST" && uri == "/api/url" {
				isImportant = true
				prefix = "✅ CREATE "
				// 可选：提升为 Warn 级别更醒目（不推荐，会污染错误日志）
				// logFunc = a.logger.Warn
			} else if method == "GET" && strings.HasPrefix(uri, "/") && !strings.HasPrefix(uri, "/metrics") && status == 308 {
				// 注意：Redirect 返回的是 308，所以可通过状态码判断
				isImportant = true
				prefix = "🔁 REDIRECT "
			}

			// 如果不是重要请求，降级为 Debug（可选）
			if !isImportant {
				logFunc = a.logger.Debug // 👈 关键：非关键请求用 Debug
			}

			logFunc(prefix+"HTTP 请求",
				zap.String("request_id", v.RequestID),
				zap.String("method", method),
				zap.String("uri", uri),
				zap.Int("status", status),
				zap.Duration("latency", v.Latency),
				zap.String("remote_ip", v.RemoteIP),
			)
			return nil
		},
	}))

	e.Use(middleware.Recover()) // 捕获 panic 避免服务崩溃
	e.Use(middleware.CORS())    // 支持跨域请求

	// 注册路由
	e.POST("/api/url", a.urlHandler.CreateURL, strictRateLimiter.Middleware()) // 创建短链接
	e.GET("/:code", a.urlHandler.Redirect)                                     // 短链接跳转
	a.e = e
	a.e.GET("/metrics", echo.WrapHandler(promhttp.Handler()))

	// 注册结构体校验器（用于 c.Validate()）
	// e.Validator = validator.NewCustomValidator()

	return nil
}

// Run 启动应用：并发启动服务、清理任务，并等待关闭信号
func (a *Application) Run() {
	go a.startServer() // 启动 HTTP 服务
	go a.Cleanup()     // 启动定时清理过期链接
	a.Shutdown()       // 监听系统信号，执行优雅关闭
}

// startServer 启动 HTTP 服务器
func (a *Application) startServer() {
	if err := a.e.Start(a.cfg.Server.Addr); err != nil {
		log.Println("HTTP 服务启动失败:", err)
	}
}

// Cleanup 定时清理数据库中已过期的短链接
func (a *Application) Cleanup() {
	ticker := time.NewTicker(a.cfg.App.CleanupInterval) // 根据配置定时触发
	defer ticker.Stop()

	for range ticker.C {
		if err := a.urlService.DeleteURL(context.Background()); err != nil {
			a.logger.Error("清理过期链接失败", zap.Error(err))
		}
	}
	// TODO: 可在此处补充关闭 db/redis（但主流程已处理）
}

// Shutdown 监听中断信号（如 Ctrl+C），执行优雅关闭
func (a *Application) Shutdown() {
	// 监听 SIGINT（Ctrl+C）和 SIGTERM（kill 命令）
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit // 阻塞等待信号

	// 延迟关闭数据库和 Redis（确保主逻辑完成后释放资源）
	defer func() {
		if err := a.db.Close(); err != nil {
			a.logger.Error("关闭数据库失败", zap.Error(err))
		}
	}()
	defer func() {
		if err := a.redisClient.Close(); err != nil {
			a.logger.Error("关闭 Redis 失败", zap.Error(err))
		}
	}()

	// 优雅关闭 HTTP 服务器（最多等待 5 秒）
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.e.Shutdown(ctx); err != nil {
		a.logger.Error("HTTP 服务关闭异常", zap.Error(err))
	}
	a.logger.Info("服务已优雅关闭")
}
