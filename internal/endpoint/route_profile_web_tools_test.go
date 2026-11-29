package endpoint

import (
	"context"
	"testing"
)

func TestBuildRouteRequestProfile_DetectsWebServerTools(t *testing.T) {
	cases := map[string]struct {
		body string
		want bool
	}{
		"web_search new variant":  {`{"model":"m","tools":[{"type":"web_search_20260209","name":"web_search"}]}`, true},
		"web_fetch old variant":   {`{"model":"m","tools":[{"type":"web_fetch_20250910","name":"web_fetch"}]}`, true},
		"mixed with custom tools": {`{"model":"m","tools":[{"name":"fn","input_schema":{}},{"type":"web_search_20250305","name":"x"}]}`, true},
		"custom tool only":        {`{"model":"m","tools":[{"name":"web_search","input_schema":{}}]}`, false},
		"other server tool":       {`{"model":"m","tools":[{"type":"code_execution_20260521","name":"code_execution"}]}`, false},
		"no tools":                {`{"model":"m"}`, false},
		"tools not an array":      {`{"model":"m","tools":{"type":"web_search_20260209"}}`, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			profile := BuildRouteRequestProfile("/v1/messages", []byte(tc.body))
			if profile.WebTools != tc.want {
				t.Fatalf("WebTools=%v, want %v", profile.WebTools, tc.want)
			}
		})
	}

	profile := BuildRouteRequestProfile("/v1/messages", []byte(`{"model":"m","tools":[
		{"type":"web_search_20260209","name":"web_search"},
		{"type":"custom","name":"fn","input_schema":{}},
		{"name":"fn2","input_schema":{}},
		{"type":"WEB_SEARCH_20260209","name":"dup"},
		{"type":"code_execution_20260521","name":"code_execution"}]}`))
	if got := profile.ServerToolTypes; len(got) != 2 || got[0] != "web_search_20260209" || got[1] != "code_execution_20260521" {
		t.Fatalf("server tool types should be deduplicated, lowercased and exclude custom tools: %#v", got)
	}
}

// recordingRouteScopePolicy 记录 ResolveScope 实际收到的 webTools 标志，
// 用来锁定联网覆盖的路径边界。
type recordingRouteScopePolicy struct {
	testRouteScopePolicy
	webTools *bool
}

func (p recordingRouteScopePolicy) ResolveScope(model string, webTools bool) (RouteScope, bool) {
	*p.webTools = webTools
	return p.testRouteScopePolicy.ResolveScope(model, webTools)
}

// TestResolveRouteScope_WebToolsOverrideSkipsCountTokens 锁定联网工具覆盖只作用于
// /v1/messages：count_tokens 即便带 web_search 定义也按模型映射归组，避免联网映射
// 固定到不支持计数的端点后把同一条请求的计数打成 422。
func TestResolveRouteScope_WebToolsOverrideSkipsCountTokens(t *testing.T) {
	manager := newSchedulerTestManager(t, schedulerTestConfig(true, "a"))
	var seen bool
	manager.SetRouteScopePolicy(recordingRouteScopePolicy{
		testRouteScopePolicy: testRouteScopePolicy{scope: RouteScope{Kind: RouteScopeUnassigned}},
		webTools:             &seen,
	})
	body := []byte(`{"model":"claude-x","tools":[{"type":"web_search_20260209","name":"web_search"}]}`)

	manager.ResolveRouteScope(BuildRouteRequestProfile("/v1/messages", body))
	if !seen {
		t.Fatal("/v1/messages with web tools must resolve with webTools=true")
	}
	manager.ResolveRouteScope(BuildRouteRequestProfile("/v1/messages/count_tokens", body))
	if seen {
		t.Fatal("/v1/messages/count_tokens must not apply the web tools override")
	}
}

