package shortcode

import (
	"math/rand"
	"time"
)

const keyCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

type ShortCode struct {
	length int
	rng    *rand.Rand
}

func NewShortCode(length int) *ShortCode {
	return &ShortCode{
		length: length,
		rng:    rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

func (s *ShortCode) GenerateShortCode() string {
	charsetLen := len(keyCharset)
	result := make([]byte, s.length)
	for i := 0; i < s.length; i++ {
		result[i] = keyCharset[s.rng.Intn(charsetLen)]
	}
	return string(result)
}
