// pkg/base62/base62.go
package base62

import "fmt"

const (
	base62Chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	base        = 62
)

// Encode 将 int64 转为 Base62 字符串
func Encode(num int64) string {
	if num == 0 {
		return "0"
	}

	var result []byte
	for num > 0 {
		result = append(result, base62Chars[num%base])
		num /= base
	}

	// 反转字符串（因为是从低位到高位计算的）
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}

	return string(result)
}

// Decode 将 Base62 字符串转回 int64（用于调试或反查）
func Decode(s string) (int64, error) {
	var num int64 = 0
	for _, c := range s {
		idx := -1
		for i, char := range base62Chars {
			if char == c {
				idx = i
				break
			}
		}
		if idx == -1 {
			return 0, fmt.Errorf("invalid base62 character: %c", c)
		}
		num = num*base + int64(idx)
	}
	return num, nil
}
