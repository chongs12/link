// pkg/shortcode/snowflake_base62.go
package shortcode

import (
	"shortlink/pkg/base62" // 替换为你的模块路径
	"sync"

	"github.com/bwmarrin/snowflake"
)

type SnowflakeShortCode struct {
	node *snowflake.Node
	once sync.Once
}

func NewSnowflakeShortCode(machineID int64) *SnowflakeShortCode {
	return &SnowflakeShortCode{
		node: mustCreateNode(machineID),
	}
}

func mustCreateNode(machineID int64) *snowflake.Node {
	node, err := snowflake.NewNode(machineID)
	if err != nil {
		panic("failed to create snowflake node: " + err.Error())
	}
	return node
}

// Generate 生成 Base62 短码（如 "aB3x9K"）
func (s *SnowflakeShortCode) GenerateShortCode() string {
	id := s.node.Generate().Int64()
	return base62.Encode(id)
}

// Parse 从短码还原 Snowflake ID（可选，用于调试）
func (s *SnowflakeShortCode) Parse(code string) (int64, error) {
	return base62.Decode(code)
}
