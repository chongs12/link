// internal/service/url_service.go
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"shortlink/internal/model"
	"shortlink/internal/repo"

	"time"

	"github.com/lib/pq"

	"github.com/redis/go-redis/v9"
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
	redisClient        *redis.Client // 👈 新增：用于执行 BF 命令

}

func NewURLService(
	db *sql.DB,
	shortCodeGenerator ShortCodeGenerator,
	defaultDuration time.Duration,
	cache Cacher,
	baseURL string,
	redisClient *redis.Client, // 👈 新增参数
	logger *zap.Logger,
) *URLService {
	return &URLService{
		querier:            repo.New(db),
		shortCodeGenerator: shortCodeGenerator,
		defaultDuration:    defaultDuration,
		cache:              cache,
		baseURL:            baseURL,
		logger:             logger,
		redisClient:        redisClient, // 👈 注入
	}
}

// checkBloomFilter 检查短码是否可能存在（true = 可能存在，false = 绝对不存在）
// // 若 Redis 不支持 BF 命令或出错，返回 true（安全降级：放行到缓存层）
// func (s *URLService) checkBloomFilter(ctx context.Context, shortCode string) (bool, error) {
// 	result, err := s.redisClient.Do(ctx, "BF.EXISTS", "shortcodes_bf", shortCode).Result()
// 	if err != nil {
// 		if strings.Contains(err.Error(), "unknown command") ||
// 			strings.Contains(err.Error(), "module not loaded") {
// 			s.logger.Warn("Redis does not support Bloom Filter, skipping...", zap.Error(err))

// 			return true, nil // 降级：当作可能存在
// 		}
// 		return false, fmt.Errorf("bloom filter check failed: %w", err)
// 	}

// 	// 💡 关键修复：兼容 int64、int、bool 等可能的返回类型
// 	switch v := result.(type) {
// 	case int64:
// 		return v == 1, nil
// 	case int:
// 		return v == 1, nil
// 	case bool:
// 		return v, nil // Redis 可能返回 true/false（RESP3）
// 	default:
// 		return false, fmt.Errorf("unexpected bloom filter response type: %T, value: %v", result, result)
// 	}
// }

// addToBloomFilter 将短码加入布隆过滤器（失败仅记录日志）
//
//	func (s *URLService) addToBloomFilter(ctx context.Context, shortCode string) {
//		err := s.redisClient.Do(ctx, "BF.ADD", "shortcodes_bf", shortCode).Err()
//		if err != nil {
//			s.logger.Warn("Failed to add short code to Bloom filter",
//				zap.String("short_code", shortCode),
//				zap.Error(err))
//			// 降级：不影响主流程
//		}
//	}
const (
	maxShortCodeRetries = 5 // 最多重试 5 次
)

var ErrShortCodeConflictTooManyTimes = errors.New("failed to generate unique short code after max retries")

func (s *URLService) CreateURL(ctx context.Context, req model.CreateURLRequest) (*model.CreateURLResponse, error) {

	var expiredAt time.Time

	if req.Duration == nil {
		expiredAt = time.Now().Add(s.defaultDuration)
	} else {
		expiredAt = time.Now().Add(time.Hour * time.Duration(*req.Duration))
	}

	// 处理自定义短码（不重试）
	if req.CustomCode != "" {
		isAvailable, err := s.querier.IsShortCodeAvailable(ctx, req.CustomCode)
		if err != nil {
			return nil, err
		}
		if !isAvailable {
			return nil, fmt.Errorf("custom short code %q is not available", req.CustomCode)
		}
		url, err := s.querier.CreateURL(ctx, repo.CreateURLParams{
			OriginalUrl: req.OriginalURL,
			ShortCode:   req.CustomCode,
			IsCustom:    true,
			ExpiredAt:   expiredAt,
		})
		if err != nil {
			return nil, err
		}
		if err := s.cache.SetURL(ctx, url); err != nil {
			s.logger.Warn("缓存写入失败（已降级）", zap.String("short_code", req.CustomCode), zap.Error(err))
		}
		return &model.CreateURLResponse{
			ShortURL:  s.baseURL + "/" + req.CustomCode,
			ExpiresAt: url.ExpiredAt,
		}, nil
	}

	// 👇 自动生成短码：带重试逻辑
	var shortCode string
	var url repo.Url
	var err error

	for attempt := 0; attempt <= maxShortCodeRetries; attempt++ {
		shortCode = s.shortCodeGenerator.GenerateShortCode()

		url, err = s.querier.CreateURL(ctx, repo.CreateURLParams{
			OriginalUrl: req.OriginalURL,
			ShortCode:   shortCode,
			IsCustom:    false,
			ExpiredAt:   expiredAt,
		})

		if err == nil {
			// 成功！跳出循环
			break
		}

		// 如果不是唯一键冲突，直接返回错误
		if !isDuplicateKeyError(err) {
			return nil, err
		}

		// 是冲突，且还有重试次数 → 继续
		if attempt < maxShortCodeRetries {
			s.logger.Debug("短码冲突，重试生成",
				zap.String("short_code", shortCode),
				zap.Int("attempt", attempt+1))
			// 可选：加微小 jitter 避免雪崩
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*10) * time.Millisecond):
				// 继续下一次重试
			}
		}
	}

	// 所有重试都失败了
	if err != nil {
		s.logger.Error("短码生成重试耗尽", zap.Error(err))
		return nil, ErrShortCodeConflictTooManyTimes
	}

	// 写入缓存（失败降级）
	if err := s.cache.SetURL(ctx, url); err != nil {
		s.logger.Warn("缓存写入失败（已降级）",
			zap.String("short_code", shortCode),
			zap.Error(err))
	}

	// ✅ 成功返回
	return &model.CreateURLResponse{
		ShortURL:  s.baseURL + "/" + shortCode,
		ExpiresAt: url.ExpiredAt,
	}, nil
}

