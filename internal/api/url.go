package api

import (
	"context"
	"fmt"
	"net/http"
	"shortlink/internal/metrics"
	"shortlink/internal/model"
	"shortlink/pkg/validator"
	"time"

	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
)

type URLService interface {
	CreateURL(ctx context.Context, req model.CreateURLRequest) (*model.CreateURLResponse, error)
	GetURL(ctx context.Context, ShortCode string) (string, error)
}

type URLHandler struct {
	urlService URLService
	validator  *validator.CustomValidator // 👈 新增
	logger     *zap.Logger
	metrics    *metrics.Metrics
}

func NewURLHandler(urlService URLService, v *validator.CustomValidator, logger *zap.Logger, metrics *metrics.Metrics) *URLHandler {
	return &URLHandler{
		urlService: urlService,
		validator:  v,
		logger:     logger,
		metrics:    metrics,
	}
}

func (h *URLHandler) CreateURL(c echo.Context) error {
	start := time.Now()
	defer func() {
		duration := time.Since(start).Seconds()
		status := "2xx"
		if c.Response().Status >= 400 {
			status = fmt.Sprintf("%d", c.Response().Status)
		}
		h.metrics.HTTPRequestTotal.WithLabelValues("POST", "/api/url", status).Inc()
		h.metrics.HTTPRequestDuration.WithLabelValues("POST", "/api/url").Observe(duration)
	}() //  新增(t)
	var req model.CreateURLRequest
	if err := c.Bind(&req); err != nil {
		h.logger.Warn("请求绑定失败",
			zap.String("uri", c.Request().URL.Path),
			zap.String("error", err.Error()),
			zap.String("remote_ip", c.RealIP()),
		)
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid JSON format")
	}

	// 👇 手动校验，不再使用 c.Validate()
	if err := h.validator.Validate(&req); err != nil {
		// 记录详细校验错误（可用于监控异常请求）
		h.logger.Warn("请求参数校验失败",
			zap.String("uri", c.Request().URL.Path),
			zap.String("error", err.Error()),
			zap.String("remote_ip", c.RealIP()),
		)
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	resp, err := h.urlService.CreateURL(c.Request().Context(), req)
	if err != nil {
		h.metrics.URLCreateErrorTotal.Inc() // 记录失败请求(t)
		h.logger.Error("创建短链接失败",
			zap.Error(err),
			zap.String("original_url", req.OriginalURL),
			zap.String("custom_code", req.CustomCode),
		)
		return echo.NewHTTPError(http.StatusInternalServerError, "Internal server error")
	}
	h.metrics.URLCreateSuccessTotal.Inc() // 记录成功请求(t)

	return c.JSON(http.StatusCreated, resp)
}

func (h *URLHandler) Redirect(c echo.Context) error {

	start := time.Now()
	shortCode := c.Param("code")

	originalURL, err := h.urlService.GetURL(c.Request().Context(), shortCode)
	if err != nil {
		// 记录未找到的日志（可用于监控异常爬虫、测试等）
		h.logger.Warn("短链接未找到",
			zap.String("short_code", shortCode),
			zap.String("remote_ip", c.RealIP()),
			zap.String("user_agent", c.Request().UserAgent()),
		)
		// 直接返回 Echo 的 HTTP 错误（会由中间件统一处理）
		return echo.NewHTTPError(http.StatusNotFound, "Not found")
	}

	// 记录跳转指标
	h.metrics.URLRedirectTotal.Inc()

	// 记录 HTTP 指标
	duration := time.Since(start).Seconds()
	h.metrics.HTTPRequestTotal.WithLabelValues("GET", "/:code", "3xx").Inc()
	h.metrics.HTTPRequestDuration.WithLabelValues("GET", "/:code").Observe(duration)

	return c.Redirect(http.StatusPermanentRedirect, originalURL)
}
