// config/config.go
package config

import (
	"fmt"
	"shortlink/pkg/validator"
	"strings"
	"time"

	"github.com/spf13/viper"
)

const (
	ShortCodeTypeRandom    = "random"
	ShortCodeTypeSnowflake = "snowflake"
)

type Config struct {
	Database  DatabaseConfig  `mapstructure:"database" validate:"required"`
	Redis     RedisConfig     `mapstructure:"redis" validate:"required"`
	Server    ServerConfig    `mapstructure:"server" validate:"required"`
	App       AppConfig       `mapstructure:"app" validate:"required"`
	ShortCode ShortCodeConfig `mapstructure:"short_code" validate:"required"`
	Logger    LogConfig       `mapstructure:"logger" validate:"required"`
	Email     EmailConfig     `mapstructure:"email" validate:"required"`
	JWT       JWTConfig       `mapstructure:"jwt" validate:"required"`
	RandNum   RandNumConfig   `mapstructure:"rand_num" validate:"required"`
	Other     OtherConfig     `mapstructure:"other" validate:"required"` // 修复拼写
}

var Cfg *Config

func LoadConfig(filePath string) (*Config, error) {
	viper.SetConfigFile(filePath)
	viper.SetEnvPrefix("URL_SHORTENER")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()

	if err := viper.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var cfg Config
	if err := viper.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// 使用显式构造的 validator
	v := validator.New()
	if err := v.Validate(&cfg); err != nil {
		return nil, fmt.Errorf("configuration validation failed: %w", err)
	}

	// 补充结构体级校验（替代 required_if）
	if err := cfg.ShortCode.Validate(); err != nil {
		return nil, fmt.Errorf("short_code validation failed: %w", err)
	}

	return &cfg, nil
}

// --- 各配置结构体（保持原有 tag，移除 problematic validate）---

type DatabaseConfig struct {
	Driver       string `mapstructure:"driver" validate:"required,oneof=postgres mysql sqlite3"`
	Host         string `mapstructure:"host" validate:"required,hostname|ip"`
	Port         int    `mapstructure:"port" validate:"required,min=1,max=65535"`
	User         string `mapstructure:"user" validate:"required"`
	Password     string `mapstructure:"password" validate:"required"`
	DBName       string `mapstructure:"dbname" validate:"required"`
	SSLMode      string `mapstructure:"ssl_mode" validate:"required,oneof=disable allow prefer require verify-ca verify-full"`
	MaxIdleConns int    `mapstructure:"max_idle_conns" validate:"min=0"`
	MaxOpenConns int    `mapstructure:"max_open_conns" validate:"min=0"`
}

func (d DatabaseConfig) DSN() string {
	return fmt.Sprintf("%s://%s:%s@%s:%d/%s?sslmode=%s", d.Driver, d.User, d.Password, d.Host, d.Port, d.DBName, d.SSLMode)
}

type LogConfig struct {
	Level string `mapstructure:"level" validate:"required,oneof=debug info warn error"`
}

type RandNumConfig struct {
	Length int `mapstructure:"length" validate:"required,min=4,max=12"`
}

type JWTConfig struct {
	Secret   string        `mapstructure:"secret" validate:"required,min=32"`
	Duration time.Duration `mapstructure:"duration" validate:"required,gt=0s"`
}

type RedisConfig struct {
	Address           string        `mapstructure:"address" validate:"required,hostname_port"`
	Password          string        `mapstructure:"password"`
	DB                int           `mapstructure:"db" validate:"min=0"`
	UrlDuration       time.Duration `mapstructure:"url_duration" validate:"required,gt=0s"`
	EmailCodeDuration time.Duration `mapstructure:"email_code_duration" validate:"required,gt=0s"`
	Pool_Size         int           `mapstructure:"pool_size" validate:"required,min=1"`
}

type EmailConfig struct {
	Password    string `mapstructure:"password" validate:"required"`
	Username    string `mapstructure:"username" validate:"required,email"`
	HostAddress string `mapstructure:"host_address" validate:"required,hostname"`
	HostPort    string `mapstructure:"host_port" validate:"required,port_str"`
	Subject     string `mapstructure:"subject" validate:"required"`
	TestMail    string `mapstructure:"test_mail" validate:"required,email"`
}

type ServerConfig struct {
	Addr         string        `mapstructure:"addr" validate:"required,hostname_port"`
	WriteTimeout time.Duration `mapstructure:"write_timeout" validate:"required,gt=0s"`
	ReadTimeout  time.Duration `mapstructure:"read_timeout" validate:"required,gt=0s"`
}

type AppConfig struct {
	BaseURL          string        `mapstructure:"base_url" validate:"required,url,safe_baseurl"`
	DefaultDuration  time.Duration `mapstructure:"default_duration" validate:"required,gt=0s"`
	SyncViewDuration time.Duration `mapstructure:"sync_view_duration" validate:"required,gt=0s"`
	CleanupInterval  time.Duration `mapstructure:"cleanup_interval" validate:"required,gt=0s"`
	LogPath          string        `mapstructure:"log_path" validate:"required"`
	CacheTTL         time.Duration `mapstructure:"cache_ttl" validate:"required,gt=0s"`
}

type ShortCodeConfig struct {
	Type      string `mapstructure:"type" validate:"required,oneof=random snowflake"`
	Length    int    `mapstructure:"length"`     // 移除 validate tag
	MachineID int64  `mapstructure:"machine_id"` // 移除 validate tag
}

// Validate 实现结构体级校验，替代 required_if
func (s ShortCodeConfig) Validate() error {
	switch s.Type {
	case ShortCodeTypeRandom:
		if s.Length < 4 || s.Length > 12 {
			return fmt.Errorf("length must be between 4 and 12 for type 'random'")
		}
		if s.MachineID != 0 {
			return fmt.Errorf("machine_id must be 0 for type 'random', got %d", s.MachineID)
		}
	case ShortCodeTypeSnowflake:
		if s.Length != 0 {
			// snowflake 长度由算法决定，不应由用户配置
			return fmt.Errorf("length is not configurable for type 'snowflake'")
		}
		if s.MachineID < 0 || s.MachineID > 1023 {
			return fmt.Errorf("machine_id must be between 0 and 1023 for type 'snowflake', got %d", s.MachineID)
		}
	default:
		return fmt.Errorf("invalid short code type: %s", s.Type)
	}
	return nil
}

type OtherConfig struct { // 修复拼写：Otherfig → OtherConfig
	BaseLimit       int `mapstructure:"base_limit" validate:"required"`
	StrictLimit     int `mapstructure:"strict_limit" validate:"required"`
	BaseWindowSec   int `mapstructure:"base_window_sec" validate:"required"`
	StrictWindowSec int `mapstructure:"strict_window_sec" validate:"required"`
}
