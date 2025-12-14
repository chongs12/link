// pkg/validator/validator.go
package validator

import (
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
)

// Validator 封装 validator 实例，支持依赖注入
type Validator struct {
	v *validator.Validate
}

// New 创建带自定义规则的 validator
func New() *Validator {
	v := validator.New()

	devMode := os.Getenv("DEV_MODE") == "true"

	// 自定义验证器：port_str
	_ = v.RegisterValidation("port_str", func(fl validator.FieldLevel) bool {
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

	// shortcode_safe：仅字母数字
	var shortcodeRegexp = regexp.MustCompile(`^[a-zA-Z0-9]+$`)
	_ = v.RegisterValidation("shortcode_safe", func(fl validator.FieldLevel) bool {
		code := fl.Field().String()
		return code != "" && shortcodeRegexp.MatchString(code)
	})

	// safe_baseurl：强化 SSRF 防护（解析 DNS 并校验所有 IP）
	_ = v.RegisterValidation("safe_baseurl", func(fl validator.FieldLevel) bool {
		uStr := fl.Field().String()
		if uStr == "" {
			return false
		}

		if strings.HasSuffix(uStr, "/") {
			return false
		}

		parsed, err := url.Parse(uStr)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return false
		}

		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return false
		}
		if devMode {
			return true
		}

		return isPubliclyRoutableHost(parsed.Host)
	})

	return &Validator{v: v}
}

// isPubliclyRoutableHost 解析 host 并确保所有 IP 均为公网地址
func isPubliclyRoutableHost(host string) bool {
	hostWithoutPort := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostWithoutPort = h
	}

	lower := strings.ToLower(hostWithoutPort)
	if lower == "localhost" ||
		strings.HasSuffix(lower, ".local") ||
		strings.HasPrefix(lower, "127.") {
		return false
	}

	// 尝试解析为 IP（如 192.168.1.1）
	if ip := net.ParseIP(hostWithoutPort); ip != nil {
		return isPublicIP(ip)
	}

	// 是域名：必须能解析，且所有 A/AAAA 记录均为公网 IP
	ips, err := net.LookupIP(hostWithoutPort)
	if err != nil {
		return false // 无法解析视为不安全
	}

	for _, ip := range ips {
		if !isPublicIP(ip) {
			return false
		}
	}
	return true
}

// isPublicIP 判断是否为公网 IP
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}

	ip = ip.To16() // 统一为 16 字节表示（便于处理 IPv4-mapped）

	// 检查 IPv4-mapped IPv6 地址
	if ip.To4() != nil {
		// 实际是 IPv4，用 IPv4 逻辑判断
		return isPublicIPv4(ip.To4())
	}

	// 纯 IPv6
	if ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsUnspecified() {
		return false
	}

	privateCIDRs := []string{
		"fc00::/7",  // Unique Local Addresses
		"fe80::/10", // Link-local
		"ff00::/8",  // Multicast (optional, but often blocked)
		"::/128",    // Unspecified
		"::1/128",   // Loopback
	}

	for _, cidr := range privateCIDRs {
		_, ipNet, _ := net.ParseCIDR(cidr)
		if ipNet != nil && ipNet.Contains(ip) {
			return false
		}
	}
	return true
}

func isPublicIPv4(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsUnspecified() {
		return false
	}

	// 补充传统私有 CIDR（有些可能未被 IsPrivate 覆盖）
	privateCIDRs := []string{
		"0.0.0.0/8",
		"100.64.0.0/10",
		"198.18.0.0/15",
		"224.0.0.0/4", // Multicast
	}
	for _, cidr := range privateCIDRs {
		_, ipNet, _ := net.ParseCIDR(cidr)
		if ipNet != nil && ipNet.Contains(ip) {
			return false
		}
	}
	return true
}

// Validate 执行结构体校验
func (val *Validator) Validate(i interface{}) error {
	if i == nil {
		return nil
	}
	return val.v.Struct(i)
}
