package settings

import (
	"context"
	"fmt"
	"strings"

	"sinuo/internal/service"
)

// validateLANAccessSettingUpdates 校验保存后的最终状态，允许在同一批设置中开启局域网访问并设置令牌。
func (d Dependencies) validateLANAccessSettingUpdates(ctx context.Context, updates []UpdateSettingInput) error {
	if d.Service == nil {
		return nil
	}

	lanAccess := d.lanAccessEnabled(ctx)
	token, err := d.Service.GetValue(ctx, service.CategoryAuth, "token")
	if err != nil {
		return fmt.Errorf("读取访问鉴权设置失败: %w", err)
	}
	if strings.TrimSpace(token) == "" && d.Config != nil {
		token = d.Config.Auth.Token
	}

	for _, update := range updates {
		switch {
		case update.Category == service.CategoryServer && update.Key == "lan_access":
			lanAccess = service.ParseBool(update.Value, false)
		case update.Category == service.CategoryAuth && update.Key == "token":
			token = update.Value
		}
	}

	if lanAccess && strings.TrimSpace(token) == "" {
		return fmt.Errorf("开启局域网访问前请先在「访问鉴权」中设置 Token")
	}
	return nil
}

func (d Dependencies) lanAccessEnabled(ctx context.Context) bool {
	return d.Service.GetBool(ctx, service.CategoryServer, "lan_access", false)
}

func (d Dependencies) validateLANAccessReset(ctx context.Context, category string) error {
	if category == service.CategoryAuth && d.lanAccessEnabled(ctx) {
		return fmt.Errorf("开启局域网访问时不能重置「访问鉴权」，请先关闭局域网访问")
	}
	return nil
}
