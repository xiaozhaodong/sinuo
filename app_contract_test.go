package main

import (
	"context"
	"hash/fnv"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sinuo/internal/api/usage"
)

func TestUsageCharts_BeforeStartup(t *testing.T) {
	app := NewApp()
	for name, points := range map[string][]usage.ChartDataPoint{
		"请求趋势": app.GetRequestTrendChart(60),
		"响应时间": app.GetResponseTimeChart(60),
		"连接活动": app.GetConnectionActivityChart(60),
	} {
		if points == nil || len(points) != 0 {
			t.Fatalf("%s 未启动时应返回空数组，得到 %#v", name, points)
		}
	}
	if got := app.GetEndpointHealthChart(); got != (usage.EndpointHealthData{}) {
		t.Fatalf("端点健康状态应为零值，得到 %+v", got)
	}
	trend, trendErr := app.GetRequestTrendData(usage.RequestTrendQueryParams{})
	costs, costErr := app.GetEndpointCosts(usage.EndpointCostQueryParams{})
	models, modelErr := app.GetModelUsageStats(usage.ModelUsageQueryParams{})
	for _, err := range []error{trendErr, costErr, modelErr} {
		if err == nil || err.Error() != "active timezone policy is not initialized" {
			t.Fatalf("历史查询未保留时区初始化错误：%v", err)
		}
	}
	if trend.Points == nil || costs == nil || models.Rows == nil {
		t.Fatal("历史查询出错时列表字段应为空数组")
	}
}

// Wails 按 main.App 和方法名生成调用 ID，运行时辅助方法不得出现在绑定面上。
func TestAppPublicMethodsMatchBindings(t *testing.T) {
	js, err := os.ReadFile("frontend/src/bindings/sinuo/app.js")
	if err != nil {
		t.Fatal(err)
	}
	methods := regexp.MustCompile(`(?m)^export function (\w+)\(([^)]*)\) \{\s*return \$Call\.ByID\((\d+)([^)]*)\);`).FindAllSubmatch(js, -1)
	const count = 157
	if len(methods) != count {
		t.Fatalf("前端方法数为 %d，期望 %d", len(methods), count)
	}
	typ := reflect.TypeOf((*App)(nil))
	if typ.NumMethod() != count+2 {
		t.Fatalf("App 公开方法数为 %d，期望 %d 个绑定和 2 个生命周期钩子", typ.NumMethod(), count)
	}
	names, ids := map[string]bool{}, map[string]bool{}
	for _, match := range methods {
		name, params, id := string(match[1]), string(match[2]), string(match[3])
		method, ok := typ.MethodByName(name)
		if !ok || names[name] || ids[id] || name == "ServiceStartup" || name == "ServiceShutdown" {
			t.Fatalf("无效的 Wails 方法或重复 ID %s (%s)", name, id)
		}
		names[name], ids[id] = true, true
		// Wails beta.27 用部署时的包名 main 计算编号，go test 下的反射包路径为 sinuo。
		hash := fnv.New32a()
		_, _ = hash.Write([]byte("main.App." + name))
		if want := strconv.FormatUint(uint64(hash.Sum32()), 10); id != want {
			t.Errorf("%s 的调用编号为 %s，期望 %s", name, id, want)
		}
		n := method.Type.NumIn() - 1 // 不计接收者和 Wails 注入的上下文。
		if n > 0 && method.Type.In(1) == reflect.TypeFor[context.Context]() {
			n--
		}
		argc, forwarded := 0, ""
		if params != "" {
			argc, forwarded = 1+strings.Count(params, ","), ", "+params
		}
		if argc != n || string(match[4]) != forwarded {
			t.Errorf("%s 的参数数量或转发顺序不符，Go 需要 %d 个，JS 声明 (%s) 并转发 (%s%s)", name, n, params, id, match[4])
		}
	}
	for _, name := range []string{"ServiceStartup", "ServiceShutdown"} {
		if _, ok := typ.MethodByName(name); !ok {
			t.Fatalf("缺少生命周期钩子 %s", name)
		}
	}
}

func TestAppBuildInfoBeforeStartup(t *testing.T) {
	app := NewApp()
	if status := app.GetSystemStatus(); status.Version != Version || status.ConfigPath != *configPath || status.ProxyRunning {
		t.Fatalf("启动前状态与入口不符 %+v", status)
	}
}
