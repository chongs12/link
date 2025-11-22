// pkg/validator/validator.go
package validator

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
)

var validate *validator.Validate

func init() {
	validate = validator.New()

	// 注册自定义验证器：字符串形式的端口（如 "587"）
	_ = validate.RegisterValidation("port_str", func(fl validator.FieldLevel) bool {
		portStr := fl.Field().String()
		if portStr == "" {
			return false
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			return false
		}
		return port >= 1 && port <= 65535
	})

	var shortcodeRegexp = regexp.MustCompile(`^[a-zA-Z0-9]+$`)

	_ = validate.RegisterValidation("shortcode_safe", func(fl validator.FieldLevel) bool {
		code := fl.Field().String()
		if code == "" {
			return false
		}
		return shortcodeRegexp.MatchString(code)
	})

	// 自定义：BaseURL 不能以 / 结尾
	_ = validate.RegisterValidation("safe_baseurl", func(fl validator.FieldLevel) bool {
		uStr := fl.Field().String()
		if uStr == "" {
			return false
		}

		// 不能以 / 结尾
		if strings.HasSuffix(uStr, "/") {
			return false
		}

		parsed, err := url.Parse(uStr)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return false
		}

		// 只允许 http/https
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return false
		}

		// 关键：检查 host 是否为公网可路由
		return isPubliclyRoutableHost(parsed.Host)
	})
}

// isPubliclyRoutableHost 检查 host 是否为公网可路由地址
func isPubliclyRoutableHost(host string) bool {
	// 分离 host 和 port
	hostWithoutPort := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostWithoutPort = h
	}

	// 解析为 IP（如果是域名，先跳过；但若解析出私有 IP 也应拒绝）
	ip := net.ParseIP(hostWithoutPort)
	if ip == nil {
		// 是域名，暂时认为“可能安全”（生产中建议结合 DNS 解析 + IP 校验）
		// 但禁止明显危险的域名如 "localhost"
		lower := strings.ToLower(hostWithoutPort)
		return lower != "localhost" &&
			!strings.HasSuffix(lower, ".local") &&
			!strings.HasPrefix(lower, "127.") // 防止 127.0.0.1 形式混入
	}

	// 如果是 IPv4 或 IPv6，检查是否为私有/保留地址
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsUnspecified() {
		return false
	}

	// 特殊保留地址段（额外防护）
	privateCIDRs := []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"224.0.0.0/4", // 多播
		"::1/128",     // IPv6 loopback
		"fc00::/7",    // IPv6 private
		"fe80::/10",   // IPv6 link-local
	}

	for _, cidr := range privateCIDRs {
		_, ipNet, _ := net.ParseCIDR(cidr)
		if ipNet.Contains(ip) {
			return false
		}
	}

	return true
}

type CustomValidator struct {
	validator *validator.Validate
}

func NewCustomValidator() *CustomValidator {
	return &CustomValidator{
		validator: validate, // ✅ 使用带自定义规则的全局实例
	}
}

func (c *CustomValidator) Validate(i interface{}) error {
	if i == nil {
		return nil
	}
	return c.validator.Struct(i)
}
