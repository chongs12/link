package model

import "time"

// CreateURLRequest 创建短链接的请求参数
type CreateURLRequest struct {
	OriginalURL string `json:"original_url" validate:"required,url"`
	CustomCode  string `json:"custom_code,omitempty" validate:"omitempty,min=4,max=10,shortcode_safe,alphanum"`
	Duration    *int   `json:"duration,omitempty" validate:"omitempty,min=1,max=100"`
}

// CreateURLRequest 用于接收创建短链接的请求参数。
// - OriginalURL: 必填，原始长链接。
// - CustomCode: 可选，用户自定义的短码；若为空，则由系统生成随机短码。
// - Duration: 可选，短链接有效期（单位：天）；若为 nil 或未提供，则使用默认过期时间（如30天）。
type CreateURLResponse struct {
	ShortURL  string    `json:"short_url"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}
