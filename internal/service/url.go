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

	"github.com/bits-and-blooms/bloom/v3"

	// 可选：用于判断唯一键冲突（PostgreSQL 示例）
	"github.com/lib/pq"
	"go.uber.org/zap"
)

type ShortCodeGenerator interface {
	GenerateShortCode() string
}

type Cacher interface {
	SetURL(ctx context.Context, url repo.Url) error
	GetURL(ctx context.Context, shortCode string) (*repo.Url, error)
	DeleteURL(ctx context.Context, shortCode string) error
}

type URLService struct {
	querier            repo.Querier
	shortCodeGenerator ShortCodeGenerator
	defaultDuration    time.Duration
	cache              Cacher
	baseURL            string
	logger             *zap.Logger
	bloomFilter        *bloom.BloomFilter
}

func NewURLService(
	db *sql.DB,
	shortCodeGenerator ShortCodeGenerator,
	defaultDuration time.Duration,
	cache Cacher,
	baseURL string,
	bloomFilter *bloom.BloomFilter,
) *URLService {
	return &URLService{
		querier:            repo.New(db),
		shortCodeGenerator: shortCodeGenerator,
		defaultDuration:    defaultDuration,
		cache:              cache,
		baseURL:            baseURL,
		logger:             zap.L(),
		bloomFilter:        bloomFilter,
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

	// 👇 关键：成功创建后，加入布隆过滤器
	s.bloomFilter.AddString(shortCode) // ✅ 线程安全！

	// 写入缓存
	if err := s.cache.SetURL(ctx, url); err != nil {
		// 仅记录日志，不中断流程
		s.logger.Warn("缓存写入失败（已降级）",
			zap.String("short_code", shortCode),
			zap.Error(err))
	}

	return &model.CreateURLResponse{
		ShortURL:  s.baseURL + "/" + shortCode,
		ExpiresAt: url.ExpiredAt,
	}, nil
}

func (s *URLService) GetURL(ctx context.Context, shortCode string) (string, error) {
	// 👇 第一层：布隆过滤器快速判断

	s.logger.Info("📥 收到短码查询", zap.String("short_code", shortCode))

	exists := s.bloomFilter.TestString(shortCode)
	s.logger.Info("🔍 布隆过滤器检查结果",
		zap.String("short_code", shortCode),
		zap.Bool("may_exist", exists))

	if !exists {
		return "", errors.New("short code not found")
	}

	s.logger.Info("✅ 布隆过滤器放行，继续查缓存/DB", zap.String("short_code", shortCode))

	// 1️⃣ 先查缓存
	url, err := s.cache.GetURL(ctx, shortCode)
	if err != nil {
		return "", err
	}

	// 缓存命中
	if url != nil {
		s.logger.Info("✅ 缓存命中", zap.String("code", shortCode))

		// 如果是“空值占位符”，说明短码不存在
		if url.OriginalUrl == "" {
			return "", errors.New("short code not found")
		}
		// 检查是否已过期（应用层校验）
		if url.ExpiredAt.Before(time.Now()) {
			// 过期了，删缓存，当作未命中
			_ = s.cache.DeleteURL(ctx, shortCode) // 我们稍后加这个方法
			return "", errors.New("short code expired")
		}
		return url.OriginalUrl, nil
	}

	// 2️⃣ 缓存未命中 → 查数据库
	url2, err := s.querier.GetURLByShortCode(ctx, shortCode)
	if err != nil {
		s.logger.Info("🔍 缓存未命中", zap.String("code", shortCode))
		if errors.Is(err, sql.ErrNoRows) {
			// ⭐ 关键：缓存“空结果”，防止穿透
			placeholder := repo.Url{
				ShortCode:   shortCode,
				OriginalUrl: "",                              // 标记为空
				ExpiredAt:   time.Now().Add(2 * time.Minute), // 只缓存 2 分钟
			}
			_ = s.cache.SetURL(ctx, placeholder) // 忽略错误，降级
			return "", errors.New("short code not found")
		}
		return "", err
	}

	// 3️⃣ 数据库查到 → 回种缓存
	_ = s.cache.SetURL(ctx, url2) // 降级处理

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
