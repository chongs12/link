package cache

import (
	"context"
	"encoding/json"
	"shortlink/config"
	"shortlink/internal/repo"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisCache struct {
	client *redis.Client
}

func NewRedisCache(cfg config.RedisConfig) (*RedisCache, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     cfg.Address,
		Password: cfg.Password,
		DB:       cfg.DB,
		PoolSize: cfg.Pool_Size, // 👈 应用配置
	})
	if err := client.Ping(context.Background()).Err(); err != nil {
		return nil, err
	}
	return &RedisCache{
		client: client,
	}, nil
}

// 在 cache/redis.go 的 SetURL 中
func (c *RedisCache) SetURL(ctx context.Context, url repo.Url) error {
	data, err := json.Marshal(url)
	if err != nil {
		return err
	}

	// ⭐ 关键：缓存 TTL 不等于业务过期时间！
	// 设置一个较长的缓存时间（比如 24 小时），但应用层会校验 ExpiredAt
	cacheTTL := 24 * time.Hour

	// 如果业务过期时间比 24h 还短，就用业务时间
	if time.Until(url.ExpiredAt) < cacheTTL {
		cacheTTL = time.Until(url.ExpiredAt)
	}

	if cacheTTL <= 0 {
		cacheTTL = 5 * time.Minute // 至少缓存 5 分钟（防瞬时过期）
	}

	if err := c.client.Set(ctx, url.ShortCode, data, cacheTTL).Err(); err != nil {
		return err
	}
	return nil
}

func (c *RedisCache) GetURL(ctx context.Context, shortCode string) (*repo.Url, error) {
	data, err := c.client.Get(ctx, shortCode).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var url repo.Url
	if err := json.Unmarshal(data, &url); err != nil {
		return nil, err
	}
	return &url, nil

}

func (c *RedisCache) Close() error {
	return c.client.Close()
}

func (c *RedisCache) DeleteURL(ctx context.Context, shortCode string) error {
	return c.client.Del(ctx, shortCode).Err()
}

// cache/redis.go
func (c *RedisCache) Client() *redis.Client {
	return c.client
}
