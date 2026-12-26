package codexaccess

import (
	"context"
	"fmt"

	"sinuo/internal/codexhistory"
)

// CodexHistoryAction 的库身份只能从服务端最近一次状态中选择。还原预览列出会话 ID 和受影响的路径。
type CodexHistoryAction struct {
	Action  string   `json:"action"`
	ID      string   `json:"id,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Stores  []string `json:"stores,omitempty"`
}

func (a *API) CodexHistory(ctx context.Context, input CodexHistoryAction) (codexhistory.Report, error) {
	h := a.historyManager()
	switch input.Action {
	case "status":
		return h.Status(ctx, input.Profile)
	case "preview":
		return h.Preview(ctx, input.ID, input.Stores)
	case "execute":
		return h.Execute(ctx, input.ID)
	case "cancel":
		return codexhistory.Report{}, h.Cancel(input.ID)
	case "progress":
		stage := h.Progress()
		return codexhistory.Report{Progress: &stage}, nil
	case "pending":
		items, err := h.Pending()
		return codexhistory.Report{State: "pending", Unfinished: items}, err
	case "inspect":
		return h.InspectRecovery(ctx, input.ID)
	case "rollback":
		return h.Recover(ctx, input.ID)
	case "discardBackup":
		if err := h.DiscardManual(ctx, input.ID); err != nil {
			return codexhistory.Report{}, err
		}
		return h.Status(ctx, input.Profile)
	case "undoRestore":
		err := h.UndoManualRestore(ctx, input.ID)
		return codexhistory.Report{State: "complete", BatchID: input.ID, Message: "已撤回上次还原"}, err
	case "finish":
		return h.Finish(ctx, input.ID)
	case "resume":
		return h.Resume(ctx, input.ID)
	default:
		return codexhistory.Report{}, fmt.Errorf("未知的会话同步操作 %q", input.Action)
	}
}
