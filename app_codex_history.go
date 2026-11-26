package main

import (
	"context"
	"fmt"

	"sinuo/internal/codexhistory"
)

// CodexHistoryAction 的库身份只能从服务端最近一次状态中选择；实际行和文件清单始终留在后端。
type CodexHistoryAction struct {
	Action  string   `json:"action"`
	ID      string   `json:"id,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Stores  []string `json:"stores,omitempty"`
}

func (a *App) CodexHistory(ctx context.Context, input CodexHistoryAction) (codexhistory.Report, error) {
	a.historyOnce.Do(func() { a.historySync = codexhistory.New() })
	h := a.historySync
	switch input.Action {
	case "status":
		return h.Status(ctx, input.Profile)
	case "preview":
		return h.Preview(ctx, input.ID, input.Stores)
	case "execute":
		return h.Execute(ctx, input.ID)
	case "cancel":
		return codexhistory.Report{}, h.Cancel(input.ID)
	case "pending":
		items, err := h.Pending()
		return codexhistory.Report{State: "pending", Unfinished: items}, err
	case "inspect":
		return h.InspectRecovery(ctx, input.ID)
	case "rollback":
		return h.Recover(ctx, input.ID)
	case "finish":
		return h.Finish(ctx, input.ID)
	case "resume":
		return h.Resume(ctx, input.ID)
	default:
		return codexhistory.Report{}, fmt.Errorf("未知的会话同步操作 %q", input.Action)
	}
}
