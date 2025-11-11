// internal/service/url_service.go
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"shortlink/internal/model"
	"shortlink/internal/repo"
	"time"

	// 可选：用于判断唯一键冲突（PostgreSQL 示例）
	"github.com/lib/pq"
)

type ShortCodeGenerator interface {
	GenerateShortCode() string
}

type Cacher interface {
	SetURL(ctx context.Context, url repo.Url) error
	GetURL(ctx context.Context, shortCode string) (*repo.Url, error)
}

type URLService struct {
	querier            repo.Querier
	shortCodeGenerator ShortCodeGenerator
	defaultDuration    time.Duration
	cache              Cacher
	baseURL            string
}

func NewURLService(
	db *sql.DB,
	shortCodeGenerator ShortCodeGenerator,
	defaultDuration time.Duration,
	cache Cacher,
	baseURL string,
) *URLService {
	return &URLService{
		querier:            repo.New(db),
		shortCodeGenerator: shortCodeGenerator,
		defaultDuration:    defaultDuration,
		cache:              cache,
		baseURL:            baseURL,
	}
}

func (s *URLService) CreateURL(ctx context.Context, req model.CreateURLRequest) (*model.CreateURLResponse, error) {
	var shortCode string
	var isCustom bool
	var expiredAt time.Time

	// 处理自定义短码
	if req.CustomCode != "" {
		isAvailable, err := s.querier.IsShortCodeAvailable(ctx, req.CustomCode)
		if err != nil {
			return nil, err
		}
		if !isAvailable {
			return nil, fmt.Errorf("custom short code %q is not available", req.CustomCode)
		}
		shortCode = req.CustomCode
		isCustom = true
	} else {
		// ✅ 使用 Snowflake + Base62 直接生成，无需查重！
		shortCode = s.shortCodeGenerator.GenerateShortCode()
	}

	// 设置过期时间
	if req.Duration == nil {
		expiredAt = time.Now().Add(s.defaultDuration)
	} else {
		expiredAt = time.Now().Add(time.Hour * time.Duration(*req.Duration))
	}

	// 插入数据库
	url, err := s.querier.CreateURL(ctx, repo.CreateURLParams{
		OriginalUrl: req.OriginalURL,
		ShortCode:   shortCode,
		IsCustom:    isCustom,
		ExpiredAt:   expiredAt,
	})
	if err != nil {
		// ⚠️ 防御性处理：极小概率下（如时钟回拨、machineID重复）可能冲突
		if isDuplicateKeyError(err) {
			// 注意：Snowflake 理论上不应冲突，若发生说明部署有误
			return nil, fmt.Errorf("short code conflict (possible clock drift or duplicate machine ID)")
		}
		return nil, err
	}

	// 写入缓存
	if err := s.cache.SetURL(ctx, url); err != nil {
		// 缓存失败不影响主流程，可记录日志（此处为简化仍返回错误）
		return nil, fmt.Errorf("failed to cache URL: %w", err)
	}

	return &model.CreateURLResponse{
		ShortURL:  s.baseURL + "/" + shortCode,
		ExpiresAt: url.ExpiredAt,
	}, nil
}

func (s *URLService) GetURL(ctx context.Context, shortCode string) (string, error) {
	// 先查缓存
	url, err := s.cache.GetURL(ctx, shortCode)
	if err != nil {
		return "", err
	}
	if url != nil {
		return url.OriginalUrl, nil
	}

	// 缓存未命中，查数据库
	url2, err := s.querier.GetURLByShortCode(ctx, shortCode)
	if err != nil {
		return "", err
	}

	// 回种缓存
	if err := s.cache.SetURL(ctx, url2); err != nil {
		// 同样，可降级处理（这里仍报错）
		return "", fmt.Errorf("failed to cache URL after DB read: %w", err)
	}

	return url2.OriginalUrl, nil
}

func (s *URLService) DeleteURL(ctx context.Context) error {
	return s.querier.DeleteURLExpired(ctx)
}

// isDuplicateKeyError 判断是否为数据库唯一键冲突（PostgreSQL）
func isDuplicateKeyError(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}
