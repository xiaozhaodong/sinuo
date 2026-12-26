package codexaccess

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"sinuo/internal/api/usage"
	"sinuo/internal/clientaccess"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/tracking"
)

const subscriptionSignalWindow = 5 * time.Minute

// 仅保留当前订阅入口的短时观察及身份摘要。
type accessSignals struct {
	mu                                             sync.Mutex
	revision                                       int64
	account, acceptedCredential, failingCredential [32]byte
	plan                                           string
	failures, authRejections                       int
	lastFailure, lastPublished                     time.Time
	lastFailureID                                  string
	notice, noticeID                               string
	suggest, downgrade                             bool
	clients                                        map[string]time.Time
}

func (a *API) observeSubscriptionResponse(observation proxy.SubscriptionUpstreamObservation) {
	if a.accessSignals.observe(time.Now(), observation) && a.host.Context() != nil {
		a.host.Emit("codex:client-access-changed", nil)
	}
}

func (s *accessSignals) observe(now time.Time, observation proxy.SubscriptionUpstreamObservation) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if observation.Revision < s.revision {
		return false
	}
	changed := false
	if observation.Revision != s.revision {
		s.revision = observation.Revision
		s.account, s.plan = [32]byte{}, ""
		s.acceptedCredential = [32]byte{}
		s.resetFailures()
		s.lastPublished = time.Time{}
		s.clients = nil
		changed = s.clearNotice()
	}
	if s.clients == nil {
		s.clients = make(map[string]time.Time)
	}
	s.clients[subscriptionClientLabel(observation.Client)] = now
	if observation.ClientActivityOnly {
		return changed
	}

	if observation.AccountKey != s.account {
		s.account, s.plan = observation.AccountKey, ""
		s.acceptedCredential = [32]byte{}
		s.resetFailures()
		changed = s.clearNotice() || changed
	}
	if observation.Status != http.StatusUnauthorized && observation.Status != http.StatusForbidden {
		s.resetFailures()
		if !s.downgrade {
			changed = s.clearNotice() || changed
		}
		if !observation.Accepted || observation.AccountKey == ([32]byte{}) || observation.CredentialKey == ([32]byte{}) {
			return changed
		}
		s.acceptedCredential = observation.CredentialKey
		switch plan := recognizedSubscriptionPlan(observation.PlanType); {
		case plan == "free" && s.plan != "" && s.plan != "free":
			s.plan = plan
			return s.publish(now, observation.RequestID, "同一订阅账号在上游成功认证后，套餐显示已由付费变为免费。", true, true) || changed
		case plan != "" && plan != "free":
			s.plan = plan
			return s.clearNotice() || changed
		case plan == "free":
			s.plan = plan
		}
		return changed
	}

	if s.failingCredential != observation.CredentialKey || now.Sub(s.lastFailure) >= subscriptionSignalWindow {
		if s.failingCredential != observation.CredentialKey && !s.downgrade {
			changed = s.clearNotice() || changed
		}
		s.failingCredential = observation.CredentialKey
		s.resetFailures()
	}
	if observation.RequestID == "" || observation.RequestID == s.lastFailureID {
		return changed
	}
	s.lastFailure, s.lastFailureID = now, observation.RequestID
	if s.failures < 2 {
		s.failures++
	}
	if !observation.AuthRejection {
		s.authRejections = 0
		if !s.downgrade && s.suggest {
			changed = s.clearNotice() || changed
		}
	} else if s.authRejections < 2 {
		s.authRejections++
	}
	if s.failures < 2 {
		return changed
	}
	if s.authRejections >= 2 && s.account != ([32]byte{}) &&
		s.acceptedCredential != ([32]byte{}) && s.acceptedCredential == observation.CredentialKey {
		return s.publish(now, observation.RequestID, "当前订阅账号使用同一凭据连续收到上游 401/403。", true, false) || changed
	}
	return s.publish(now, observation.RequestID, "订阅直通连续收到上游 401/403，无法确认是当前订阅账号的鉴权错误，请核对登录状态和上游响应。", false, false) || changed
}

func (s *accessSignals) resetFailures() {
	s.failures, s.authRejections = 0, 0
}

func (s *accessSignals) publish(now time.Time, id, notice string, suggest, downgrade bool) bool {
	if now.Sub(s.lastPublished) < subscriptionSignalWindow {
		return false
	}
	s.notice, s.noticeID, s.suggest, s.downgrade = notice, id, suggest, downgrade
	s.lastPublished = now
	return true
}

func (s *accessSignals) clearNotice() bool {
	changed := s.notice != ""
	s.notice, s.noticeID = "", ""
	s.suggest, s.downgrade = false, false
	return changed
}

