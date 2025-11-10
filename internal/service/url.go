package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"shortlink/internal/model"
	"shortlink/internal/repo"
	"time"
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

func NewURLService(db *sql.DB, ShortCodeGenerator ShortCodeGenerator, defaultDuration time.Duration, cache Cacher, baseURL string) *URLService {
	return &URLService{
		querier:            repo.New(db),
		shortCodeGenerator: ShortCodeGenerator,
		defaultDuration:    defaultDuration,
		cache:              cache,
		baseURL:            baseURL,
	}
}

func (s *URLService) CreateURL(ctx context.Context, req model.CreateURLRequest) (*model.CreateURLResponse, error) {
	var shortCode string
	var isCustom bool
	var expiredAt time.Time

	//判断是用户自定义吗？如果是就判断是不是可用，不是就自动生成
	if req.CustomCode != "" {
		isAvailabel, err := s.querier.IsShortCodeAvailable(ctx, req.CustomCode)
		if err != nil {
			return nil, err
		}
		if !isAvailabel {
			return nil, fmt.Errorf("short code is not available")
		}
		shortCode = req.CustomCode

		isCustom = true
	} else {
		code, err := s.getShortCode(ctx, 0)
		if err != nil {
			return nil, err
		}
		shortCode = code

	}

	//判断是否设置了过期时间，如果没有就使用默认的，有就使用用户设置的
	if req.Duration == nil {
		expiredAt = time.Now().Add(s.defaultDuration)
	} else {
		expiredAt = time.Now().Add(time.Hour * time.Duration(*req.Duration))
	}

	//插入数据库

	url, err := s.querier.CreateURL(ctx, repo.CreateURLParams{
		OriginalUrl: req.OriginalURL,
		ShortCode:   shortCode,
		IsCustom:    isCustom,
		ExpiredAt:   expiredAt,
	})
	if err != nil {
		return nil, err
	}

	//存入缓存
	if err := s.cache.SetURL(ctx, url); err != nil {
		return nil, err
	}
	return &model.CreateURLResponse{
		ShortURL:  s.baseURL + "/" + shortCode,
		ExpiresAt: url.ExpiredAt,
	}, nil

}

func (s *URLService) GetURL(ctx context.Context, ShortCode string) (string, error) {
	//先访问缓存
	url, err := s.cache.GetURL(ctx, ShortCode)
	if err != nil {
		return "", err
	}
	if url != nil {
		return url.OriginalUrl, nil
	}
	//访问数据库
	url2, err := s.querier.GetURLByShortCode(ctx, ShortCode)
	if err != nil {
		return "", err
	}
	//存入缓存
	if err := s.cache.SetURL(ctx, url2); err != nil {
		return "", err
	}
	return url2.OriginalUrl, nil

}

func (s *URLService) DeleteURL(ctx context.Context) error {
	return s.querier.DeleteURLExpired(ctx)

}

func (s *URLService) getShortCode(ctx context.Context, n int) (string, error) {
	if n > 5 {
		return "", errors.New("重试过多")
	}

	shortCode := s.shortCodeGenerator.GenerateShortCode()

	isAvailable, err := s.querier.IsShortCodeAvailable(ctx, shortCode)
	if err != nil {
		return "", err
	}

	if isAvailable {
		return shortCode, nil
	}

	return s.getShortCode(ctx, n+1)
}