func (s *URLService) GetURL(ctx context.Context, shortCode string) (string, error) {
	// s.logger.Info("📥 收到短码查询", zap.String("short_code", shortCode))

	// // 🔹 第一层：RedisBloom 快速过滤（替代本地 Bloom）
	// existsInBloom, err := s.checkBloomFilter(ctx, shortCode)
	// if err != nil {
	// 	s.logger.Warn("Bloom filter check error, falling back to cache", zap.Error(err))
	// 	// 注意：checkBloomFilter 内部已处理 unknown command，这里 err 是其他错误
	// 	// 为安全起见，我们仍继续走缓存（不提前返回）
	// } else if !existsInBloom {
	// 	s.logger.Info("🔍 Bloom filter says NOT EXISTS", zap.String("short_code", shortCode))
	// 	return "", errors.New("short code not found")
	// }

	// s.logger.Info("✅ Bloom filter passed, checking cache/DB", zap.String("short_code", shortCode))

	// 后续逻辑完全不变
	url, err := s.cache.GetURL(ctx, shortCode)
	if err != nil {
		s.logger.Warn("cache get failed, fallback to DB", zap.Error(err))
	}

	if url != nil {
		s.logger.Info("✅ 缓存命中", zap.String("code", shortCode))
		if url.OriginalUrl == "" {
			return "", errors.New("short code not found")
		}
		if url.ExpiredAt.Before(time.Now()) {
			_ = s.cache.DeleteURL(ctx, shortCode)
			return "", errors.New("short code expired")
		}
		return url.OriginalUrl, nil
	}

	url2, err := s.querier.GetURLByShortCode(ctx, shortCode)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			placeholder := repo.Url{
				ShortCode:   shortCode,
				OriginalUrl: "",
				ExpiredAt:   time.Now().Add(2 * time.Minute),
			}
			_ = s.cache.SetURL(ctx, placeholder)
			return "", errors.New("short code not found")
		}
		return "", err
	}

	if url2.ExpiredAt.Before(time.Now()) {
		_ = s.cache.DeleteURL(ctx, shortCode)
		return "", errors.New("short code expired")
	}

	_ = s.cache.SetURL(ctx, url2)
	return url2.OriginalUrl, nil
}

func (s *URLService) DeleteURL(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if err := s.querier.DeleteURLExpired(ctx); err != nil {
		return err
	}

	active, err := s.querier.ListAllActiveShortCodes(ctx)
	if err != nil {
		return err
	}
	activeSet := make(map[string]struct{}, len(active))
	for _, code := range active {
		activeSet[code] = struct{}{}
	}

	var cursor uint64
	for {
		keys, next, err := s.redisClient.Scan(ctx, cursor, "*", 1000).Result()
		if err != nil {
			break
		}
		cursor = next
		for _, k := range keys {
			val, err := s.redisClient.Get(ctx, k).Bytes()
			if err != nil {
				continue
			}
			var u repo.Url
			if json.Unmarshal(val, &u) != nil {
				continue
			}
			if u.ShortCode != k {
				continue
			}
			if _, ok := activeSet[k]; !ok {
				_ = s.cache.DeleteURL(ctx, k)
			}
		}
		if cursor == 0 {
			break
		}
	}
	return nil
}

func isDuplicateKeyError(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}