// TestNegativeCache_IsolatesWebToolsTargetModel 锁定负缓存按路由有效模型隔离：
// 原始模型 gemini-4-neon 在端点上的 model_unsupported 负缓存不能误伤覆盖为 deepseek-flash 的联网请求，
// 反之亦然。
func TestNegativeCache_IsolatesWebToolsTargetModel(t *testing.T) {
	manager := newSchedulerTestManager(t, schedulerTestConfig(true, "deepseek"))
	manager.SetRouteScopePolicy(testRouteScopePolicy{
		scope: RouteScope{
			Kind:            RouteScopeUpstreamGroup,
			GroupID:         1,
			GroupName:       "server_tool:web",
			Members:         []string{"deepseek"},
			Mode:            RouteModeManualFixed,
			Target:          "deepseek",
			FallbackEnabled: false,
			MatchedKey:      "server_tool:web",
			TargetModel:     "deepseek-flash",
		},
	})

	webProfile := BuildRouteRequestProfile("/v1/messages", []byte(`{"model":"gemini-4-neon","tools":[{"type":"web_search_20250305","name":"web_search"}]}`))
	plainProfile := BuildRouteRequestProfile("/v1/messages", []byte(`{"model":"gemini-4-neon"}`))

	// 先记录原模型 gemini-4-neon 不支持：不应阻断覆盖成 deepseek-flash 的联网请求
	manager.RecordNegativeRouteHit("deepseek", FailureClassModelUnsupported, plainProfile, "unsupported")
	if result := manager.PrepareRouteCandidates(context.Background(), webProfile); len(result.Candidates) != 1 {
		t.Fatalf("plain model negative cache must not skip web_tools target_model request: %+v", result.Snapshot.Decisions)
	}
	if block := manager.GetRouteBlock(webProfile); block != nil {
		t.Fatalf("plain model negative cache must not block manual_fixed web_tools request: %+v", block)
	}

	// 再记录 deepseek-flash 不支持：应阻断覆盖为 deepseek-flash 的联网请求
	manager.RecordNegativeRouteHit("deepseek", FailureClassModelUnsupported, webProfile.WithEffectiveModel("deepseek-flash"), "unsupported")
	if result := manager.PrepareRouteCandidates(context.Background(), webProfile); len(result.Candidates) != 0 {
		t.Fatalf("target_model negative cache should skip candidate: %+v", result.Candidates)
	}
	if block := manager.GetRouteBlock(webProfile); block == nil || block.Reason != FailureClassModelUnsupported {
		t.Fatalf("target_model negative cache should block manual_fixed request: %+v", block)
	}
}

// TestNegativeCache_EndpointRewriteFixUnblocksImmediately 锁定端到端最终出站模型键：
// 联网映射改写为 web-alias 后再由端点改写为 bad-model 失败，修正端点改写为 good-model 后
// 下一次请求应立刻解除拦截，不被中间别名 web-alias 的旧负缓存卡住。
func TestNegativeCache_EndpointRewriteFixUnblocksImmediately(t *testing.T) {
	badRules := `[{"paths":["/v1/messages","/v1/messages/count_tokens"],"match":"exact","from":"web-alias","to":"bad-model"}]`
	goodRules := `[{"paths":["/v1/messages","/v1/messages/count_tokens"],"match":"exact","from":"web-alias","to":"good-model"}]`
	cfg := schedulerTestConfig(true, "deepseek")
	cfg.Endpoints[0].ModelRewriteRules = badRules
	manager := newSchedulerTestManager(t, cfg)
	manager.SetRouteScopePolicy(testRouteScopePolicy{
		scope: RouteScope{
			Kind:            RouteScopeUpstreamGroup,
			GroupID:         1,
			GroupName:       "server_tool:web",
			Members:         []string{"deepseek"},
			Mode:            RouteModeManualFixed,
			Target:          "deepseek",
			FallbackEnabled: false,
			MatchedKey:      "server_tool:web",
			TargetModel:     "web-alias",
		},
	})

	webProfile := BuildRouteRequestProfile("/v1/messages", []byte(`{"model":"gemini-4-neon","tools":[{"type":"web_search_20250305","name":"web_search"}]}`))
	manager.RecordNegativeRouteHit("deepseek", FailureClassModelUnsupported, webProfile.EffectiveProfileForEndpoint("web-alias", badRules), "unsupported")

	if block := manager.GetRouteBlock(webProfile); block == nil || block.Reason != FailureClassModelUnsupported {
		t.Fatalf("broken rewrite rule should still be blocked before fix: %+v", block)
	}

	updated := cfg.Endpoints[0]
	updated.ModelRewriteRules = goodRules
	if err := manager.UpdateEndpointConfig("deepseek", updated); err != nil {
		t.Fatalf("update endpoint rewrite rules failed: %v", err)
	}
	if result := manager.PrepareRouteCandidates(context.Background(), webProfile); len(result.Candidates) != 1 {
		t.Fatalf("fixed endpoint rewrite rule must immediately unblock candidate selection: %+v", result.Snapshot.Decisions)
	}
	if block := manager.GetRouteBlock(webProfile); block != nil {
		t.Fatalf("fixed endpoint rewrite rule must not remain blocked by stale negative cache: %+v", block)
	}
}
