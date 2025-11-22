package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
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
	}()

	var req model.CreateURLRequest
	if err := c.Bind(&req); err != nil {
		h.logger.Warn("请求绑定失败",
			zap.String("uri", c.Request().URL.Path),
			zap.String("error", err.Error()),
			zap.String("remote_ip", c.RealIP()),
		)
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid JSON format")
	}

	// 👇 新增：API 层校验 CustomCode 字符集（纵深防御）
	if req.CustomCode != "" {
		if !shortcodeRegexp.MatchString(req.CustomCode) {
			h.logger.Warn("非法 CustomCode 字符",
				zap.String("custom_code", req.CustomCode),
				zap.String("remote_ip", c.RealIP()),
			)
			return echo.NewHTTPError(http.StatusBadRequest, "custom_code must contain only letters and digits")
		}
	}

	if err := h.validator.Validate(&req); err != nil {
		h.logger.Warn("请求参数校验失败",
			zap.String("uri", c.Request().URL.Path),
			zap.String("error", err.Error()),
			zap.String("remote_ip", c.RealIP()),
		)
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	resp, err := h.urlService.CreateURL(c.Request().Context(), req)
	if err != nil {
		h.metrics.URLCreateErrorTotal.Inc()
		h.logger.Error("创建短链接失败",
			zap.Error(err),
			zap.String("original_url", req.OriginalURL),
			zap.String("custom_code", req.CustomCode),
		)
		return echo.NewHTTPError(http.StatusInternalServerError, "Internal server error")
	}

	// ✅ 从 ShortURL 提取短码（如 https://ex.co/abc123 → abc123）
	shortCode := filepath.Base(resp.ShortURL)

	// ✅ 记录语义日志（使用 req.OriginalURL + 提取的 shortCode）
	h.logger.Info("✅ CREATE 短链接创建成功",
		zap.String("short_code", shortCode),
		zap.String("original_url", req.OriginalURL), // 来自请求体
		zap.String("short_url", resp.ShortURL),
		zap.String("request_id", c.Response().Header().Get(echo.HeaderXRequestID)),
		zap.String("remote_ip", c.RealIP()),
	)
	h.metrics.URLCreateSuccessTotal.Inc()
	return c.JSON(http.StatusCreated, resp)
}

func (h *URLHandler) Redirect(c echo.Context) error {
	start := time.Now()
	shortCode := c.Param("code")

	originalURL, err := h.urlService.GetURL(c.Request().Context(), shortCode)
	if err != nil {
		h.logger.Warn("短链接未找到",
			zap.String("short_code", shortCode),
			zap.String("remote_ip", c.RealIP()),
			zap.String("user_agent", c.Request().UserAgent()),
		)
		return echo.NewHTTPError(http.StatusNotFound, "Not found")
	}

	// 🔁 语义日志：记录跳转
	h.logger.Info("🔁 REDIRECT 短链接跳转",
		zap.String("short_code", shortCode),
		zap.String("original_url", originalURL),
		zap.String("request_id", c.Response().Header().Get(echo.HeaderXRequestID)),
		zap.String("remote_ip", c.RealIP()),
	)

	h.metrics.URLRedirectTotal.Inc()
	duration := time.Since(start).Seconds()
	h.metrics.HTTPRequestTotal.WithLabelValues("GET", "/:code", "3xx").Inc()
	h.metrics.HTTPRequestDuration.WithLabelValues("GET", "/:code").Observe(duration)

	return c.Redirect(http.StatusPermanentRedirect, originalURL)
}
