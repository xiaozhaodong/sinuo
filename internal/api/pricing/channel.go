package pricing

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

// PublishModelRateSheet 发布完整价表，已有请求继续引用旧版本。
func (api API) PublishModelRateSheet(model, source string, sheet store.RateSheet) error {
	d, release := api.read()
	defer release()
	if d.Service == nil || d.Store == nil {
		return fmt.Errorf("模型定价服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Store.PublishRateSheet(ctx, model, source, sheet); err != nil {
		return err
	}
	if err := d.SyncPricingToTracker(ctx); err != nil {
		return err
	}
	return d.Service.LoadCache(ctx)
}

func (api API) SaveChannelModelRule(channel store.BillingChannel, model string, rule store.ChannelModelRule) error {
	d, release := api.read()
	defer release()
	if d.Store == nil {
		return fmt.Errorf("模型定价服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Store.SaveChannelModelRule(ctx, channel, model, rule); err != nil {
		return err
	}
	return d.SyncPricingToTracker(ctx)
}

func (api API) GetChannelModelRule(channel store.BillingChannel, model string) (store.ChannelModelRule, error) {
	d, release := api.read()
	defer release()
	if d.Store == nil {
		return store.ChannelModelRule{}, fmt.Errorf("模型定价服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Store.CurrentChannelRule(ctx, channel, model)
}

// GetChannelModelRules 返回编辑页展示的当前渠道模型规则。
func (api API) GetChannelModelRules(channel store.BillingChannel) (map[string]store.ChannelModelRule, error) {
	d, release := api.read()
	defer release()
	if d.Store == nil {
		return nil, fmt.Errorf("模型定价服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Store.CurrentChannelRules(ctx, channel)
}

func (api API) GetModelRateSheet(model string) (*store.RateSheet, error) {
	d, release := api.read()
	defer release()
	if d.Store == nil {
		return nil, fmt.Errorf("模型定价服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Store.CurrentRateSheet(ctx, model)
}

func (api API) GetRequestOfficialCost(requestID string) (tracking.OfficialReferenceCost, error) {
	d, release := api.read()
	defer release()
	if d.Tracker == nil {
		return tracking.OfficialReferenceCost{}, fmt.Errorf("请求计费服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Tracker.RecalculateOfficialCost(ctx, requestID)
}

type ModelRateSheetEditor struct {
	VersionID  int64            `json:"version_id"`
	Source     string           `json:"source"`
	Structured bool             `json:"structured"`
	Sheet      store.RateSheet  `json:"sheet"`
	Builtin    *store.RateSheet `json:"builtin,omitempty"`
}

// GetModelRateSheetEditor 一次读取当前版本、来源及各档单价。旧基础价保持 NULL 与零的区别。
func (api API) GetModelRateSheetEditor(model string) (ModelRateSheetEditor, error) {
	d, release := api.read()
	defer release()
	if d.Store == nil {
		return ModelRateSheetEditor{}, fmt.Errorf("模型定价服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := d.Store.CurrentBaseRate(ctx, model)
	if err != nil {
		return ModelRateSheetEditor{}, err
	}
	result := ModelRateSheetEditor{VersionID: r.ID, Source: r.Source, Structured: r.Sheet != nil}
	if r.Sheet != nil {
		result.Sheet = *r.Sheet
	} else {
		optional := func(v sql.NullFloat64) *float64 {
			if !v.Valid {
				return nil
			}
			return &v.Float64
		}
		result.Sheet.Rows = []store.RateRow{{Input: &r.Input, Output: &r.Output, CacheRead: optional(r.CacheRead), Cache5m: optional(r.Cache5m), Cache1h: optional(r.Cache1h)}}
	}
	if builtin, ok := officialModelRateSheets()[model]; ok {
		result.Builtin = &builtin
	}
	return result, nil
}
