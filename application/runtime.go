// application/application.go
package application

import (
	"context"
	"database/sql"
	"shortlink/config"
	"shortlink/database"
	"shortlink/internal/api"
	"shortlink/internal/cache"
	"shortlink/internal/metrics"
	"shortlink/internal/middlewares"
	"shortlink/internal/service"
	"shortlink/pkg/logger"
	"shortlink/pkg/shortcode"
	"shortlink/pkg/validator" // ✅ 使用新 validator 包
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

type Container struct {
	DB                 *sql.DB
	Redis              *cache.RedisCache
	URLService         *service.URLService
	URLHandler         *api.URLHandler
	Cfg                *config.Config
	ShortCodeGenerator service.ShortCodeGenerator
	Logger             *zap.Logger
	Metrics            *metrics.Metrics
}

func BuildContainer(filePath string) (*Container, error) {
	cfg, err := config.LoadConfig(filePath)
	if err != nil {
		return nil, err
	}

	log := logger.NewLogger(cfg.App.LogPath, zap.InfoLevel)

	db, err := database.NewDB(cfg.Database)
	if err != nil {
		return nil, err
	}

	redisClient, err := cache.NewRedisCache(cfg.Redis, cfg.App.CacheTTL)
	if err != nil {
		return nil, err
	}

	var shortCodeGen service.ShortCodeGenerator
	if cfg.ShortCode.Type == "snowflake" {
		shortCodeGen = shortcode.NewSnowflakeShortCode(cfg.ShortCode.MachineID)
	} else {
		shortCodeGen = shortcode.NewShortCode(cfg.ShortCode.Length)
	}

	urlSvc := service.NewURLService(
		db,
		shortCodeGen,
		cfg.App.DefaultDuration,
		redisClient,
		cfg.App.BaseURL,
		redisClient.Client(),
		log,
	)

	m := metrics.NewMetrics()

	// ✅ 关键修改：使用新的 validator.New()
	v := validator.New() // ← 不再是 NewCustomValidator()

	handler := api.NewURLHandler(urlSvc, v, log, m)

	return &Container{
		DB:                 db,
		Redis:              redisClient,
		URLService:         urlSvc,
		URLHandler:         handler,
		Cfg:                cfg,
		ShortCodeGenerator: shortCodeGen,
		Logger:             log,
		Metrics:            m,
	}, nil
}

type HTTPServer struct {
	e *echo.Echo
}

func NewHTTPServer(c *Container) *HTTPServer {
	e := echo.New()
	e.Server.WriteTimeout = c.Cfg.Server.WriteTimeout
	e.Server.ReadTimeout = c.Cfg.Server.ReadTimeout

	e.Use(middleware.RequestID())

	rateLimiter := middlewares.NewRateLimiter(c.Redis.Client(), c.Cfg.Other.BaseLimit, c.Cfg.Other.BaseWindowSec, c.Logger)
	strictRateLimiter := middlewares.NewRateLimiter(c.Redis.Client(), c.Cfg.Other.StrictLimit, c.Cfg.Other.StrictWindowSec, c.Logger)

	e.Use(rateLimiter.Middleware())

	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogURI:       true,
		LogStatus:    true,
		LogLatency:   true,
		LogMethod:    true,
		LogRemoteIP:  true,
		LogRequestID: true,
		Skipper: func(ctx echo.Context) bool {
			return ctx.Path() == "/metrics"
		},
		LogValuesFunc: func(ctx echo.Context, v middleware.RequestLoggerValues) error {
			c.Logger.Info("HTTP 请求",
				zap.String("request_id", v.RequestID),
				zap.String("method", v.Method),
				zap.String("uri", v.URI),
				zap.Int("status", v.Status),
				zap.Duration("latency", v.Latency),
				zap.String("remote_ip", v.RemoteIP))
			return nil
		},
	}))

	e.Use(middleware.Recover())
	e.Use(middleware.CORS())

	e.POST("/api/url", c.URLHandler.CreateURL, strictRateLimiter.Middleware())
	e.GET("/:code", c.URLHandler.Redirect)
	e.GET("/metrics", echo.WrapHandler(promhttp.Handler()))

	return &HTTPServer{e: e}
}

type CleanupRunner struct {
	interval   time.Duration
	urlService interface {
		DeleteURL(ctx context.Context) error
	}
}

func NewCleanupRunner(interval time.Duration, svc interface {
	DeleteURL(ctx context.Context) error
}) *CleanupRunner {
	return &CleanupRunner{interval: interval, urlService: svc}
}

func (r *CleanupRunner) Run(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = r.urlService.DeleteURL(ctx)
		}
	}
}
