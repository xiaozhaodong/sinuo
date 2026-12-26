# Sinuo 桌面端按业务职责拆包方案

2026-12-26 · 评审修订及实施记录 · 实施基线 `main` / `fb20a53` · 进度见第 7 节

原评审基线为 `codex/theme-and-routing-c2` / `7e225bb`。两次提交的 Go、前端、绑定与测试内容一致。实施分支从 `main` 建立，保留其中两份图标生成脚本。第 1～6 节保留立项时的基线、风险和实施顺序，源码链接已指向迁移后的对应实现。实际落点、修复和验证见[第 7 节](#7-实施记录)。

## 1. 先看结论

**P0～P7 已在实施分支完成。** 根目录从 124 个 Go 文件、29,369 行收至 10 个、1,313 行。唯一的 `main.App` 仍提供 157 个前端方法，业务实现和测试已按职责迁移。当前结果在工作区，尚未提交或推送。

建议保留根包的 `main.App` 作为唯一 Wails 服务。前端继续从原路径调用方法，Go 端把查询、校验、跨服务写入、托盘和更新分别交给对应的包。最后再把启动、恢复和关停集中到 `internal/desktop`。这样每迁完一组业务就能独立验收，后续阶段可以暂停。

**第一批只验证一条完整调用。** 用 `GetUsageHeatmap` 从 Wails 入口走到统计查询，再回到概览页。先证明接口编号、时区、空数据和测试隔离都能保持，再推广到其他 156 个入口。风险最高的是上游删除与路由联动、独立监听的配置恢复、带活跃请求的关停，分别安排独立验收。

| 完成标准 | 迁移前基线 | 目标 |
|---|---|---|
| 根目录 Go 文件，含测试 | 124 个，29,369 行 | 预计 9～10 个，只保留进程入口、Wails 转发和边界测试 |
| 业务归属 | 54 个非测试文件给 `*App` 定义方法 | 业务逻辑和包内测试一起迁移，根包无业务判断、SQL、路由锁和后台任务 |
| 前端调用 | 157 个 JS 方法，157 个不同的 `ByID` 编号 | 路径、名称、编号、参数、返回、错误及事件兼容，页面调用方式不变 |
| 运行状态 | `App` 含 71 个字段，其中 14 个用于同步或原子状态 | 每份可变状态由一个模块管理，桌面层只负责装配和跨模块生命周期 |
| 数据及产品行为 | 现有数据库、配置、客户端接入和桌面 UI | 无新增迁移、配置格式变化、界面改版或调度策略变化 |

不先把 121 个 `app*.go` 文件整批挪进一个目录。也不重写已有的 `service`、`store`、`proxy`、`tracking`、`clientaccess`、`codexhistory` 等包。确实属于已有包的查询或通用逻辑直接归回原包。新增包只承接当前散落在根目录的职责。

### 1.1 路线与工作量

按一个熟悉项目的开发者估算，含现有自动化回归与主开发平台的桌面冒烟。评审后从 10～20 人日调整为 **15～25 人日**，主要增加了锁与同步回调核对、跨包测试装配、接入恢复和三个入口的超时验证。按 19 个可独立验证的批次安排，P1a 完成后按实测调整。等待其他平台环境、处理已有失败及正式发版另计。

| 阶段 | 工作内容 | 非测试文件 | 测试文件 | 前端方法 | 人日 | 可独立验收的结果 |
|---|---|---:|---:|---:|---:|---|
| P0a～b | 接口、测试隔离 → 锁、回调和资源归属 | — | — | — | 1～2 | 可复核的对照基线和依赖清单 |
| P1a～b | 热力图试点 → 其余用量、请求、会话及托盘统计 | 6 | 9 | 16 | 1.5～2.5 | 页面、客户端接入与托盘分别保持原统计口径 |
| P2a～b | 隐私 → OAuth | 6 | 3 | 32 | 1.5～2.5 | 隐私规则、导入、回填与授权会话分别独立 |
| P3a～b | 设置、运行配置与身份策略 → 目录和定价 | 10 | 6 | 30 | 2～3 | 同一写入规则，保存后运行态生效 |
| P4a～c | 只读接口 → 写入与调度 → 删除与解绑 | 6 | 10 | 49 | 3～5 | 事务、内存状态及提交后操作分别验收 |
| P5a～d | 共享管理器 → 订阅监听 → 接入与历史 → Claude Code 入口 | 8 | 7 | 13 | 2.5～4 | 配置恢复、监听启停和并发对账通过 |
| P6a | 自动更新 | 8 | 5 | 7 | 1～1.5 | 更新失败能恢复请求接收 |
| P6b | 托盘及原生桥接 | 13 | 9 | 0 | 1～2 | 退出与更新互不误取消，原生菜单正常 |
| P7a～b | 启动、迁移与热重载 → 请求排空、关停与收尾 | 10 | 8 | 10 | 1.5～2.5 | 根包只保留入口和转发，整体验收 |
| **合计** | **按现有文件主责去重** | **67** | **57** | **157** | **15～25** | **124 个源文件均有去向** |

表中按源文件主责计数，包含最终保留的入口。`app.go` 里的定价初始化、路由装配等随各阶段逐步移出，文件本身只计入 P7。`app_request_activity.go` 归 P6b，供更新使用的部分在 P6a 先接通。实际变更还会涉及新包、生成绑定、测试辅助文件和两份原生源码，不能用表中数字代替实施前的文件预览。

统计基于根目录所有平台的 Go 文件。非测试 16,296 行，测试 13,073 行。`*App` 有 159 个公开方法，其中 `ServiceStartup` 和 `ServiceShutdown` 是生命周期钩子。排除纯注释后，32 个非测试文件直接访问 `a.mu`。根目录有 277 个 `TestXxx(*testing.T)` 和 1 个 `TestMain(*testing.M)`，平台筛选后实际执行数以测试输出为准。

**阅读顺序**　[目标结构](#2-目标结构) · [不可改变的行为](#3-不可改变的行为) · [分阶段实施](#4-分阶段实施) · [验证与回退](#5-验证与回退) · [文件清单](#6-原文件去向清单)

## 2. 目标结构

### 2.1 根目录

以下为实施后的文件布局。五组转发合计 157 个方法。根目录数量是整理结果，不能靠合并大文件达标。

~~~text
sinuo/
├── main.go                     进程、参数、版本、资源嵌入、创建窗口和注册服务
├── app.go                      App、构造函数、启动与关闭钩子
├── bindings_usage.go           16 个统计与请求方法
├── bindings_privacy.go         32 个隐私与 OAuth 方法
├── bindings_settings.go        30 个设置、目录及定价方法
├── bindings_upstream.go        49 个账号、端点与路由方法
├── bindings_desktop.go         30 个接入、更新、系统状态、迁移与日志方法
├── main_appdir_test.go         进程启动前的数据目录检查与根包测试隔离
├── main_error_formatter_test.go Wails 错误格式
└── app_contract_test.go        Wails 方法、调用编号、启动前查询和版本边界
~~~

每个转发只保留原方法签名、必要的上下文传递和一次委托。`main.App` 持有桌面运行实例。这里不拼装查询条件、不判断业务状态、不管理锁、不打第二遍日志。显式转发便于核对暴露给前端的范围，避免匿名嵌入内部服务后将其他公开方法意外暴露。先沿用手写转发，当前方案不引入新的代码生成器。

### 2.2 包和依赖方向

~~~text
main.App ──→ internal/desktop.Runtime          组装依赖，统一启动、重试与关停
  │                   ├──→ desktop/trayui ──→ internal/tray
  │                   ├──→ internal/updater
  │                   └──→ 各业务 API 实例
  └──→ internal/api/<业务包>                   Wails 方法的输入输出与应用操作
           ├──→ internal/upstream             仅账号、端点、路由的跨服务写入
           └──→ 已有 service、tracking、endpoint、proxy 等
                       ↓
                   已有存储、配置与运行组件
~~~

箭头表示允许的依赖方向。`main` 可以为了方法签名引用业务包的类型。`internal/api/` 是目录，下面各子目录才是 Go 包。`desktop/trayui` 完整路径为 `internal/desktop/trayui`。下表中的目录均相对 `internal/`。

| 目标包 | 负责 | 明确留在已有模块或上层的职责 |
|---|---|---|
| `api/usage` | 请求、会话、热力图、图表、用量与时间窗转换 | SQL 与热池合并归 `tracking`，时区与业务日归 `timezone` |
| `api/privacy` | 规则、导入预览、来源、回填字典及脱敏返回 | 隐私引擎、持久化及同步任务沿用 `privacy`、`service`、`store` |
| `api/oauth` | 授权链接、会话、回调校验与结果投影 | 画像解析、凭据规范化归 `accountauth` |
| `api/settings` | 单项、批量和重置，模型目录、图像配置、端口及保留期 | 设置存储和业务校验复用 `service`，服务器启停归 `desktop` |
| `api/pricing` | 价表和渠道规则、默认价格初始化、发布倍率到追踪器 | 计费和历史结算归 `tracking`，存储沿用 `store` |
| `api/account`、`api/endpoint`、`api/routing` | 分别提供账号、端点和路由的接口、展示与输入转换 | 跨领域的写操作进入 `upstream`，调度和请求选择仍在已有服务 |
| `upstream` | 共享路由写锁、删除影响确认、事务协调、提交后发布 | 不依赖任何 `api/*`、`desktop`、托盘或 Wails 类型 |
| `api/codexaccess`、`api/claudeentry` | 各自的入口配置、状态、恢复和监听操作 | 复用 `clientaccess`、`codexhistory`、`proxy` 与已有设置服务 |
| `updater` | 检查、下载、验签、安装状态、重启与回执 | Wails 更新器实例和应用关停由桌面层接入 |
| `desktop/trayui` | Wails 托盘、平台钩子、原生面板、菜单动作和通知 | 已有 `tray` 继续持有纯菜单模型、图标、动画和退出决策 |
| `desktop` | 服务创建顺序、配置热重载、主端口、系统状态、迁移、日志和唯一事件出口 | 资源解析归 `appdir`，数据库迁移归 `migration`，日志设施归 `logging` |

**包间协作。** 各业务包不反向引用 `main` 或 `desktop`，不互相取对方的私有字段。上游协调器通过桌面层注入的倍率刷新能力调用定价模块。托盘只拿到读取快照、执行动作、显示通知等所需能力。对只用一次的依赖，优先传已有具体对象或函数。确有多个实现或需要隔离宿主时，在使用方声明小接口。禁止把原来 71 个字段换个名字再作为公共依赖传给每个模块。

**类型归属。** 方法参数与返回结构（DTO）由实际负责的业务包定义。已有 `store.RateSheet`、`migration.Status` 等继续复用。同一类型只定义一次。账号与端点共同使用的删除影响和结果放在 `upstream` 这一共同依赖中，保留 JSON 标签，避免两个 API 包互相引用。可在迁移中用短期 Go 类型别名衔接尚未迁移的调用点，记录移除批次，不能假定别名会保留生成文件的模块路径。

### 2.3 如何过渡到目标结构

1. P1～P6 仍由根包 `App` 装配已迁出的模块。旧入口立即委托新实现，未迁移的调用方继续使用原方法。每项行为只保留一份实现。不得双写数据库、双启监听或把旧路径当失败兜底。
2. 现有方法有三类锁语义。统计查询通常持读锁直到返回，路由写入只短暂取依赖，迁移进度不能等待启动写锁。按原语义逐类搬，禁止统一改为“取完指针就放锁”。对需要覆盖整个查询的读锁，可注入限定于该业务的读操作函数，在锁内提供当前依赖直到回调完成。对路由则在获取路由锁前释放应用读锁。
3. 在构造时准备稳定的业务入口，启动中按原行为返回初始化状态、空结果或明确错误。依赖在迁移成功后接入，热重载后按原规则读取新配置。避免启动时永久缓存空服务、旧时区或已停止的日志发射器。启动路径已持写锁时直接传入本轮装配好的依赖，禁止再调用会申请同一读锁的公开查询。
4. P7a 把启动与装配交给 `desktop.Runtime`，P7b 再迁移关闭流程。过渡期两边引用同一批资源，每件资源只有一个关闭入口。转发由 `App` 直接调用对应实例，避免在 `Runtime` 再复制 157 个同名方法。复核没有新建全局单例、通用服务查找器或第二套状态缓存。

## 3. 不可改变的行为

### 3.1 Wails 与前端

以 [main.go](../../main.go)、[生成的 app.js](../../frontend/src/bindings/sinuo/app.js)、[前端适配层](../../frontend/src/utils/wailsApi.js) 和 [构建任务](../../build/Taskfile.yml) 为基线。Go 模块为 `sinuo`，Wails 与前端运行库均为 `v3.0.0-beta.27`。拆包期间不同时升级版本。

| 对照项 | 验收条件 |
|---|---|
| 服务注册 | 保留 `application.NewService(app)` 对应的根包 `App`，两个生命周期钩子仍只参与启动和关停 |
| 前端入口 | `@wailsjs/sinuo/app.js` 仍可导入，157 个函数逐项比较名称、`$Call.ByID` 数字、参数顺序及实际传参，不只比较数量 |
| 输入输出 | 除生成类型的导入路径外，字段名、JSON 标签、可选性、空切片和 `null`、数字精度与枚举一致。核对 `CodexClientAccess`、`CodexHistory` 的 Go 上下文传递，不把它加成 JS 参数 |
| 错误 | 保留 `marshalWailsError`、`message` 与前端 `toError` 归一化。业务失败、主动取消、预览过期各自保持原语义 |
| 生成文件 | 允许类型迁移带来的模块路径和导入变化。先在临时目录生成、审阅语义差异，再随源文件同步提交所需绑定。禁止手改调用编号或靠旧绑定掩盖差异 |
| 事件 | 名称、负载、触发次数和时序保持。保留 `emit` 先通知托盘，再检查关闭与 Wails 可用性的顺序，避免两套广播 |

事件核对至少包括 `system:status`、`endpoint:update`、`usage:update`、`request:update`、`config:reloaded`、`notification`、`error`、`log:batch`、`model-routing:update`、`claude-routing:update`、`privacy:settings-update`、`codex-subscription-proxy:status`、`codex:client-access-changed`、`claude-code-entry:update`、`claude-code-entry:rate-limit`、`app-update:status`、`desktop:navigate`、`desktop:settings-update`。例如 `endpoint:update` 仍为包含 `endpoints` 的对象，订阅状态事件不替代请求事件。

另验前端发往 Go 的 `desktop:navigation-ready`。[前端导航](../../frontend/src/utils/trayNavigation.js) 先订阅 `desktop:navigate` 再报告就绪。[托盘](../../internal/desktop/trayui/tray.go) 接收后由[窗口逻辑](../../internal/desktop/trayui/tray_lifecycle.go) 投递待处理目标。覆盖冷启动时连续点击、重复就绪、窗口重开及 Windows 首次显示，验证最后一个待处理目标只投递一次，页面和筛选正确。隐私设置事件还要区分设置对象和清空字典时的 `{"dict_cleared":true}`。

### 3.2 状态和并发

| 现有状态 | 最终持有者 | 迁移时必须保留的约束 |
|---|---|---|
| `mu`、`startupMu`、`migrationMu`、`startupDone`、`shutdownDone`、`closing` | `desktop.Runtime` | 首次启动与重试互斥。迁移状态单独读取。多次关停等待同一轮完成 |
| `routingMu` | `upstream` 的同一个协调器实例 | Claude 与 Codex 路由服务通过 `SetWriteMutex` 使用同一把锁。已在内部加锁的方法外层不能再次加锁 |
| `cooldownPendingMu` 与待重试记录 | `api/endpoint` | 端点 ID 与 revision 同时校验，删除成功清理，旧结果不能覆盖新结果 |
| `multiplierLoadMu` | `desktop.Runtime` 为每个实例提供一把锁，由 `api/pricing` 控制加锁范围 | 端点和账号共用同一串行区间，覆盖读取和发布，保存成功后新请求能读到 |
| `oauthSessionMu` 和会话表 | `api/oauth` | 原有过期、消费及回调验证顺序不变，临时会话不落盘 |
| `accessOnce`、`historyOnce`、接入信号、`subscriptionProxyMu` 和 `subscriptionProxyUpdateMu` | `api/codexaccess` | 接入和手工操作共享历史管理器，读取依赖与应用配置分开同步 |
| `claudeCodeEntryMu` 和专用监听 | `api/claudeentry` | 保存与应用串行，先读主入口信息，持专用锁时只能用 `TryRLock` 非阻塞复核，忙则要求重新预览 |
| `updateRestarting` 与退出状态 | `desktop.Runtime` 持有重启标志，`updater` 持有更新进度 | 更新与托盘共用现有 `monitor.RequestActivity`，分别使用 `update-restart` 与 `tray-quit` 取消自己的排空请求 |

**资源释放原则。** 创建数据库、服务、监听器、事件订阅或后台任务时同时确定关闭责任者。只有所有者关停资源。借用追踪器的统计查询、读取路由的托盘、共享主处理器的 Claude 入口都不能提前关闭底层对象。

## 4. 分阶段实施

建议顺序为 **P0 → P1 → P2 → P3 → P4 → P5 → P6a → P6b → P7**。每阶段可以拆成多个可编译批次。P4 需要 P3 的倍率发布能力，P6b 需要前面各阶段提供稳定的业务操作。P7 最后做，避免一边替换启动上下文，一边排查业务差异。

### P0　固定对照基线并隔离测试

#### P0a　记录接口和测试基线

**进入条件**　实施时重新记录分支、提交、工作区变更、Go 与 Wails 版本。若根目录已经增加接口或文件，更新第 1 节和第 6 节的对应项，避免把后续功能当作重构产生的差异。

1. 分别保存仓库已有绑定、未修改源码重新生成的绑定和修改后重新生成的绑定。先识别原来就存在的差异，再比较同一版本、相同参数下重构前后的结果。记录全部方法与调用编号、前端使用的数据类型、事件样例和错误样例，样例使用合成数据。
2. 记录根包、相关内部包、前端测试与构建的已有结果。按平台保存实际执行的测试名和跳过原因，包括 `darwin && !server` 上的原生托盘测试。不要把原有失败当作本次通过，也不要借拆包顺手修复其他功能。
3. [根包 TestMain](../../main_appdir_test.go) 设置的 `HOME`、`USERPROFILE`、`APPDATA`、`XDG_DATA_HOME` 仅在这个测试进程内有效。涉及默认路径的新包先提供等价隔离。接入测试使用临时 `CODEX_HOME`、`CLAUDE_CONFIG_DIR`，清除继承的 `CODEX_SQLITE_HOME`，仅在明确测试覆盖路径时由用例单独指定。按[历史库路径解析](../../internal/codexhistory/config.go) 核对配置及 profile 中优先于环境变量的 `sqlite_home`，解析相对路径、符号链接后确认最终数据库、配置和会话文件均在本轮临时目录内，再做同步或恢复。使用临时数据库、回环端口和模拟上游。改环境变量的用例不并行运行。
4. 盘点相对路径。账号池、解绑、默认定价和 Claude 入口的测试会读取 `internal/tracking/schema.sql`，迁移测试还会读 `tests/testdata/pre_p2_tracking_schema.sql`。迁包后工作目录会变。优先走现有 `CoreDatabase.InitSchema`，需要原始 SQL 或旧结构的场景用测试辅助函数从模块根定位现有文件，不能用最新 schema 代替旧版本样本。
5. 先处理下表中的跨包测试依赖。优先在目标包内构建最小测试对象。确实需要共享时，保留只被测试引用的辅助包，提供临时数据库或服务实例，不返回 `*main.App`，不为测试导出生产私有字段。

| 原辅助函数 | 其他使用方 | 处理方式 |
|---|---|---|
| `newUsageStatsTestApp`、`testMonitorRequestID` | 定价、Claude 入口、更新、托盘 | 分离临时追踪器和请求 ID，尚在根包的调用方保留薄测试装配 |
| `newImageGenerationSettingsTestApp` | 订阅代理、更新 | 共享设置存储的创建方式，单独组装各自控制器 |
| `newAccountPoolAPITestApp` | 订阅代理、代理关停、启动检查 | 抽取临时账号服务及清理动作，保持真实写回与关闭行为 |
| `newTrayModelRoutingApp`、`newCodexSearchRoutingApp` | 路由测试与托盘测试互相引用 | 先独立构建同一组路由测试数据，再分别验证路由与菜单 |
| `syncWriter` | 启动检查、账号池未就绪告警 | 两组跟随 P7 的桌面装配测试一起迁移 |

#### P0b　锁、同步回调与跨包依赖

下面是现有调用顺序。箭头表示同步调用，有些操作会在进入下一步前释放锁。表内风险来自静态评审，未通过故障注入或竞态测试复现的项目不能记成已发生的故障。

| 路径 | 持锁范围和回调 | 迁移约束与验收 |
|---|---|---|
| [设置保存](../../internal/api/settings/settings.go) | 应用读锁 → 单项、批量或重置 → [设置服务](../../internal/service/settings.go) → 同步回调 → `applySettingsToConfig` → 端点、代理、鉴权、局域网控制、更新器及托盘 | 回调不得尝试将读锁升级成写锁。已经持锁的路径直接提供本轮依赖，不嵌套调用再次获取应用锁的接口。验证热重载等待时保存仍能完成 |
| [账号固定、Auto 和删除](../../internal/service/account_pool.go) | `routingMu` → 账号服务 → 持久化或清理固定记录 → `SettingsService.Set/Delete` → 同一设置回调。删除清理时还持有账号状态锁和写回锁 | 不在回调里倒序获取路由锁或等待启动写锁。用真实设置回调并发做固定、Auto、删除、设置保存和热重载，核对完成顺序、最终状态与事件 |
| [Claude 手动覆盖](../../internal/api/routing/claude.go) | 入口取依赖后释放应用读锁，再取路由锁。构建返回状态时 `availableClaudeEndpoints` 会在路由锁内再取应用读锁，端点事件也会读应用状态 | 区分锁内已知状态和需要重新查询的事件。不能在应用锁内等待路由锁。覆盖设置、清除、删除失败恢复以及启动恢复 |
| [模型路由](../../internal/api/routing/model.go) | `UpdateSettings`、Codex `Initialize` 各自在服务内加锁。模型事件重新读取设置，Codex `ListBindings` 再取共享写锁 | 禁止在协调器持锁时调用这些自加锁方法或广播需要回读的模型事件。保留原开关局部更新及失败返回 |
| [接入管理](../../internal/clientaccess/manager.go) | 普通设置保存与轮换通过 `EditListener` 和联动操作共享管理器锁，再由监听更新锁串行应用。进度查询与执行中取消有独立路径 | 保持原操作队列、进度及取消能力。接入管理器内部调用监听能力时不得重入 `EditListener` |
| 启动、重试和退出 | 首次及重试按 `startupMu` → 应用写锁装配，迁移状态单独上锁。首次启动结束信号只关闭一次 | 区分首次尝试结束、整体验证就绪和端口可用。逐项核对 P7b 的资源归属及超时责任 |

测试迁移保留原有的同步断言。[解绑并发测试](../../internal/desktop/upstream_delete_conflict_test.go) 会直接检查 `routingMu.TryLock` 和 SQLite 等待计数。将锁断言放在锁的所有者包内，跨包另测实际阻塞顺序。[订阅对账](../../internal/api/codexaccess/reconcile_test.go)、[启动恢复](../../internal/desktop/migration_test.go) 和[托盘快照](../../internal/desktop/trayui/tray_test.go) 中依赖应用锁的场景留在装配层，避免导出私有锁或删减时序断言。

**验收与回退**　能在隔离环境重跑并解释基线。若发现路径仍落到真实配置、绑定生成结果不稳定或测试无法区分历史失败，先解决对应验证问题，暂缓受影响批次。P0 不改变产品运行路径。

### P1　从热力图开始，迁出用量与请求查询

#### P1a　热力图单接口试点

| 原位置 | 目标或动作 |
|---|---|
| `app_api_usage_heatmap.go` | 数据结构、日期分桶和查询移到 [internal/api/usage/heatmap.go](../../internal/api/usage/heatmap.go)，根包只留 `GetUsageHeatmap` 委托 |
| `app_api_usage_heatmap_test.go` | 日期范围与查询测试迁到[同包](../../internal/api/usage/heatmap_test.go)，P7 将时区和锁测试随[装配层](../../internal/desktop/contract_test.go)迁移，[根包](../../app_contract_test.go)保留公开方法和绑定契约测试 |
| [app_api_chart.go](../../internal/api/usage/chart.go) | 盘点 `trendMaxBuckets` 的两个使用点，保持现有上限 400，临时共享一个定义，图表迁完后收回包内 |
| [app_api.go](../../internal/desktop/status.go) 与 [app_api_usage_test.go](../../internal/api/usage/query_test.go) | 保留活动时区取值顺序、零值时间输出和测试夹具，先供试点依赖，后续按职责迁移 |
| `app.go`、`bindings_usage.go` 与实际生成差异 | 装配一次查询入口，用第 5 节命令比较绑定和页面测试 |

**试点如何验收**

- 生成文件仍导出 `GetUsageHeatmap(params)`，原调用为 `$Call.ByID(2904758366, params)`。Go 的 `weeks`、结果 `timezone`、`data_start_date`、`days` 与每日起止边界逐项比较。
- 运行既有的 `TestUsageHeatmapRange_*` 和 `TestGetUsageHeatmap_*`。覆盖周一开头、越界周数按 53 周、跨夏令时、空追踪器、仅热池有数据。根入口直接序列化断言 `"days":[]`，因为前端适配器会把非数组归一成空数组。保留应用时区和追踪器时区不同的对照。
- 取活动时区快照，保持全局策略、追踪器策略和配置的现有取值顺序。不要在业务包里调用系统时区重新猜测。保留 30 秒查询超时，查询中热重载或关停不得访问已关闭的数据库。
- 真机用同一业务日从概览进入请求页，核对日期、请求数和起止时间。只运行 JS 单测不能替代这一步。

#### P1b　其余查询和内部使用方

先迁趋势、模型统计和时间范围解析，再迁请求列表、明细、会话及上游筛选，最后迁汇总与成本查询。`app_api_usage.go` 可按查询条件、请求映射和汇总拆分。将原本在 API 中拼装的数据库查询归到 `tracking`，先复用现有查询，保留历史数据和热池各自的计算范围。共享的时间格式化沿用 `timezone.FormatStorage`，注意原 `formatAPITime` 对零时间返回空字符串。隐私、路由和接入也使用时间格式化，不能让这些包为此依赖账号 API。

- [托盘今日统计](../../internal/desktop/trayui/tray_snapshot.go) 的查询随 P1b 迁入统计层，菜单和 30 秒快照缓存仍在 P6b。沿用核心库、业务日半开区间、5 秒查询时限和只计 `failed` 的条件。概览的 `FailedRequests` 是启动以来的内存计数。运行 `TestTray_TodayStatsUseBusinessDayAndCountOnlyFailed`，验证跨日、取消、追踪关闭和核心库未就绪。
- [客户端接入信号](../../internal/api/codexaccess/signals.go) 读取请求列表和生命周期详情。保持切换时间、请求来源、排除压缩、生成证据以及订阅入口的真实客户端来源校验。P1b 就运行 `TestClientAccessGenerationOnlyCountsExpectedRoute` 并经接入状态入口核对，不能等到 P5 才验证。P5 改用注入的同一查询能力。

**验收与回退**　16 个入口全量对照。历史窗口无结果保持零值，不能混入当前运行数据。多来源、会话过滤、压缩请求、缓存读写、模型一致性、首内容时间及 `privacy_warnings` 保留。查询结果偏差时按热力图、图表、请求、汇总各批单独回退，连同该批生成绑定和测试一起还原。

### P2　隐私保护与授权会话分开迁移

**P2a · 隐私的 30 个方法**

- 先迁规则、设置与测试，再迁精确秘密、配置来源、导入和回填字典。保留 `PrivacyService` 作为规则与变更的统一入口。`patchPrivacySettings` 对界面与托盘共用，只改目标字段，事件沿用原有触发条件。
- [托盘隐私接口](../../internal/desktop/trayui/tray_privacy.go) 的小写方法不能由另一个包直接实现。在 `internal/api/privacy` 提供可跨包调用的局部更新方法，保留 `changed` 返回值。根包只转发现有 Wails 方法，过渡期的私有转接在 P6b 移除。验证无变化时不发成功回执，切换模式和回填互不覆盖，回执仍能读取最新隐私状态。
- 从账号和端点导入时只注入所需读取能力。列表返回脱敏候选，提交时由后端重新读取并校验。预览、提交、取消使用原来的临时状态。保持既有明确揭示、复制和清空确认流程。
- 用合成值验收编译失败和恢复、可逆规则预览不发布、来源同步、过期预览、取消、字典令牌失效及托盘并发修改。检查输出、事件、日志和测试产物都未新增敏感字段。

**P2b · OAuth 的 2 个方法**

- `GenerateChatGPTOAuthLink` 与 `ExchangeChatGPTOAuthCallback` 共用同一个会话管理器。将锁、会话表、过期清理、回调解析、代理客户端创建一起迁入 `api/oauth`。保持授权码回调与现有直接凭据导入分支各自的校验条件。
- 复用 `accountauth` 提取画像。以本地模拟服务校验错误回调、无效或过期会话、重复兑换、压缩响应和取消。保留已有凭据返回范围，禁止为了方便排查打印回调内容。

**验收与回退**　分别执行 P2a、P2b 和账号池相关验证。两批可分别回退。若试点中暴露隐私数据或回调被重复消费，立即停止该批验证并恢复上一版入口，不让两个管理器同时处理请求。

### P3　设置、模型目录和定价

**P3a · 运行配置与身份策略。** 每个运行实例只创建一份 `SettingsService`，由管理接口、账号池、代理和更新器共享。保留[身份策略缓存](../../internal/service/codex_identity.go) 的写入校验与成功后失效，代理继续读取[请求级快照](../../internal/proxy/account_identity.go)。预热后修改策略，核对新请求立即生效、旧请求重试口径不变，失败写入不发布新值。测试临时读取失败后的恢复。

按 P0b 区分回调。单项需要重启的设置跳过通用回调，批量 `UpdateAndApply` 同步触发，`BatchSet` 不触发。身份写锁在回调前已释放。桌面设置回调只通知托盘配置变化，YAML 重载另发前端事件。输入窗口用于请求输入构成，和价表更新分开验证。

将单项、批量、重置共用的规则放在同一处，保留各自的提交语义。核对局域网访问与鉴权联动、保留期、图像生成配置、模型名称处理和端口选择。空图像密钥保持原值，无效批量输入不能部分生效。单项关闭局域网访问时立即更新访问控制，保留批量路径原有回调行为。

**P3b · 目录与定价。**

1. **目录。** 迁移 Claude 模型设置和 Codex 模型目录，随业务迁走提供给代理的模型列表读取逻辑、输入窗口应用和图像配置提供器。接口与请求链路继续读同一份设置。设置变更由原回调统一分发给运行配置、托盘和更新器，避免重复订阅。
2. **定价。** 一起迁移 `app.go` 中默认模型初始化、价表加载、端点与账号倍率发布。价表发布继续按存储成功、追踪器加载、服务缓存刷新顺序执行。渠道规则走原来的刷新路径。端点、账号写入和启动同步使用同一个倍率发布组件，账号可自定义倍率仍只适用于 `api_key`。
3. **失败边界。** 区分写入失败和写入已提交但刷新失败。保留原错误传播，不重复提交，不把缓存更新失败报告为成功。已有请求保留旧版本价格，显式零价不能按缺失值处理。

**验收与回退**　验证 30 个入口。覆盖 `TestLANAccessSettings_*`、`TestRetentionSettings_*`、`TestModelPricingAPI_*`、`TestChannelPricingAPI_*` 和默认价表升级测试。保存后立即发起合成请求，核算成本，重启再查同一历史记录。设置和定价分批回退。已提交的配置或价表保持不动，以现有接口重新加载核对。

### P4　账号、端点与路由，按写入顺序拆分

这是风险最高的一期。保留 `service.AccountPoolService`、`service.EndpointService` 及两套模型路由服务。业务接口分为 17 个账号、16 个端点、16 个路由方法。`internal/upstream` 只协调需要共同完成的操作，避免把全部增删改查集中进去。

**P4a · 先读后写。** 先迁账号列表、端点记录、调度快照、健康检查结果与路由展示。保留账号凭据的专用读取方法，普通列表不额外暴露明文。核对软失败策略的空值、账号分组、全局固定、组内首选、端点硬启用与自动调度的差别。普通写入继续调用已有服务。

**P4b · 先收拢锁，再替换调用方。** 从 [桌面装配](../../internal/desktop/endpoints.go) 与[协调器](../../internal/upstream/coordinator.go) 的两个 `SetWriteMutex` 调用开始，梳理现有加锁位置。过渡期新协调器与旧调用方引用同一个锁对象。所有旧写路径移走后删除 `App.routingMu`。固定、恢复 Auto、移动账号、交换分组、Claude 手动覆盖、模型路由写入、删除与解绑保留原串行关系。先短暂获取应用读锁取得依赖，释放后才等待路由写锁。服务已自行加锁的普通写入沿用其入口，协调器持锁时只调用约定的已加锁路径。

**P4c · 删除、解绑与冷却。** 账号和端点分场景验证。同批核对数据库事务、内存状态和提交后操作。对照 [账号接口](../../internal/api/account/account.go)、[账号删除事务](../../internal/upstream/account.go) 和 [账号服务](../../internal/service/account_pool.go) 按下列次序验收已装配 Codex 模型路由服务时的账号解绑删除。

~~~text
取得依赖并释放应用读锁
  → routingMu → accountStateMu → 已启用的 runtimeWriter.flushMu
  → 初始化缓存，beforeTxLocked 读取当前固定状态和账号快照
  → 开启单个 SQLite 事务，重算影响并检查预览令牌
  → 解绑和删除一起提交，成功后才发布路由快照
  → 释放 routingMu 后再广播变更，随后同步账号倍率
~~~

缓存内部锁由原服务负责。不能在已经占用 SQLite 事务连接时再从外部连接读取账号快照。预览已过期时返回新影响清单，不执行删除。失败时不能发布未提交的内存路由。

分别测试三条路径。解绑删除且已装配对应模型路由服务时才走联合事务。缺少相应服务时，账号在 `beforeTxLocked` 按空绑定影响核对后直接删除，端点只做事务前的预检。旧的普通删除接口不接收预览令牌，保留路由服务可用时对现有引用的检查。不得因迁移遗漏注入而意外进入服务缺失分支。

| 层次 | 额外检查 |
|---|---|
| 数据库事务 | [账号存储](../../internal/store/account_pool.go) 的 `AccountPoolTxBinder.WithTx` 是独立能力。保留实际 SQLite 实现，防止包装后只满足基础接口而丢失事务绑定。用单连接数据库与删除失败注入验证账号和绑定同时保留，不能借其他连接完成删除 |
| 内存状态 | 事务成功后清理软失败状态、固定记录、待写入记录及运行缓存，账号服务返回后才发布路由快照。验证后台写回不会重新写入已删除账号 |
| 提交后操作 | 固定账号保存及删除后清理固定记录目前忽略持久化错误，切回 Auto 会返回清理错误。单独记录这些已有差异。注入倍率刷新失败并核对数据库、内存和事件，不能假定报错意味着未提交，也不能重放删除 |

**端点删除与解除冷却。** 对照 [端点存储接口](../../internal/api/endpoint/storage.go) 和 [调度接口](../../internal/api/endpoint/scheduling.go) 保留以下行为。

- 端点解绑的预检和联合事务内的复核都按 `name#id` 验证端点身份。`target_key` 要穿过 Go 结构、生成绑定、`wailsApi.js` 的归一化和删除弹窗。同名重建后旧弹窗不能删除新端点。
- 清除手动覆盖后若事务未提交，执行原有恢复逻辑。已提交但运行态移除失败时，禁止恢复指向已删端点的覆盖。发布路由快照只执行一次。需要重新读取路由的事件在锁外发出。
- 保留 [EndpointService](../../internal/service/endpoint.go) 阻止新请求选择目标端点、等待已准入请求完成及失败解除阻止的顺序。端点事务提交回调先发布路由快照，再移除运行态端点，与账号路径分别验证。
- 手动解除冷却保持端点 ID 和 revision 校验，写入清除记录失败保留待重试状态。删除成功后清理旧标记，旧写回不能使已解除的冷却复活。
- 账号池不可用时 `/v1/responses` 与 `/v1/responses/compact` 保持原有未就绪错误。启动连通性检查失败只进摘要与日志。模型路由初始化失败时区分设置读取失败和已经启用但绑定加载失败两条路径。

**验收与回退**　[解绑与回滚测试](../../internal/desktop/upstream_delete_unbind_test.go) 和[并发冲突测试](../../internal/desktop/upstream_delete_conflict_test.go) 覆盖账号与端点删除失败回滚、同名重建、预览过期、并发固定和分组变化。另跑冷却、路由恢复、并发开关、错误策略、前端删除弹窗与请求切换器回归。增加对同一锁实例和提交后事件次数的验证。单次切换锁归属必须和两个服务的注入一起回退。发现锁顺序反转、旧弹窗误删或快照早于提交时停止该批，保留隔离样本用于复现。

**事件回调验收**　现有解绑测试的两套装配各只创建一路路由，且 `App.ctx` 为空，[模型事件](../../internal/api/routing/model.go) 会提前返回。增加装配层测试，提供非空上下文、两套路由服务、共享写锁、真实设置回调及可观察的事件接收端。让事件实际执行到 Codex `ListBindings`，限时检查无重入阻塞，并分别核对提交、回滚、过期预览和手动覆盖恢复的事件内容、次数与顺序。

### P5　接入管理、订阅代理与专用入口

按 **共享管理器与接口 → 订阅监听 → Codex 客户端接入与历史 → Claude Code 入口** 四批推进。用合成客户端配置、私有测试目录和回环端口，禁止在个人正在使用的配置、会话库和正式监听上做切换实验。

| 批次 | 实施重点 | 必测故障与预期 |
|---|---|---|
| P5a | 先确定唯一的 `clientaccess.Manager`、`codexhistory.Manager`、上下文与关闭责任。保留 [EditListener](../../internal/clientaccess/manager.go) 操作队列和 [ChangeChecked / RestoreChecked](../../internal/clientaccess/restore_listener.go) 完整能力，检查历史恢复和进度读取的运行时接口 | 并发轮换与恢复串行，取消仍可及时到达。同版本重新创建的入口必须拒绝旧预览及旧恢复记录，运行 `TestAppRound4P0_RealServiceCallersProtectRecreatedC1` |
| P5b | 将 `subscriptionProxyDeps`、保存、轮换、状态读取与 `updateSubscriptionProxyRuntime` 归入同一控制器。普通保存和轮换经共享队列，旧启停方法只核对意图，实际启停走联动预览 | 拒绝旧 revision，状态读取不意外启动或覆盖新监听。首次保存或轮换已落盘但监听失败时，保留一次性地址与 `RuntimeError` 同时返回的语义 |
| P5c | 将 `accessEndpoint` 接入前两批提供的能力。手动同步、联动接入、恢复、撤回恢复共享历史管理器。信号统计沿用 P1b 的查询 | 首次接入、停订、续订、恢复及撤回都用临时副本。保留预览身份、版本与哈希校验。中断恢复后配置、监听和会话归属一致，轮换后旧地址不再适用 |
| P5d | 先取得主入口的当前地址和鉴权状态，再在 `claudeCodeEntryMu` 下预览、保存、应用与补偿。订阅额度开关仍使用装配时记录的代理处理器 | 过期预览不写入，最终保存失败执行补偿，重启继续处理待完成操作。主端口与专用监听可独立识别，关闭独立入口不关闭主代理 |

区分配置已保存和监听已生效。首次保存、轮换时访问地址的返回条件要与原行为一致，普通设置列表不能额外泄露访问凭据。启动时可能已持应用写锁，订阅对账日志、Claude 启动恢复都不得重入该锁。入口停止时只释放自己的监听与连接。

- P5b 和 P7a 都要验[启动后的接入核对](../../internal/api/codexaccess/runtime.go)。首次启动和迁移重试均在写锁释放后异步读取状态。保留对 `shutdownDone`、`closing` 及上下文取消的检查，仅在有待处理记录且应用上下文可用时通知前端，不能自动执行恢复。
- P5d 保留[写入前复核](../../internal/api/claudeentry/access.go)。运行中切到主入口时，在专用锁内通过 `main.current` 尝试获取应用读锁，失败即返回重新预览。成功后重新确认地址、实际监听与最新鉴权。启动恢复直接使用持锁快照，分别测试两种装配。

**验收与回退**　13 个入口通过对照。重点运行 `TestCodexSubscriptionProxyLateStatusPreservesNewListener`、`TestSubscriptionProxyStatusReconcilesWhileAppMutexHeld`、`TestSetupCodexSubscriptionProxyReturnsWithStartupLockHeld`、`TestClaudeCodeAccess_StartupReconcilesCommittedAddressWithoutAppLockRecursion` 和接入恢复往返测试。失败时先停止本批测试监听，保留未完成记录，按原恢复逻辑核对副本后回退代码。不能以覆盖整份配置或删除恢复记录代替补偿。

### P6a　自动更新与请求排空

1. 先抽离更新检查、签名和安装条件，再迁移下载、调度、重启与回执。`internal/updater` 的管理器不持有 `*App`，通过构造参数接收版本信息、设置读写、通知、请求活动、关闭状态及 Wails 的检查、下载、重启函数。与 Wails 同名包使用明确的 Go 导入别名。
2. 保留 [main.go](../../main.go) 最先调用的 `updater.HandleHelperMode()`。`main.Version`、`main.Commit`、`main.BuildTime` 继续由现有 [发布工作流](../../.github/workflows/release.yml) 注入。核对隔离验收覆盖的 `appUpdateAPIBase` 和签名公钥变量，需保留的链接器入口留在根包后显式传值，禁止改变正式验签公钥或失效行为。
3. 将 [请求活动](../../internal/desktop/trayui/request_activity.go) 中读取计数和按来源排空的能力先接到现有 `monitor.RequestActivity`。更新和托盘退出使用同一计数，取消其中一个不能取消另一个。不要用另一套计数替代主代理关闭时等待处理器退出的逻辑。
4. 保持写入待处理回执后才重启。调用外部 `Restart` 前释放更新锁，避免同步进入退出流程时自锁。启动时先消费回执，再进行可能失败的网络初始化。安装失败、取消等待和超时恢复均按原逻辑处理。
5. [重启看门狗](../../internal/updater/restart.go) 等待 35 秒，仅在已请求重启、仍处于重启中且尚未进入关停时恢复接收请求并保留回执。`Stop` 取消并等待它退出。与 P7b 的 20 秒关停等待分别测试。

**验收与回退**　7 个入口，覆盖签名不匹配拒绝安装、下载取消、回执写入失败、重启失败、自动检查停止、重复通知去重和 `TestAppUpdate_CancelKeepsTrayDrain`。只用测试发布源和模拟重启，不触发正式更新。回退时更新管理器、设置回调及排空接入同批恢复，保留既有回执格式。

### P6b　托盘与平台文件

先分离读快照与执行动作，再迁移窗口事件、菜单、图标与通知，最后整体迁移原生桥。保留 `internal/tray` 的纯逻辑和测试，将 Wails 相关内容放到 `internal/desktop/trayui`，不让平台框架进入通用菜单模型。

- **快照。** 将 `app_tray_snapshot.go` 中读取统计、路由、账号、隐私与更新的逻辑接到相应业务入口。启动或迁移失败时按现有规则快速显示可用信息。保留原生菜单打开时的快速快照和超时处理。
- **动作。** 固定、切回 Auto、解除冷却、隐私局部更新、切换客户端和设置写入复用对应业务写入路径。托盘和前端对同一操作的最终状态和事件保持一致。退出确认、等待完成、取消和窗口驻留仍由原状态机决定。
- **原生文件。** 将 `app_tray_darwin.go`、`app_tray_darwin_test.go`、`app_tray_other.go`、`tray_panel_darwin.h`、`tray_panel_darwin.m` 放在同一目标包目录。保留 `darwin && !server`、`!darwin || server`、Objective-C 编译参数、框架链接及 5 个 `//export` 回调。同步检查头文件声明、回调注销与字符串释放，不能在新旧包重复导出同一符号。
- **窗口。** 验证 macOS 全屏退出后隐藏、Dock 重开、Windows 首次可见时机、关闭到托盘、切换菜单、系统通知和退出后无残留回调。

由 `desktop` 装配 `trayui`，向其提供菜单所需的快照和动作函数。回调签名使用已有的托盘类型或基础值，避免 `trayui` 反向引用 `desktop.SystemStatus`。动作返回值保留是否实际变更的标志，分别核对无变化、成功和失败时的回执与事件。

**验收与回退**　托盘新增 Wails 方法数应为零。按第 3.1 节验证冷启动导航握手。检查更新等待和托盘退出同时发生、空闲 WebSocket、最后一个请求完成通知已被消费、隐私复制时令牌过期等路径。macOS 原生桥必须在带图形环境的 macOS 上验证。原生文件、构建约束和 Go 回调作为一个整体回退，不能只恢复其中一侧。

### P7　收拢生命周期并清理根目录

将 `app.go` 剩余逻辑按启动与迁移、资源装配、主代理、热重载、事件、关闭分别放在 `internal/desktop` 中。`main.go` 继续持有嵌入的 `frontend/dist`、`build/appicon.png`、`config/config.yaml` 及参数和版本信息。通过构造参数传入资源和配置路径是否显式指定。保留 Wails 窗口、错误格式化与服务注册的入口。`SimpleHandler` 等日志实现归回 `internal/logging`，日志流的启动与停止由桌面层协调。

#### P7a　启动、迁移与热重载

1. 先处理更新助手、命令行参数和版本查询，再调用 `appdir.MigrateLegacyAppDataDir`。目录迁移失败时只显示错误，不注册业务服务。
2. 创建 Wails 应用、窗口和托盘，注册根服务。`ServiceStartup` 记录上下文后异步启动。打开核心库，执行迁移协调器、加载运行配置、初始化增量 schema。失败时恢复页面仍可查询状态，不启动代理、连通性检查或更新任务。
3. 日志和事件总线 → 追踪器与设置 → 端点管理器和存储 → 定价、账号池、隐私 → 路由初始化、倍率同步与手动覆盖恢复 → 启动端点管理器。核心库的生命周期独立于用量追踪开关。
4. 主代理及中间件 → Codex 订阅入口 → Claude Code 专用入口 → 热重载、事件桥和历史收集 → 标记运行并异步调度连通性检查 → `completeStartup` → 更新器。专用入口失败不拖垮正常主端口。
5. 初次启动和 `RetryStartupMigration` 共享同一套准备与装配步骤。协调器报告完成时不能提前把整个应用标成就绪。`GetMigrationStatus` 不等主锁。[GetSystemStatus](../../internal/desktop/status.go) 仅在首次启动尚未结束且读锁不可用时返回启动快照。首次尝试结束后的重试和热重载期间都要等待读锁，不能误报代理停止。

**启动边界。** `startupDone` 在首次尝试失败时也会关闭。[迁移重试](../../internal/desktop/migration.go) 需要已有协调器，初始化协调器前的失败须重启。验证 `startupMu.TryLock` 拒绝重复启动，以及重试与退出并发时的资源归属。迁移前的重试入口未显式拒绝关闭中的调用，P7 已补上关闭检查。主监听绑定失败时启动仍可能继续，分别断言 `IsProxyRunning` 的运行标志、`GetSystemStatus` 的监听状态与实际端口，不能只看首次尝试已结束。

**热重载。** 保留用户数据路径覆盖、时区策略变更、追踪器通知、旧日志发射器停止和新日志处理器接入的顺序。同步配置监听器、端点管理器、代理处理器和鉴权中间件。重复热重载后，同一请求只推送一次事件，定价仍取 SQLite 中的配置。

迁移前替换发射器时没有恢复已启用的日志流，现由[桌面日志装配](../../internal/desktop/logs.go) 负责恢复。[前端日志订阅](../../frontend/src/hooks/useWailsLogs.js) 依赖挂载和激活。保持日志页开启，重载两次后逐条核对合成日志，既查重复也查漏发，再测未启用及切页重开。对基线已存在的问题单列复现结果，修复与拆包分开。

#### P7b　请求排空、关停与收尾

| 资源与所有者 | 迁移前的取消、等待及超时语义 | 要验证的边界 |
|---|---|---|
| [主代理](../../internal/desktop/proxy_lifecycle.go) | 关闭新请求入口，通常给 HTTP 关停 10 秒。超时取消上游 I/O 并强制关连接，之后仍等待全部已接收处理器退出 | 最后一笔费用和状态写回先于关闭写入服务，等待本身可能超过 10 秒 |
| [订阅代理](../../internal/proxy/subscription_runtime.go) | 外层通常 15 秒，内部 HTTP 关停至多 10 秒，主动关闭 WebSocket，等待处理器受外层上下文限制 | 分别验证活跃和空闲连接，超时返回后检查有无迟到的写回 |
| [Claude Code 专用入口](../../internal/proxy/claude_code_entry.go) | 通常给 10 秒，超时后强制关闭并记录告警，`Stop` 仍可返回 nil，无主代理那样的额外等待 | 同时观察日志、端口、处理器退出和最终结算，不能凭 nil 判定完成 |
| [启动连通性](../../internal/desktop/startup_connectivity.go)、事件桥和历史收集 | 启动检查异步执行，事件桥与历史收集分别按 2 秒和 30 秒循环，依赖上下文退出，关停未逐一等待 | 人为阻塞后触发退出，核对回调不再触碰已关闭的服务和数据库 |
| [配置监听](../../config/config.go) 和[托盘](../../internal/desktop/trayui/tray.go) | 配置重载有 500 毫秒延迟，停止定时器无法等待已开始的回调。托盘停止更新、取消指标采集并注销 5 个原生回调 | 让已进入的重载与关停交错，验证关闭后的事件、原生回调和句柄释放 |

**原关停顺序与验收点。** P7 实测后调整了配置监听、后台任务和三处入口的等待顺序，最终顺序见第 7.9 节。

1. 标记关闭、停止托盘并用独立的关闭上下文等待首次启动结束。普通退出保持原来的等待方式。[更新重启的 20 秒](../../internal/desktop/shutdown.go) 从停止托盘后开始，限制外层等待时长。等待 `startupDone` 时若命中超时分支，直接返回且不调用 `shutdown`。已进入清理再超时，后台工作仍可能继续。分别记录外层返回及资源实际释放的时刻。
2. 依原条件关闭客户端接入管理器和更新器，再停订阅监听及 Claude Code 入口，然后停止主代理接收新请求。等待请求回调时不得持有应用写锁。
3. 主代理优雅关停超时时，取消上游 I/O 并等待已接收的处理器完成结算。随后停止账号池写回、端点管理器、隐私来源同步、用量追踪，最后释放核心数据库。再停止事件总线、配置监听和日志发射器。并发关闭不能重复释放。
4. 将 `main_appdir_test.go` 里的数据库关闭场景随生命周期迁到桌面包，目录迁移前置检查留在根包。删除已无调用方的过渡别名和测试装配，检查根包无新业务逻辑。更新仍指向旧路径的开发说明。

**验收与回退**　系统、迁移与日志共 10 个入口，另验两个生命周期钩子。以 `TestAppShutdown_CancelsAndSettlesRequestsBeforeAccountWriter`、`TestSubscriptionProxyRuntimeStopClosesActiveWebSockets` 和 `TestClaudeCodeEntryRuntime_ApplyStopAndPortConflict` 为起点。补三个入口同时有请求的普通退出、强制超时和更新退出，验证资源释放顺序。若装配出现重复启动、数据库提前关闭或遗漏事件，回到上一批已通过的装配方式，前面已验收的业务包继续使用。

## 5. 验证与回退

以下是各阶段的验证清单，已实际执行的范围、基线差异和待验项见第 7 节。

### 5.1 每批操作顺序

1. **实施前预览。** 列出现有文件、新增路径、移动对照、预计变更总数，包含测试、平台文件和生成绑定。按仓库约定，预计任务触及 10 个及以上文件时先等用户明确回复“确认执行”。删除、整份替换和批量迁移另列预览。阶段划分用于控制风险，不能用拆小批次规避确认。
2. **先取得基线。** 用相同的构建标签、系统、依赖版本和合成数据运行目标测试。缺少等价性检查时，先补可以在旧实现上通过的场景。嵌入资源依赖 `frontend/dist`，从干净检出开始时，先用仓库已有绑定和前端依赖准备资源。
3. **迁移并切换。** 只移动当前批次涉及的逻辑和测试。让旧入口委托新实现，在同一批移除旧实现。检索原文件名、私有辅助函数及所有调用方，核对没有绕过原校验路径。每批结束都能单独运行。
4. **验证并记录。** 目标单测 → 绑定与静态检查 → 相关包和前端构建 → 桌面冒烟 → 涉及并发时的竞态回归。比对基线，按项目规范格式化，检查未发生无关重排。每批保留一份可独立回退的变更，只有获得提交授权后再提交。

### 5.2 建议验证命令

**后端。** 以下从仓库根目录执行。试点后针对已存在的新包运行目标测试。P2 的 OAuth 与 P4 的账号池或调度调整至少覆盖列出的七个包和前端构建，P5 还需包含客户端和历史包。

~~~sh
# P0 记录根包基线，P1 以后仍需覆盖根包入口
go test -count=1 .
go test -count=1 ./internal/store ./internal/accountauth ./internal/service
go test -count=1 ./internal/proxy ./internal/proxy/handlers ./internal/tracking

# P1 试点后
go test -v -count=1 -run 'Test(UsageHeatmapRange|GetUsageHeatmap)' ./internal/desktop ./internal/api/usage
go test -count=1 ./internal/api/... ./internal/timezone

# P4 协调器落地后，重复执行易受时序影响的场景
go test -v -race -count=10 -run 'Test(App_Delete|UpdateModelRoutingSettings_Concurrent|CooldownPending|ClearEndpointCooldown)' ./internal/desktop ./internal/api/... ./internal/upstream

# P5、P6 和 P7 分别补充已迁入的包
go test -count=1 ./internal/clientaccess ./internal/codexhistory ./internal/api/...
go test -count=1 ./internal/updater ./internal/tray ./internal/desktop/...

# 最终开发回归，命令不用于发版
go test -count=1 ./...
go test -race ./...
go vet ./...
go list -deps . >/dev/null
check_dir="$(mktemp -d /tmp/sinuo-desktop-check.XXXXXX)"
go build -o "$check_dir/Sinuo" .
~~~

`go test -run` 未匹配到测试也可能返回成功。必须核对实际用例名和执行数，迁移后如有必要调整包路径与筛选条件。对竞态检测、平台依赖或已有失败单列未验证项。当前检出没有 `scripts/run_tests.sh`，直接使用现有 Go 测试入口。上述筛选已按迁移后的测试位置更新。

**Wails。** 在基线和候选版本分别使用同一版本的 `wails3` 执行，记录两个输出目录。按实际构建标签补齐与 `build/Taskfile.yml` 一致的 `-f` 参数。避免直接运行会清空工作区生成目录且依赖 `go:mod:tidy` 的任务来做探测。

~~~sh
bindings_dir="$(mktemp -d /tmp/sinuo-bindings.XXXXXX)"
wails3 generate bindings -i -clean=false -d "$bindings_dir" .
git diff --no-index -- frontend/src/bindings/sinuo/app.js "$bindings_dir/sinuo/app.js"
~~~

`git diff --no-index` 返回 1 仅说明存在差异。另对比两份临时生成目录，包括 `index.js`、`models.js` 和新增子目录。按函数建立“名称 → 编号、参数、返回字段”清单，逐项比较。对可选字段另加 JSON 样例检查，尤其是 `target_key`、`first_content_ms`、`cache_creation_tokens` 和 `privacy_warnings`。只允许已解释的类型路径、注释和导入变化。确认实际要同步的文件后，再用候选绑定验证前端。不得只对仓库旧绑定运行构建。

**前端。** 从仓库根目录切换到 `frontend/` 后运行现有 Node 测试。按阶段增加受影响目录的测试，最后执行 lint 和生产模式前端构建。

~~~sh
cd frontend
node --test src/utils/wailsApi.test.js src/workspaceInteractions.test.js
node --test src/pages/overview/utils/usageHeatmap.test.js src/pages/requests/index.test.js
node --test src/components/model-routing/upstreamDeleteImpact.test.js src/pages/account-pool/index.test.js
node --test src/components/codex-access/CodexStandardAccessView.test.js
node --test src/components/app-update/appUpdateRestart.test.js src/components/app-update/appUpdateView.test.js
node --test 'src/**/*.test.js'
npm run lint
npm run build
~~~

### 5.3 桌面验收清单

使用隔离的桌面数据目录和临时端口。覆盖 Windows、Linux、macOS 的原生构建与打开窗口，macOS 额外核对本机原生托盘桥。平台暂不可用时记录具体缺口，不能从本机编译推断其他平台已通过。不推版本标签、不调用发布工作流来替代开发验证。

| 场景 | 操作 | 通过条件 |
|---|---|---|
| 启动与恢复 | 空配置、旧库、迁移失败后重试、禁用用量追踪 | 迁移未完成可见进度，失败不启动业务，恢复只启动一次，核心库独立可用 |
| 统计与请求 | 模拟 Claude 与 Codex 请求、缓存命中、跨日与压缩请求 | 同一范围下请求数、令牌、成本、过滤项和明细与基线一致 |
| 错误与事件 | 传入非法参数，热重载两次，再触发一条请求和一次托盘操作 | 原错误文本可见，无重复事件、日志或旧状态覆盖 |
| 路由与账号 | 固定、Auto、组间移动、预览删除后并发改绑定、同名重建 | 不误删、不丢开关、不复活冷却，前端与托盘一致 |
| 代理和接入 | 三个入口分别启停，模拟端口占用、访问地址轮换、预览过期和恢复 | 独立入口故障不影响主端口，失败补偿后配置与监听一致 |
| 隐私与授权 | 使用合成秘密预览、取消、提交、回填及过期授权 | 预览与列表保持脱敏，授权按原流程校验，日志不新增敏感内容 |
| 更新与退出 | 活跃请求中等待退出、再取消更新，模拟升级失败和超时 | 两个排空来源独立，按 P7b 分别核对三处监听的结算、返回与资源释放时刻 |
| 窗口和托盘 | 隐藏、重新打开、快捷键、菜单动作、退出和重启 | 原生回调一次生效，窗口可恢复，菜单状态与实际运行一致 |

### 5.4 回退边界与完成标准

- **以最近一次通过验收的批次为回退点。** 绑定、Go 入口、业务实现和关联测试作为一组回退。后续批次已依赖该接口时先按逆序撤回依赖方。保留用户原有工作区改动，不能整体重置工作区。
- **代码回退与数据恢复分开。** 本次不修改 schema、配置格式和历史记录。事务已提交、配置已修改或外部监听已切换时，回退代码不能撤销这些副作用。先在隔离环境核对提交状态、待恢复记录及资源持有者，使用原有恢复机制。不能用旧库覆盖后来产生的数据。
- **暂停扩大范围的信号。** 方法编号改变、未解释的 JSON 差异、启动或退出卡住、竞态、脱敏失效、重复事件、配置与监听不一致、事务外提前发布。复现并处理对应批次后重新验证。
- **每批交付记录。** 写明基线提交、实际变动清单、已迁方法、绑定差异、实际执行和跳过的测试、各平台冒烟结果、未验证风险及回退点。测试拆分或合并时保留原测试到新场景的对应关系。
- **最终检查。** 根目录只保留第 2 节的边界职责。各新包无反向依赖，已迁单元测试可独立运行，已有行为场景全部有归属。复核没有为压低文件数把大段业务塞回 `app.go`，也没有新增统一大对象、重复的状态管理、长期兼容层或绕过校验的备用路径。

## 6. 原文件去向清单

以下按基线文件名列示，表内目标包相对 `internal/`。实现列表示主责，涉及多包的逻辑按第 4 节分开。测试跟随被测行为迁移，跨模块测试留在装配层或共同的业务边界。文件进入目标包后可去掉冗余的 `app_`、`app_api_` 前缀。

### P1　用量与请求（6 个非测试文件，9 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| api/usage · 范围、汇总和图表 | `app_api_chart.go`、`app_api_model_usage.go`、`app_api_usage_heatmap.go` |
| api/usage · 请求、会话与用量 | `app_api_usage.go`、`app_api_request_sessions.go`、`app_api_request_upstreams.go` |

关联测试

- `app_api_chart_test.go`、`app_api_model_usage_test.go`、`app_api_request_sessions_test.go`
- `app_api_usage_cache_creation_test.go`、`app_api_usage_heatmap_test.go`、`app_api_usage_model_consistency_test.go`
- `app_api_usage_session_test.go`、`app_api_usage_test.go`、`app_privacy_warnings_test.go`

### P2　隐私和 OAuth（6 个非测试文件，3 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| api/privacy | `app_api_privacy.go`、`app_api_privacy_exact.go`、`app_api_privacy_import.go`、`app_api_privacy_restore.go`、`app_api_privacy_sources.go` |
| api/oauth | `app_api_openai_oauth.go` |

关联测试

- `app_api_openai_oauth_test.go`、`app_api_privacy_sources_test.go`、`app_api_privacy_test.go`

### P3　设置、目录和定价（10 个非测试文件，6 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| api/settings · 设置校验与保存 | `app_api_settings.go`、`app_settings_lan_access.go`、`app_settings_retention.go`、`app_image_generation.go` |
| api/settings · 目录与代理读取 | `app_api_claude_models.go`、`app_api_codex_models.go` |
| api/pricing | `app_api_channel_pricing.go`、`app_api_model_pricing.go`、`app_channel_pricing_defaults.go`、`app_model_pricing_defaults.go` |

关联测试

- `app_api_model_pricing_test.go`、`app_api_settings_test.go`、`app_image_generation_test.go`
- `app_model_pricing_defaults_test.go`、`app_settings_cleanup_test.go`、`app_settings_lan_access_test.go`

### P4　账号、端点和路由（6 个非测试文件，10 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| api/account，跨服务写入归 upstream | `app_api_account_pool.go` |
| api/endpoint，删除协调归 upstream | `app_api_endpoint.go`、`app_api_endpoint_scheduling.go`、`app_api_storage.go` |
| api/routing，共享锁与解绑归 upstream | `app_api_claude_routing.go`、`app_api_model_routing.go` |

关联测试

- `app_api_account_pool_metadata_test.go`、`app_api_account_pool_test.go`、`app_api_claude_routing_test.go`
- `app_api_codex_search_routing_test.go`、`app_api_endpoint_scheduling_test.go`、`app_api_model_routing_concurrency_test.go`
- `app_api_model_routing_recovery_test.go`、`app_api_soft_failure_policy_test.go`、`app_api_storage_test.go`
- `app_api_upstream_delete_unbind_test.go`

### P5　接入与专用入口（8 个非测试文件，7 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| api/codexaccess · 订阅监听 | `app_api_subscription_proxy.go`、`app_subscription_proxy.go` |
| api/codexaccess · 接入和历史 | `app_client_access.go`、`app_client_access_signals.go`、`app_codex_history.go` |
| api/claudeentry | `app_claude_code_access.go`、`app_claude_code_entry.go`、`app_claude_subscription_rate_limit.go` |

关联测试

- `app_api_subscription_proxy_test.go`、`app_claude_code_entry_test.go`、`app_claude_subscription_rate_limit_test.go`
- `app_client_access_restore_test.go`、`app_client_access_signals_test.go`、`app_client_access_standard_test.go`
- `app_subscription_proxy_reconcile_test.go`

### P6a　更新（8 个非测试文件，5 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| updater · 调度与下载 | `app_update.go`、`app_update_setup.go`、`app_update_cleanup.go`、`app_update_signing.go` |
| updater · 安装与重启 | `app_update_install.go`、`app_update_install_darwin.go`、`app_update_install_other.go`、`app_update_restart.go` |

关联测试

- `app_update_cleanup_test.go`、`app_update_install_test.go`、`app_update_restart_test.go`
- `app_update_signing_test.go`、`app_update_test.go`

### P6b　托盘（13 个非测试文件，9 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| desktop/trayui · 动作与快照 | `app_tray.go`、`app_tray_actions.go`、`app_tray_entries.go`、`app_tray_model_routing.go`、`app_tray_privacy.go`、`app_tray_receipt.go`、`app_tray_snapshot.go` |
| desktop/trayui · 窗口与平台 | `app_tray_icon.go`、`app_tray_notify.go`、`app_tray_lifecycle.go`、`app_tray_darwin.go`、`app_tray_other.go` |
| desktop 和 desktop/trayui 各保留其使用的部分 | `app_request_activity.go` |

关联测试

- `app_tray_codex_search_test.go`、`app_tray_darwin_test.go`、`app_tray_entries_test.go`
- `app_tray_menu_content_test.go`、`app_tray_model_routing_test.go`、`app_tray_notify_test.go`
- `app_tray_privacy_test.go`、`app_tray_receipt_test.go`、`app_tray_test.go`

### P7　生命周期与进程边界（10 个非测试文件，8 个测试文件）

| 目标 | 原实现文件 |
|---|---|
| 保留根入口，装配迁至 desktop，日志设施归 logging | `main.go`、`app.go` |
| desktop · 启动、配置与状态 | `app_api.go`、`app_api_migration.go`、`app_config.go`、`app_startup_connectivity.go` |
| desktop · 事件、日志、请求与关停 | `app_events.go`、`app_logs.go`、`app_proxy_lifecycle.go`、`app_shutdown.go` |

关联测试

- `app_account_pool_store_test.go`、`app_api_migration_test.go`、`app_config_test.go`
- `app_proxy_lifecycle_test.go`、`app_shutdown_test.go`、`app_startup_connectivity_test.go`
- `main_appdir_test.go`、`main_error_formatter_test.go`

另有两份非 Go 源码 `tray_panel_darwin.h` 和 `tray_panel_darwin.m` 随 P6b 迁移。`app_privacy_warnings_test.go` 归 P1，因为它验证请求记录的 JSON 映射。`app_account_pool_store_test.go` 归 P7，因为它验证启动装配失败时的告警。两处都按被测行为划分。

## 7. 实施记录

实施分支为 `codex/desktop-package-refactor`，首批以 `main` 的 `fb20a53` 为对照和代码回退点。回退试点时同时恢复原实现、根包装配、趋势分桶常量、测试和生成绑定，保留这份方案。热力图试点保留其余 156 个接口。后续各批仍保持 UI、数据库结构与运行配置不变。

### 7.1 P0　迁移前基线与评审清单

- macOS arm64，Go 1.25.6，Wails CLI 与运行库 v3.0.0-beta.27，Node 24.22.1。使用默认构建标签，含原生托盘。按第 6 节与 `git ls-tree` 比对，原 124 个 Go 文件均有归属。两个图标脚本保留在实施分支。
- 仓库的 23 份绑定与临时生成物逐文件相同。根包、store、accountauth、service、proxy、proxy/handlers、tracking、timezone、clientaccess、codexhistory 共 10 个包通过 1,775 个顶层用例，其中根包 277 个。前端 997 个测试通过，Go 与前端构建通过。
- 首轮给整个测试进程指定一个临时 `CODEX_SQLITE_HOME`，覆盖了 5 个客户端接入测试各自创建的数据库目录。保持该覆盖并解析临时目录真实路径，5 个仍失败。仅去掉覆盖后 5 个全部通过，随后重跑上述 10 个包通过。前后两轮正式对照均使用隔离的用户目录和客户端目录，未继承外部 SQLite 路径。
- P0b 的锁与同步回调清单见第 4 节，资源归属和关停边界见 P7b。跨模块故障注入、回调重入和其他平台验收跟随各自阶段，本轮仅做静态核对和现有测试回归。

### 7.2 P1a　热力图试点

[根入口](../../bindings_usage.go) 将参数和 [装配层读取函数](../../internal/desktop/api.go) 传给[热力图查询](../../internal/api/usage/heatmap.go)。读取函数按调用时的活动时区取得快照，持有读锁直到查询返回。追踪器可为空。未在启动前缓存依赖，也未新增服务注册或类型别名。趋势与热力图共用 `usage.TrendMaxBuckets`，图表迁完后收回包内。有效日期桶已排除零值，边界直接按 UTC 固定微秒精度输出。其他接口的零时间处理不变。

| 验证项 | 实测结果 |
|---|---|
| 接口与生成绑定 | 同版本生成结果仍为 1 个服务、157 个方法、157 个模型。逐项比较 157 个函数名、参数、调用编号与实参，全部一致。热力图调用仍为 `2904758366`。3 个类型的注释及字段定义原样迁移。绑定文件共 25 份，差异仅为 `sinuo/{app,index,models}.js` 及新增的 `sinuo/internal/api/usage/{index,models}.js` |
| 契约与范围 | [4 个原测试](../../internal/api/usage/heatmap_test.go) 同名迁移。新增 [3 个入口测试](../../internal/desktop/contract_test.go)（P7 随装配迁移），覆盖未初始化报错、空数组、时区优先级、单周传参及数据库查询期间的读锁。迁移前后各跑过 7 个用例，迁移后加严单周和超时断言，再用 `-race -count=10` 跑完 70 次 |
| 后端 | 同一组 10 个包加新包通过 1,778 个顶层用例，根包 276 个、新包 4 个。逐项核对旧测试无丢失。`go test -count=1 ./...` 和 `go test -race -count=1 ./...` 各通过 2,384 个顶层用例，均跳过 2 个需要外部副本的用例。`go vet ./...`、依赖检查和开发构建通过 |
| 前端 | 同步候选绑定后 997 个 Node 测试通过。lint 为 0 错误、1 个既有警告。前后两次 Vite 构建结果及桌面实际嵌入的资源逐文件相同 |
| macOS 桌面 | 独立临时目录、空白配置库、回环端口，关闭自动更新。以 `Asia/Shanghai` 合成 4 条记录，12 月 24、25、26 日分别显示 1、2、1 条，25 日为 320 Token。点击 25 日进入请求追踪，筛选为 25 日零点至 26 日零点，仅出现当天 00:00:00 与 23:59:59 两条。验证后退出临时实例，正式版保持运行 |

**试点时的验收缺口及既有警告**　当时未取得 `TestSwitchScaleCopy` 和 `TestCoordinatorOfflineCopyDrill` 所需的性能样本和离线迁移副本。未在 Windows、Linux 做桌面验收。前后两次都有 macOS 链接目标版本与重复 `-lobjc` 警告，以及 [upstreamDeleteImpact.js](../../frontend/src/components/model-routing/upstreamDeleteImpact.js) 的 `family` 未使用警告。本次不改这些无关项。

### 7.3 P1b　其余查询与调用方

- [根入口](../../bindings_usage.go) 合计 16 个查询。时间范围和分桶上限收归 [usage](../../internal/api/usage/)，零时间统一由 [timezone.FormatAPI](../../internal/timezone/policy.go) 转为空字符串。启动前的内存图表不要求时区已经就绪。请求列表、会话、上游明细和接入信号沿用同一个请求结构。
- [追踪器](../../internal/tracking/usage_summary.go) 承担汇总读取，保留内存热池、历史窗口和托盘用量口径。以相同的合成数据对照迁移前后 9 个场景，汇总的 JSON 与错误一致。
- 根包、usage、tracking、timezone 竞态测试通过 523 个顶层用例。157 个绑定的入口、参数、调用编号和模型字段保持一致。前端 997 项测试通过，构建产物逐文件一致。

### 7.4 P2　隐私和 OAuth

- [隐私包](../../internal/api/privacy/) 保留 30 个接口。托盘直接使用局部更新能力，公开到 Go 包外的 PatchPrivacySettings 没有注册成 Wails 方法。合成测试覆盖无变化不通知、解锁后回调、字典失效、来源脱敏、提交时重新读取和取消预览。
- [OAuth 包](../../internal/api/oauth/) 保留 2 个接口。每个运行实例只初始化一次会话表，按请求读取当前配置。使用本机模拟服务验证失效、过期、错误参数、并发只消费一次及取消，未连接真实授权服务。
- 根包、三个业务 API 包、store、accountauth、service、proxy、proxy/handlers、tracking 通过 1,625 个顶层用例。根包和隐私、OAuth 竞态测试另通过 245 项。绑定仍为 1 个服务、157 个方法和 157 个模型，前端 997 项测试及产物对照通过。

### 7.5 P3　设置、目录与定价

- [30 个转发方法](../../bindings_settings.go) 分别委托 [settings](../../internal/api/settings/) 与 [pricing](../../internal/api/pricing/)。共用一份设置服务。启动恢复及设置变更回调直接应用依赖，不重复申请应用锁。三种代理读取器共享设置来源。单项与批量共用校验规则，保留不同的回调条件和图像密钥处理。
- 设置与目录保留 11 个原测试，增加 5 个，另验身份策略缓存失效与单个请求的重试快照。定价迁入 7 个独立原测试，保留一项跨端点结算集成测试。增加 4 项测试覆盖写入与刷新失败、显式零价、倍率锁、账号类型与在途改价。同一用量调整前后结算为 0.2 和 0.4 美元，临时 SQLite 重开后数值不变，重复 10 次通过。
- 两包及根包首轮通过 228 个顶层用例，6 包筛选竞态测试通过 100 项。设置、定价包分别再完成 2 轮和 3 轮竞态检查。7 份绑定发生模型归属或路径变化，157 个调用和数据结构对照一致，997 项前端测试通过，构建内容相同。

### 7.6 P4　上游与路由

- [49 个转发方法](../../bindings_upstream.go) 分到 [account](../../internal/api/account/)、[endpoint](../../internal/api/endpoint/)、[routing](../../internal/api/routing/)。[协调器](../../internal/upstream/coordinator.go) 给两套路由服务注入同一个锁。影响清单、账号及端点的事务分别位于 [impact.go](../../internal/upstream/impact.go)、[account.go](../../internal/upstream/account.go) 和 [endpoint.go](../../internal/upstream/endpoint.go)。
- 单连接临时数据库启用两套真实路由、运行上下文和设置回调，替换窗口事件接收端。过期预览不发事件。账号回滚不发已提交事件。端点回滚依次发出清除和恢复手动覆盖的事件。事务提交后释放写锁再读取 Codex 绑定，只发一次模型路由变更。模拟倍率刷新失败，确认删除和解除固定已生效，不重放操作。
- **独立并发修复。** 迁移前的 GetEndpoints 仅复制指针。并发触发健康检查时，竞态检测定位到 [状态更新](../../internal/endpoint/health_check.go) 与列表读取冲突。[端点列表](../../internal/api/endpoint/endpoint.go) 改用端点的现有读锁取值，回环健康检查与并发列表刷新专项通过 15 轮。JSON、错误和调度策略不变。
- 16 个有测试的包通过 1,707 个顶层用例，竞态回归通过 318 项。事件与锁次序另重复 10 轮、共 40 次。11 份生成文件变动，157 个调用和字段定义一致。前端 997 项测试通过，构建内容相同。

### 7.7 P5　订阅监听与专用入口

- [codexaccess](../../internal/api/codexaccess/) 持有接入管理器、历史管理器、监听与操作队列。保留 7 个接口和带状态复核的监听操作。装配层保留启动持锁测试，包内 24 项用例包含原有的接入恢复往返与重建保护，另验证进度读取、当前接入产生的请求与历史请求的区分。晚返回状态、持锁对账和操作期间读取进度另跑 8 轮。
- [claudeentry](../../internal/api/claudeentry/) 保留 6 个接口。启动使用已有快照，运行时持专用锁写入前复核主端口。15 个用例覆盖写锁忙、鉴权变化、端口变更、专用入口停止、保存补偿和额度通知。包级竞态 2 轮，关键场景 5 轮通过。
- [13 个根入口](../../bindings_desktop.go) 接入后，主机与相关包普通测试通过 1,279 项，6 包竞态回归通过 357 项，均缺少外部性能样本而跳过 TestSwitchScaleCopy。所有接入验证仅使用临时用户目录、合成配置和本地监听。绑定模型仅改变归属，157 个调用及字段不变，997 项前端测试通过，构建内容相同。
- **日志指针。** P5 以原子操作发布日志指针。P7 保持同一日志器，热重载时切换底层处理器，已有的日志器引用也能跟随切换。订阅监听在已持启动写锁时可读取日志器，模型目录在需要记录告警时获取当前日志器。

### 7.8 P6　自动更新与托盘

- [更新管理器](../../internal/updater/) 接管 7 个方法。入口仍先执行 Wails 更新助手，再解析命令行。[应用装配](../../app.go) 注入版本、提交、构建时间、验签公钥和检查地址。验证待处理回执、重启时释放锁、35 秒看门狗与停止等待。使用模拟回调，未安装正式更新。
- [托盘控制器](../../internal/desktop/trayui/) 接管窗口、原生菜单、快照、通知、快捷键和导航，不新增前端接口。托盘、更新器及关停共用原有的请求活动计数，各自按来源控制排空。今日统计先取得依赖再释放装配锁，沿用独立核心库和 5 秒查询时限。
- 原生头文件和 Objective-C 实现与 `main` 逐字节一致。macOS 开发二进制中 5 个面板回调各有一个导出。托盘 67 项、更新 33 项测试包含原生菜单和快捷键、动作分发、导航只投递一次、隐私复制复核、等待退出及取消更新。P6 结束时 7 包共通过 280 项。

### 7.9 P7　运行实例、重载和关停

[运行实例](../../internal/desktop/runtime.go) 组装组件并管理生命周期。根包 [App](../../app.go) 只持有一个运行实例，另有 5 份转发文件。启动与退出钩子仍由 Wails 调用。

| 边界 | 风险和处理 | 验证 |
|---|---|---|
| 启动与重试 | 只提交一次启动任务，未启动即关闭无需等待，关闭中拒绝迁移重试。首次启动与重试共享准备步骤，组件完成后才发布就绪状态。启动中读取配置路径也受锁保护 | [运行实例测试](../../internal/desktop/runtime_test.go) 在迁移后注入 schema 失败，再恢复启动。关闭用量追踪后核心库仍可用。主端口占满时，应用运行标志与实际监听状态各自保留原语义 |
| 日志订阅 | 重建发射器曾丢失前端订阅。[稳定的日志器](../../internal/logging/desktop.go) 在同一把锁下停旧流、释放文件并恢复原订阅 | [日志测试](../../internal/desktop/logs_test.go) 连续重载两次，三条合成日志由只收到一条恢复为逐条收到且不重复。另验旧日志器引用、未订阅、重新进入和并发关闭 |
| 配置发布 | 设置回调原来会原地修改读者正在使用的配置。现在串行处理设置和文件重载，设置应用到副本后再发布，代理和端点健康检查按锁读取快照。[重载](../../internal/desktop/reload.go) 没有重绑端口时沿用实际监听地址 | [配置测试](../../internal/desktop/config_test.go) 并发切换设置、读取状态、发回环请求及触发健康检查。原并发读写可由竞态检测复现，修复后通过。重载后端口保持实际值 |
| 配置监听和后台任务 | 原 500 毫秒延时回调可能在关闭后进入。现在监听循环串行防抖，关闭等待已进入的回调。在应用锁外停止监听及端点探测，等待启动检查、事件桥和历史收集退出 | [监听测试](../../config/watcher_test.go) 验证防抖、回调等待和并发关闭。[运行实例测试](../../internal/desktop/runtime_test.go) 验证阻塞的连通性检查退出前不会提前释放资源 |
| 三处入口关停 | 强制断开连接后，订阅与 Claude Code 处理器仍可能写回。旧流程曾出现两次回调晚于数据库关闭。[关停流程](../../internal/desktop/shutdown.go) 停止三个入口后，等待共享请求计数归零，再释放写入服务、追踪器和核心库。普通退出等待清理结束，更新重启保留 20 秒外层上限 | [监听集成测试](../../internal/desktop/listeners_test.go) 同时挂起三个回环请求，验证并发退出及端口占用。强制关停用 200 毫秒测试时限，外层超时后逐一放行请求，最后一笔写回前核心库始终可用。另由原代理包测试验证 WebSocket 关闭 |

### 7.10 最终验收

| 项目 | 结果 |
|---|---|
| 目录与依赖 | 7 个非测试文件、3 个测试文件留在根目录。10 个业务 API 包与桌面、托盘、上游协调、更新共 14 个包。业务包没有反向引用根包、桌面或 Wails。原根包 277 个测试名称在普通和竞态回归中均有通过记录 |
| 独立目录复验 | 将 Git 已跟踪及未被忽略的新增源码、静态依赖和新构建的前端资源复制到临时目录，Go 构建通过，根包及受影响包 357 项测试通过。在副本执行 `go fmt ./...` 与 `goimports -w` 后，196 个涉及改动的 Go 文件均与工作区一致 |
| 入口与数据契约 | 1 个服务、157 个方法、157 个模型、2 个枚举。对照迁移前后生成物，逐个比较 JS 调用编号、参数、实际传参及规范化类型引用后的字段定义。另按 Go 语法树确认所有转发均只调用同名方法且参数顺序一致。[根包契约测试](../../app_contract_test.go) 检查公开方法、调用编号和参数。绑定从 23 份变为 47 份，原根 `models.js` 的类型按所属包生成，应用入口路径不变 |
| Go 回归 | 在隔离用户、客户端和数据目录中，分别使用新建合成样本执行 `go test -count=1 -p=4 ./...` 及 `go test -race -count=1 -p=4 ./...`。各 2,449 个顶层测试通过，49 个包有测试，5 个包无测试。相对 P1a 增加 63 项。热力图、删除解绑、冷却和并发切换另跑 10 轮，共 250 次通过。`go vet ./...`、依赖检查、macOS 开发构建和版本参数注入通过。`server` 标签的受影响包另通过 352 项 |
| 两项可选演练 | 临时 SQLite 及 512 个合成会话覆盖主入口与订阅入口切换、恢复，核对日志、业务表和配置。独立迁移演练验证备份、迁移和回滚。两项均纳入上述两轮回归。常规环境未提供样本时仍会跳过，结果不代表生产数据规模的性能 |
| 前端 | 997 个 Node 测试通过。重新生成的完整绑定与工作区逐文件一致。Vite 产物与迁移前及实际嵌入资源逐文件一致。lint 0 错误，保留 `upstreamDeleteImpact.js` 的既有未使用参数警告 |
| macOS 桌面 | 独立应用标识、临时用户目录和合成库，关闭自动更新与局域网访问，仅监听 `127.0.0.1` 和 `::1`。三日共 354 Token，点击 12 月 25 日的 320 Token 只出现当天首尾两条请求。核对日志、设置、隐私、定价、Claude、Codex 页面，关闭提示、隐藏后继续监听、快捷键恢复及正常退出。退出码 0，日志显示数据库和事件总线关闭，端口释放 |

**首次回归出现的时序问题。** 首轮普通测试中 `TestDatabaseBackfillWaitAndLock` 的测试写入遇到 SQLite 锁。首轮竞态测试中 `TestMessageQueueAdmitsOversizedMessageWhenEmpty` 读取预算前下一条消息已入队，`TestStreamProcessor_WaitForParsingWithTimeout` 的空等待组先于极短超时完成。这两项是断言失败，未报告数据竞争。三个未改动的用例各自复跑 25 次通过，随后两轮完整回归通过。保留原断言，未把偶发问题当作已修复。

**验收边界。** 本机完成 Windows amd64 桌面版及 Linux amd64 `server` 版交叉编译。Linux 桌面版仍需 GTK 4、WebKitGTK 6 和 CGO 工具链，未完成 Linux 原生桌面构建及 Windows、Linux 实机操作。macOS 临时包申请通知权限返回 `UNErrorDomain 1`，未确认系统通知送达。原生菜单动作由桥接测试验证，未逐项人工点击。保留既有 macOS 链接目标版本和重复 `-lobjc` 警告。未使用正式客户端配置、生产数据库或真实上游账号，未做在线授权、真实更新、签名或发布。

**回退。** 各阶段保留本地验证快照，尚无分阶段提交。持久的代码对照点是 `main` 的 `fb20a53`。需要撤回时按第 5.4 节逆序处理，代码、原生文件和生成绑定配套恢复，保留原有方案及工作区其他改动。