func recognizedSubscriptionPlan(plan string) string {
	switch plan {
	case "free", "go", "plus", "pro", "team", "business", "enterprise", "edu":
		return plan
	default:
		return ""
	}
}

func subscriptionClientLabel(ua string) string {
	switch agent := strings.ToLower(ua); {
	case strings.Contains(agent, "vscode") || strings.Contains(agent, "extension"):
		return "IDE 扩展"
	case strings.Contains(agent, "codex_desktop") || strings.Contains(agent, "chatgpt"):
		return "桌面 App"
	case strings.Contains(agent, "codex_cli") || strings.Contains(agent, "codex-cli"):
		return "终端 CLI"
	default:
		return "其他 Codex 客户端"
	}
}

func (s *accessSignals) describe(now time.Time, result *clientaccess.Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if result.Listener.State != "running" || result.Listener.Revision != s.revision {
		return
	}
	for _, label := range []string{"桌面 App", "终端 CLI", "IDE 扩展", "其他 Codex 客户端"} {
		if now.Sub(s.clients[label]) < subscriptionSignalWindow {
			result.Listener.Clients = append(result.Listener.Clients, label+"（近 5 分钟）")
		}
	}
	if result.Listener.Mode == service.CodexSubscriptionProxyModeSubscription && now.Sub(s.lastPublished) < subscriptionSignalWindow {
		result.Notice, result.RequestID, result.SuggestMain = s.notice, s.noticeID, s.suggest
	}
}

func (a *API) describeAccessResult(ctx context.Context, r *clientaccess.Result) {
	a.accessSignals.describe(time.Now(), r)
	r.MainPort = a.host.MainPort()
	state := a.host.Snapshot()
	r.RequireMainAuth = state.Auth.Enabled
	enabled, count, err := a.codexAccountPoolStatus(ctx)
	r.PoolEnabled = enabled
	if err == nil {
		r.PoolAvailableCount = count
		r.PoolStatusError = ""
	} else {
		r.PoolAvailableCount = 0
		r.PoolStatusError = err.Error()
	}
	if r.Since.IsZero() || !state.HasCore || r.State != "status" {
		return
	}
	upstream, source := accessGenerationRoute(r)
	if source == "" {
		return
	}
	onlyGeneration := false
	rows, err := a.host.Usage.GetRequests(usage.RequestQueryParams{Page: 1, PageSize: 50, StartDate: r.Since.UTC().Format(time.RFC3339Nano),
		RequestFamily: tracking.RequestFamilyCodex, SourceView: upstream, Status: "completed", IncludeCompaction: &onlyGeneration})
	if err != nil {
		return
	}
	for _, item := range rows.Requests {
		if !accessGenerationMatches(item, upstream, source) {
			continue
		}
		if source == tracking.RequestSourceCodexSubscriptionProxy {
			detail, err := a.host.Usage.GetRequestLifecycleDetail(item.RequestID)
			if err != nil || !detail.Found || detail.Flow == nil || detail.Flow.Origin != tracking.FlowOriginClientRequest {
				continue
			}
		}
		r.GenerationRequestID = item.RequestID
		return
	}
}

func accessGenerationRoute(result *clientaccess.Result) (upstream, source string) {
	switch {
	case clientaccess.IsManagedProvider(result.CurrentProvider):
		return "account", tracking.RequestSourceLegacyProxy
	case result.CurrentProvider == "openai" && result.Listener.State == "running" &&
		result.Listener.Mode == service.CodexSubscriptionProxyModeSubscription:
		return "subscription", tracking.RequestSourceCodexSubscriptionProxy
	case result.CurrentProvider == "openai" && result.Listener.State == "running" &&
		result.Listener.Mode == service.CodexSubscriptionProxyModePool:
		return "account", tracking.RequestSourceCodexSubscriptionProxy
	default:
		return "", ""
	}
}

func accessGenerationMatches(item usage.RequestRecord, upstream, source string) bool {
	if item.RequestFamily != tracking.RequestFamilyCodex || item.UpstreamType != upstream || item.RequestSource != source ||
		item.Status != "completed" || item.Method != http.MethodPost || item.Path != "/v1/responses" || item.RequestID == "" {
		return false
	}
	if item.RequestKind != tracking.RequestKindGeneration &&
		!(source == tracking.RequestSourceLegacyProxy && item.RequestKind == tracking.RequestKindLegacy) {
		return false
	}
	// 探活、模型列表、空生成及仅 HTTP 成功均不能证明切换后完成了生成。
	return item.OutputTokens > 0 || item.FirstContentMs != nil
}
