package settings

import (
	"context"
	"fmt"
	"strconv"

	"sinuo/internal/service"
)

func (d Dependencies) applyRetentionSettings(ctx context.Context) {
	retentionDays := d.Service.GetInt(ctx, service.CategoryRetention, "retention_days", 0)
	if retentionDays < 0 {
		retentionDays = 0
	}
	d.Config.UsageTracking.RetentionDays = retentionDays
	if d.Tracker != nil {
		d.Tracker.SetRetentionDays(retentionDays)
	}
}

func validateRetentionSettingUpdates(updates []UpdateSettingInput) error {
	for _, update := range updates {
		if update.Category != service.CategoryRetention || update.Key != "retention_days" {
			continue
		}
		days, err := strconv.Atoi(update.Value)
		if err != nil || days < 0 {
			return fmt.Errorf("数据保留天数必须是大于或等于 0 的整数")
		}
	}
	return nil
}
