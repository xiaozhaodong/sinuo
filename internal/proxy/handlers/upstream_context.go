package handlers

import "context"

type upstreamLifetimeKey struct{}

// WithUpstreamLifetime 记录入口的生命周期。客户端断开后可继续收尾，入口强制关闭时必须停止上游读写。
func WithUpstreamLifetime(ctx, lifetime context.Context) context.Context {
	return context.WithValue(ctx, upstreamLifetimeKey{}, lifetime)
}

func detachedUpstreamContext(ctx context.Context) (context.Context, context.CancelFunc) {
	lifetime, ok := ctx.Value(upstreamLifetimeKey{}).(context.Context)
	if !ok {
		// 独立使用转发器时没有桌面监听实例，由调用方负责取消。
		lifetime = context.Background()
	}
	return context.WithCancel(lifetime)
}
