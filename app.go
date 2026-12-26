package main

import (
	"context"
	"flag"

	"sinuo/internal/desktop"
	"sinuo/internal/updater"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// App 是唯一注册给 Wails 的服务，业务入口在 bindings_*.go 显式转发。
type App struct {
	runtime *desktop.Runtime
}

func NewApp() *App {
	options := desktop.Options{
		Build:      updater.Build{Version: Version, Commit: Commit, BuildTime: BuildTime, PublicKey: appUpdatePublicKey, APIBase: appUpdateAPIBase},
		ConfigPath: *configPath, DefaultConfig: defaultConfigContent,
	}
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			options.ConfigPathExplicit = true
		}
	})
	return &App{runtime: desktop.New(options)}
}

func (a *App) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	return a.runtime.ServiceStartup(ctx, options)
}

func (a *App) ServiceShutdown() error {
	return a.runtime.ServiceShutdown()
}
