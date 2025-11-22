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
	client   *redis.Client
	cacheTTL time.Duration
}

func NewRedisCache(redisCfg config.RedisConfig, cacheTTL time.Duration) (*RedisCache, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     redisCfg.Address,
		Password: redisCfg.Password,
		DB:       redisCfg.DB,
		PoolSize: redisCfg.Pool_Size,
	})
	if err := client.Ping(context.Background()).Err(); err != nil {
		return nil, err
	}
	return &RedisCache{
		client:   client,
		cacheTTL: cacheTTL, // ✅ 安全赋值
	}, nil
}

func (c *RedisCache) SetURL(ctx context.Context, url repo.Url) error {
    data, err := json.Marshal(url)
    if err != nil {
        return err
    }
    ttl := time.Until(url.ExpiredAt)
    if ttl <= 0 {
        ttl = time.Second
    }
    if ttl > c.cacheTTL {
        ttl = c.cacheTTL
    }
    return c.client.Set(ctx, url.ShortCode, data, ttl).Err()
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
