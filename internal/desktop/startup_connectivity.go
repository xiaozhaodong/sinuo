package desktop

func (a *Runtime) scheduleStartupConnectivityChecks() {
	if a == nil || a.closing.Load() {
		return
	}
	if a.shouldRunStartupEndpointChecks() {
		a.background.Go(a.runStartupEndpointChecks)
	}
	if a.shouldRunStartupAccountChecks() {
		a.background.Go(a.runStartupAccountChecks)
	}
}

func (a *Runtime) shouldRunStartupEndpointChecks() bool {
	if a == nil || a.closing.Load() {
		return false
	}
	if a.endpointManager == nil {
		return false
	}
	return len(a.endpointManager.GetAllEndpoints()) > 0
}

func (a *Runtime) shouldRunStartupAccountChecks() bool {
	if a == nil || a.closing.Load() {
		return false
	}
	if a.startupAccountCheckRunner != nil {
		return true
	}
	return a.accountPoolService != nil
}

func (a *Runtime) runStartupEndpointChecks() {
	if a == nil || a.closing.Load() {
		return
	}
	if a.startupEndpointCheckRunner != nil {
		a.startupEndpointCheckRunner()
		return
	}
	if a.endpointManager == nil {
		return
	}
	_, _, err := a.endpointManager.BatchHealthCheckAll()
	if err != nil && a.logger.Load() != nil {
		a.logger.Load().Warn("启动连通性检查: 端点批量检测失败", "error", err)
	}
}

func (a *Runtime) runStartupAccountChecks() {
	if a == nil || a.closing.Load() {
		return
	}
	if a.startupAccountCheckRunner != nil {
		a.startupAccountCheckRunner()
		return
	}
	if a.accountPoolService == nil {
		return
	}

	summary := a.accountPoolService.RunStartupConnectivityChecks(a.ctx, 0)
	if summary.Total == 0 {
		if logger := a.logger.Load(); logger != nil {
			logger.Debug(
				"启动连通性检查: 无可测账号，跳过账号批量检测",
				"skipped", summary.SkippedCount,
			)
		}
		return
	}

	if logger := a.logger.Load(); logger != nil {
		logger.Info(
			"启动连通性检查: 账号批量检测完成",
			"total", summary.Total,
			"success", summary.SuccessCount,
			"failed", summary.FailureCount,
			"skipped", summary.SkippedCount,
		)
	}
}
