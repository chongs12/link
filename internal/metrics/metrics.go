// internal/metrics/metrics.go
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

type Metrics struct {
	// HTTP 请求计数器（带标签）
	HTTPRequestTotal *prometheus.CounterVec

	// HTTP 请求延迟（直方图）
	HTTPRequestDuration *prometheus.HistogramVec

	// 业务指标
	URLCreateSuccessTotal prometheus.Counter
	URLCreateErrorTotal   prometheus.Counter
	URLRedirectTotal      prometheus.Counter
	URLCacheHitTotal      prometheus.Counter
	URLCacheMissTotal     prometheus.Counter
}

func NewMetrics() *Metrics {
	return &Metrics{
		HTTPRequestTotal: promauto.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total number of HTTP requests",
		}, []string{"method", "path", "status"}),

		HTTPRequestDuration: promauto.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request duration in seconds",
			Buckets: []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1.0},
		}, []string{"method", "path"}),

		URLCreateSuccessTotal: promauto.NewCounter(prometheus.CounterOpts{
			Name: "url_create_success_total",
			Help: "Total number of successful short URL creations",
		}),

		URLCreateErrorTotal: promauto.NewCounter(prometheus.CounterOpts{
			Name: "url_create_error_total",
			Help: "Total number of failed short URL creations",
		}),

		URLRedirectTotal: promauto.NewCounter(prometheus.CounterOpts{
			Name: "url_redirect_total",
			Help: "Total number of redirect requests",
		}),

		URLCacheHitTotal: promauto.NewCounter(prometheus.CounterOpts{
			Name: "url_cache_hit_total",
			Help: "Total number of cache hits",
		}),

		URLCacheMissTotal: promauto.NewCounter(prometheus.CounterOpts{
			Name: "url_cache_miss_total",
			Help: "Total number of cache misses",
		}),
	}
}
