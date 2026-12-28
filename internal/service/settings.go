package service

import (
	"context"
	"strings"
)

const DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36"

func (c Config) UserAgent(ctx context.Context) (string, error) {
	var value string
	err := c.Reader().QueryRowContext(ctx, "SELECT COALESCE(user_agent, ?) FROM settings WHERE id=1", DefaultUserAgent).Scan(&value)
	return value, err
}

func (c Config) SetUserAgent(ctx context.Context, value string) (string, error) {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b == 0x7f || (b < 0x20 && b != '\t') {
			return "", InvalidInput("User-Agent 含有无效的 HTTP 请求头字符")
		}
	}
	value = strings.Trim(value, " \t")
	var effective string
	err := c.DB.QueryRowContext(ctx, `UPDATE settings SET user_agent=NULLIF(?, '') WHERE id=1
		RETURNING COALESCE(user_agent, ?)`, value, DefaultUserAgent).Scan(&effective)
	return effective, err
}
