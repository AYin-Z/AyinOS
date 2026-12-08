# AyinOS 项目进度与唯一交接状态

> 本文档是 `AyinOS` 的**唯一进度、待拍板清单与跨会话交接真相源**。所有状态更新直接维护本文件，禁止另建平行状态报告。

- **最后更新**：2026-12-08 22:18:52 +08:00
- **当前阶段**：**`v0.2.0` MVP 7/7 DoD 全部真机达标并正式常驻上线**。Phase 1.5 设计文档已按 `d28d701` 红队审计收敛，覆盖 7 项 P0、8 项 P1 和 3 项 P2。六篇 RFC 均已成文，包括 [RFC-0005 交互面与审批](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)及 [RFC-0006 数据面与恢复](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)。分期验收与性能口径以[总蓝图 §4–5](../architecture/master-blueprint.md)为准。
- **`3131a75` 复审余项**：三项 P0 已补入私有预览响应头、S1 挂载撤权提交前的进程清理、Forge 独立页一键批准。四项 P1 已对齐整数秩 DDL、6,616 活跃数差逐键对账、两类执行租约与 S2 私有盲评实例。以上为设计契约修订，运行验收随相应里程碑执行。
- **实现交接**：现有 Forge 仍走本地终端人工批准并拒绝共享 MCP 批准。v0.2 须实施并验收 Authelia 后 Forge 独立审批页、完整保护清单和逐步授权边界；信封版本分支、旧账本迁移、三项构建 CI 同属施工项。U06、生产网络边界核销、Windows 试点、MemOS 切流及退役各有独立门禁。
- **开发入口**：`/home/ayin/Current_Works/AyinOS`（`main` 分支，tag `v0.2.0`）
- **生产部署**：`systemd --user` `ayinosd.service`（`active`，`Delegate=yes` + `DelegateSubgroup=daemon`，`/home/ayin/.local/bin/ayinosd` 21 MB 静态含嵌入 SPA，`/srv/data/ayinos` 四分库 WAL + 飞书长连接 `cli_ab92bf7b06b85ce3`，带飞书长连接实测 `VmRSS` **21.9 MiB**；已登记 `/srv/ops/inventory/services/deployment--ayinosd.json`，未改动现役 Hermes/Paseo/MemOS）

---

## v0.2.1 实时聊天与 Cockpit 会话

开发树已接通 DeepSeek 官方 SSE。生产部署记录仍对应 v0.2.0。测试使用临时实例、回环模型和飞书服务，真实租户、模型凭据与 Cloudflare 隧道的联合验收待部署时执行。

- 飞书同话题和 Cockpit 同事项共享 Axis 清关路径。新建 Web 实时聊天默认使用 `T0_TRUSTED_API`，续聊继承事项等级；显式本地模型和带门步骤保留原派发语义。飞书沿用群绑定的等级。历史取当前事项、空间与步骤引用范围内最近十二条可读摘要。通过 `@pm`、`@architect`、`@teacher`、`@secretary` 或对应中文名选择人格。
- Sentinel 将首部等待限制为 30 秒，聊天请求总期限为 90 秒。成功回合的提示与回复各以最多 800 字写入黑板，与释放 lease、提交步骤终态处于同一事务。Lens 单独记录耗时、首轮成功标记和 token 数；缺少上游计量时按字符估算。在途进程丢失后由新实例结算失败，卡片按外部回执及已清关摘要恢复。
- 受信入口只在生产回环 8780 的 `GET /` 签发会话。四视图投影、按对象的流票据和现行 IAM 授权继续在交付时核对。配置及生产信任前提见 [Cockpit 接入说明](../../apps/cockpit/README.md#v021-实时聊天与生产入口)。

验证使用 `GOPROXY=off`。九模块 vet 与 race、三个 Tier 1 独立模块 race、嵌入 SPA race、无 CGO 静态构建、Cockpit TypeScript 检查与 Vite 构建均通过。仓库门禁在普通和优化模式下各通过八项，Forge 使用升级前备份的临时副本跑全 27 项。飞书测试覆盖中途撤权、截断、回执重放与反馈绑定，浏览器协议测试覆盖真实 WS 握手、增量及终态。独立代码复核通过。

## Sprint 4 真机常驻部署与 RFC-0005 §6.2 7 项 DoD 终验台账

1. **DoD #1（真进程开机常驻、纯 Go SQLite、RSS 与断电恢复）**：**PASS**。`CGO_ENABLED=0 -tags cockpit_embed` 静态编译 `ayinosd`（21 MB）与 `ayinos`（15 MB），部署为 `systemd --user` `ayinosd.service`（`active`、`Linger=yes`）。空载实测 `VmRSS` **16.2 MiB**、带飞书长连接常驻实测 **21.9 MiB**（远低于 `<= 80 MiB` 目标与 `< 150 MiB` 上限）；`axis.db` / `strata-user.db` / `strata-system.db` / `lens.db` 物理四分库均为 `journal_mode=wal`、`integrity_check=ok`；实测 `SIGKILL` 强杀 3 秒内自愈、自动清理残留 `cockpit.sock`/`mcp.sock`、UDS CLI 正常返回 4 位 Envoy。
2. **DoD #2（五层底座与真内核 OS 沙箱）**：**PASS**。Sentinel、MCP Gateway、Bubblewrap `--unshare-net` 与免 root `systemd --user` 委托 cgroup v2（`CLONE_INTO_CGROUP` + `cgroup.freeze` + `cgroup.kill` + `populated 0` + 目录回收）真机实测通过。
3. **DoD #3（双轨入口、4 Envoy、双向接管与防污点热切）**：**PASS**（Sprint 2 独立 Astra `GO`，离线实跑 `codex`/`dsh` 进真实 bwrap 走 step proxy + `attach`/`adopt`/`handoff` 回归全绿）。
4. **DoD #4（飞书真机闭环）**：**PASS**。独立新建 `AyinOS` 飞书应用（`cli_ab92bf7b06b85ce3`，`/srv/data/ayinos/secrets/feishu-test.env` `0600`）真机实测官方 WebSocket 长连接收到 `im.message.receive_v1`、`Typing` → CardKit 2.0 两阶段流式卡片（`PATCH /settings` + `PUT` 终态卡片，`card_id=7716926630308400154`）→ `DONE` 表情零报错全通，现已常驻挂入 `ayinosd.service`。
5. **DoD #5（嵌入式 Thin SPA 与隔离 `/preview/` 反代）**：**PASS**。`:8780` 实服嵌入 React 19 SPA，`:8781` 未知源 fail-closed `404`，真 Chromium 端到端通过 4 视图、L2 审批、2/3-up 隔离预览与 WS `1008`/SSE 撤权即断。
6. **DoD #6（Ring-2 闭环自进化试点与日报）**：**PASS**。不可变 `EvolutionContract`、真实 `CanaryRatio` 灰度、Lens `BEGIN IMMEDIATE` 跨连接快照锁、0-LLM 护栏早回滚 + 14 天冷却、晋升改路、6 区块 Markdown 审计日志与按空间隔离日报全绿。
7. **DoD #7（全仓回归与独立红队）**：**PASS**。9/9 Go 模块 vet + `-race`、3/3 Tier 1 `GOWORK=off -race`、`check_repo.py` 双模式 8/8、Forge 27/27 全绿，Sprint 1–3 独立只读 Astra 审计均获无条件 `GO`。

## Sprint 4 S1 cgroup v2

`ayinosd --cgroup-root` 可指定租约根。缺省时读取 `/proc/self/cgroup`，仅在统一层级的 `daemon` 子组、父组属主为当前有效 UID 且挂载为 cgroup v2 时选用同级 `leases`。其他环境沿用 `/sys/fs/cgroup/ayinos`。S1 首次在委托父组下以 0700 创建缺失的 `leases`。Axis 在预留事务写入完整路径，启动恢复及撤权按同一根复核。同次开机仍有旧根租约时，恢复报错并保留账本供对账。

在 `ayin-server` 的临时用户单元中，真实 Bubblewrap 进入独立网络命名空间，启动器经 `CLONE_INTO_CGROUP` 出现在目标 `cgroup.procs`。冻结与清除后实读 `populated 0`，随后成功删除租约目录。九模块 vet/race、嵌入 SPA 的 race、无 CGO 静态构建、仓库双模式各八项与 Forge 27 项测试均通过。用户单元模板通过 `systemd-analyze --user verify` 验证，生产部署仍为空。[真实内核测试](../../packages/vessel/sandbox_cgroup_test.go) · [用户单元模板](../../ops/systemd/ayinosd.service)

## Sprint 3 第四轮飞书恢复验收

`c4c494f` 旧卡升级回归已验证：首次获取租户令牌返回 503 后，第二次恢复只创建一张替代卡并挂到原话题，点击 L2 批准后 Axis 写入与审批摘要匹配的回执。连续三次令牌失败会耗尽持久预算，CardKit 创建次数为零。创建请求结果不明时，旧行保留 `legacy_create` 并进入 `abandoned`，停止自动重发。实租户验收仍待进行。[端到端回归](../../cmd/ayinosd/sprint3_e2e_test.go)

九个 Go 模块的 vet 与 race、嵌入 Cockpit 的 race 及普通和优化模式下的仓库检查均通过。Forge 27 项均通过，迁移用例使用升级前备份的临时副本。

## v0.2 Sprint 3 Hardening Pass 2

- **灰度裁决**以 Axis 匹配的步骤终态及策略事件为晋级依据。Lens 在独立 SQLite 连接上持有 `BEGIN IMMEDIATE` 至 Cockpit 提交终态。Axis 查询在加锁前完成，审计投影在解锁后执行。代理字段 `security_or_redaction_failure` 可独立触发持久路由熔断。[回归](../../cmd/ayinosd/sprint3_e2e_test.go)
- **L2 审批**登记须携带原步骤和 writer epoch。跨空间决定仅写 Axis 的 `l2_approvals`。旧版混合来源黑板回执保留引用并清空可见摘要。Demo 新事项默认使用 T2，显式等级覆盖默认值，输入与人工覆盖继续参与清关。[审批及迁移回归](../../packages/axis/gate_approval_test.go)
- **飞书**永久拒绝的任务进入 `failed` 并释放排队容量。桥启动时按租户、应用和群恢复 CardKit 绑定，核对不确定的 IM 回执和最终写入，按现行权限投递。旧版绑定缺少实体 ID 和发送序号，仅保留原回调与反馈能力。Forge 已将 WS 客户端、WebSocket 帧和 Pbbp2 编解码纳入 Ring-0。[恢复与配额约束](../../adapters/feishu/README.md)
- 九个 Go 模块通过 vet 和真实 Bubblewrap 环境中的 race 测试。Axis、Strata、Lens 的独立模块 race、嵌入 SPA 的 race 与无 CGO 静态构建通过。仓库检查在普通与优化 Python 模式均为 8/8，Forge 为 27/27，升级回归使用本地升级前备份的临时副本。
- 本轮覆盖 Astra Round-2 列出的九项 P1。飞书实租户验收及同报告的 P2-7 旧版 GET 来源检查仍待处理。

## v0.2 Sprint 3 Hardening

- Axis 为 Ring-2 契约盖冻结时间戳，按 `canary_ratio` 为同空间的自动路由 Run 分组，在派发事务中记录每个步骤的组别与实际模型。裁决按原始 Lens 回执的写入顺序重放累计观测；即使后续成功拉低了平均失败率，先前的越线仍会触发回滚。回滚恢复前序策略，写入 14 天冷却教训及六段审计。缺少计量的步骤不能支持晋级。[崩溃恢复回归](../../cmd/ayinosd/rsi_canary_test.go)
- 基线、显式模型、Envoy 默认模型和 Bandit 在提交步骤前共同检查输入清关与 Lens 熔断期限。每桶最多 10 个启用模型，选择、观测窗及熔断采用同一领域时钟。[路由与重启回归](../../cmd/ayinosd/routing_test.go)
- 飞书消息、审批与反应在去重事务内登记持久任务。ACK 后重启可恢复；未知 IM 写入保留待对账。L2 审批将原始摘要绑定到 Axis 等待门修订和 writer epoch。应用决策、推进策略及写入黑板回执共用一个事务。旧版缺少门绑定的待审批须重新登记。[飞书适配器](../../adapters/feishu/README.md) · [审批原子性回归](../../packages/axis/gate_approval_test.go)
- Forge 对交付的 Web 包及审批源文件、飞书收件及投递、Lens 遥测及审计执行逐路径人工审批门禁。此处验收使用隔离实例、真实 Bubblewrap 和回环飞书服务。生产接入仍需提供模型计量回执与真实租户验证。[Forge 回归](../../ops/ayin-forge/tests/test_forge.py)

九个 Go 模块通过 vet 与真实 Bubblewrap 环境下的 race 套件。Axis、Strata、Lens 的独立模块 race、嵌入 SPA 的 race 与无 CGO 静态构建通过。普通与优化 Python 模式各通过 8 项仓库检查，Forge 27 项均通过，迁移用例使用本地升级前备份的临时副本。

## v0.2 Sprint 3C Integration

- 浏览器可直接在回环 Cockpit 读取事项树、黑板、L2 审批、进化日报、预览、Lens、节点、运行轨迹和 Strata 来源。WS 与 SSE 在每帧刷新前检查会话、当前输入空间和授权代次，空闲连接每 100 ms 复核。撤权时 WS 以 1008 关闭。普通页面 GET 可省略 Origin。生产会话签发及独立 HTTPS 预览域仍需宿主装配。[接口与构建](../../packages/web/README.md)
- 飞书长连接按租户、App、群、空间与 thread 绑定事项。显式主人身份可使用已登记的 owner 授权，其他发件人需独立 SpaceACL。回环 WS 和 OpenAPI 实验验证 500 ms 内 ACK、CardKit 分段更新、绑定实际卡片的 L2 决策及负反馈入 Lens。真实租户接入待部署验证。[守护进程装配](../../cmd/ayinosd/feishu_bridge.go)
- Ring-2 试点使用真实策略路由、冻结契约及模型样本。策略指针和可重放收据在 cockpit.db 同事务提交，按序投影至 Axis 黑板、Lens 和六段 Markdown。晋级后手动回滚保留两份审计，同一假设连续回滚会延长冷却期。Ring-0 候选仅公开已清关摘要与 HTTPS Forge 链接。[控制器](../../cmd/ayinosd/rsi.go)
- 本轮验证覆盖九模块 vet/race、真实 Bubblewrap、三个叶模块独立 race、嵌入构建、Chromium 读取实时审批、三种静态二进制、仓库双模式检查及 Forge 全套测试。测试进程及数据库位于隔离目录。资产视图当前仅报告本机 daemon。[端到端用例](../../cmd/ayinosd/sprint3_e2e_test.go)

## v0.2 Sprint 2C Assembly

- **`4d4dad9` 复审余项**。P0-3 的宿主登记表必须显式保存规范绝对路径 `git_dir`；工作树在停机期间改指其他元数据目录时，重启校验拒绝加载。P1-1 的失败结算覆盖激活前的 `reserved` 租约，步骤失败、租约释放和策略事件在同一事务中提交。[重启回归](../../cmd/ayinosd/sprint2_e2e_test.go) · [激活前结算回归](../../packages/axis/orchestration_test.go)

- **`30c853d` 复审三项修正**。P0-3 在启动登记时解析工作树与 Git 元数据目录，adopt 和交接复查均用通过比对的目录 FD 读取。P0-5 保留已准入租约的建组前标记，控制器建组成功后才提交准备状态并允许启动。恢复时只有建组前标记与目录缺失同时成立才直接释放，旧账本缺少标记时继续要求物理清空。P1-1 在运行器退出后用独立的 5 秒期限结算失败，策略事件、步骤结果和租约释放仍在同一事务中提交。[重启回归](../../cmd/ayinosd/main_test.go) · [接纳与 idle 超时回归](../../cmd/ayinosd/sprint2_e2e_test.go)

- **`ceb437b` 复审修正**。活动 S1 的 attach 与 handoff 共享停机和清单复核，确认退出后在事务中创建人工租约。两个 writer 切换入口均拒绝未知或已派发待回执动作。新 S1 租约从预留到挂载准入有持久化阶段，旧记录按可能已启动处理。清单核验绑定 HEAD、Git index 的 blob/模式/阶段及脏文件 SHA-256。
- adopt 在扫描前按服务端登记的仓库根、来源空间读权与最低秩准入，在落库事务中复核。黑板和交接包持交付围栏直到刷新响应。DAG 首次派发和重试均检查当前污点。eval 可显式装配离线 S1 可执行文件，通过真实 Bubblewrap 结算策略步骤。飞书 Ring-0 逐帧应用只读投影，项目群只接受 user 发送者，Envoy 目录返回因秩超限而跳过的技能。[装配接口](../../packages/web/README.md#sprint-2c-编排与接管)

- 基线 `9b5e9f5`。守护进程在打开实例存储和监听器前加载四位 Envoy 的人格、独立 IAM 投影和 Skill，核验字段、ID、依赖及工具范围。Forge 对 `registry/iam/envoys.yaml` 和装载、授权代码执行候选审批。[注册表](../../registry/envoys/README.md)
- 浏览器经 `127.0.0.1:8780` 的同源约束、人工会话和操作权限进入编排接口。CLI/IDE 通过 `<data-dir>/run/cockpit.sock` 的 0600 权限和 Linux 对端 UID 取得本机主人身份。新实例初始化 `owner:personal` 的主人读写授权，既有空间及撤权记录保留。黑板交付同时核对空间读取权限和出境上限。[接口和 CLI 示例](../../packages/web/README.md#sprint-2c-编排与接管)
- `single_agent`、`supervisor_dag` 提交真实 Axis 检查点与子 Run。人工接管以 writer epoch 做 CAS，未对账动作阻断切换。接纳脏树记录 HEAD、文件摘要与删除路径；本地人工检查点交接封停旧步骤、复查库存、更新写租约。级联取消一并撤销后代能力并结算受影响的 S1 租约。端到端验收覆盖本地人工交接，模型供应商与真实 Codex/DSH 冷启动不在本次验收范围。[装配验收](../../cmd/ayinosd/sprint2_e2e_test.go)
- 离线验收包含九模块 vet 与 race、强制 Bubblewrap、三个独立叶模块 race、两个无 CGO 二进制及两种 Python 模式各 8 项仓库检查。Forge 27 项中 26 项通过，现役库副本夹具缺失的 1 项跳过。构建产物已清理，Go 缓存复用 `/tmp/ayinos-go-cache`。改动保留在工作树供审查，生产部署仍为 `null`。

## v0.2 Sprint 1C Assembly

- 装配基线 `51394a8`，本轮三项余项修复基于 `6da029c`，保留未提交工作树。启动时 Axis 先验证 profile 与数据目录，再打开内核、`strata-user.db`、`strata-system.db` 和 `lens.db`。private-bench 使用内存 Axis 和 Lens，以 `--snapshot-dir` 指向冻结、已 checkpoint 的 `strata-user.db` 和 `strata-system.db`，仅持有只读检索句柄。MCP 保留实例目录下的 socket。demo 仅接受 `cassette` 合成回放供应商。可用 `--cassette <JSON 文件>` 提供从请求正文到响应字符串的映射，`POST http://cassette/replay` 在本地精确匹配，缺夹具或未命中返回错误。CLI 提供 `version`、`profile-check`、`health`。[装配入口](../../cmd/ayinosd/main.go)
- `<data-dir>/run/mcp.sock` 提供 `strata.search`。Sentinel 限定目的地，Axis 在结果发送前复核全局 grant epoch，Strata 在限量前及实际交付前复核命中版本。MCP 写响应使用独立围栏与 100 ms 写期限。交付命中前提交 Run 输入来源和最高秩。S1 按挂载空间、尝试租约和 epoch 准入。S1 启动要求有可写的 `/sys/fs/cgroup/ayinos` 委派子树，真实 worker 直接在租约 cgroup 内创建。启动在监听前扫描同一 boot 遗留的 subprocess 租约。撤权封闭准入、重新扫描并核对 `cgroup.events` 的 `populated 0` 并关闭 UDS。Run 从 rank 0 升至 1、2 或 3，均在交付前关闭通用出口并等待活动流退出。[端到端验证](../../cmd/ayinosd/main_test.go)
- 回环 `8780` 提供对象绑定的 30 秒单次 WS 握手，`8781` 按独立 preview_id、会话与签发时的 Run 秩转发到独立 Unix socket。私有响应采用纯文本和限定源的 CSP。SPA、事件流生产者、交互式 PTY、SSO 会话签发及预览 Worker 调度仍待接入。[接口与构建开关](../../packages/web/README.md)
- Forge 对授权执行点绑定候选 SHA、目标基线及 tidy 后最终树审批。本地 GPU 固定使用 `http://127.0.0.1:8086`。PTY 写入逐帧复核写租约、writer_epoch、会话及授权代次，交付期间阻止交接与撤权。读票输入、交接与撤权后的输入均以 1008 关闭。人工 CLI 必须显式提交 `--sha`、`--base-sha`、`--tree-sha`，Forge 在同一数据库更新内比对并保存完整三元组。纯 Go 双二进制、九模块 vet 与 race、三个叶模块独立 race、CLI 健康与两种信号退出均已验证。检测到 `/usr/bin/bwrap` 时，Go 门禁默认强制实跑；受限开发环境可显式传 `--allow-skip-bwrap`。本机实跑 Bubblewrap，因无委派子树，撤权回归由注入的控制器模拟内核事件并覆盖先失败后确认。Forge 27 项中 26 项通过，现役库副本用例因缺外部夹具跳过。

## v0.2 Sprint 1A Foundation

- 八个 Go 模块统一使用 `modernc.org/sqlite v1.52.0`，由根目录 [go.work](../../go.work) 装配。Axis、Strata、Lens 保持独立模块构建。Axis 启动时验证 WAL、FULL 同步、外键和 5 秒忙等待配置，并在 WAL 切换遇到 `SQLITE_BUSY` 时重试。
- [Ring-0 出境策略](../../registry/providers/egress-policy.yaml) 已登记 4 档清关与 5 个供应商，未知目的地默认拒绝。Forge 已对策略文件、`packages/axis` 和 `ring0/ayin-link` 启用候选审批门禁。运行时 Sentinel 加载与逐次派发校验待后续交付。
- [仓库检查](../../ops/scripts/check_repo.py) 已覆盖旧 SQLite 驱动、Go 模块导入边界与 Ring-0 守卫。
- 离线验收通过。八个 Go 模块通过 `go mod tidy`、vet、`-race` 和 `CGO_ENABLED=0` 构建与测试，三个叶模块通过 `GOWORK=off` 构建与测试。仓库检查在普通与 `python3 -O` 模式下各通过 8 项。Forge 共 23 项，22 项通过，现役数据库迁移用例因缺少 `/tmp/ayinos-forge-live-copy.db` 跳过。

## v0.1 终局收口：Forge v0.4 升级、M6 审计整改与复审闭环（2026-12-07 21:01:00 +08:00）

- **首轮独立红队审计（[astra-v0.1-code-and-forge-review.md](../audits/astra-v0.1-code-and-forge-review.md)）**：识别业务侧 1×P0、6×P1、4×P2 与 `ayin-forge` 侧 4×F0、6×F1、2×F2（包括原 M5-1 发现的先提交后脱敏与受保护路径门禁缺口）。
- **`ayin-forge` v0.4 升级（`bf6dd4a` / `abf2fe8` / `68ea2cc` / `f77ca91`）**：引入一等 `stages`、`intent_scopes`、显式 `GATE_REGISTRY` 与 `gate_receipts`、`pending_integrations` 隔离 squash 集成（原子 `git update-ref` CAS + 脱敏先行）、受保护路径人工审批、双轨 `subtask`/`repair` 关系与 3 列蛇形折叠 + 动态拓扑泳道 UI（Plan A）。
- **Stage `M6`（`M6-A/B/C/D`，`f0464f2`..`2fb71a9`）**：通过 `ayin-forge` v0.4（默认 `gpt-6.2-sol`，升格 `gpt-6.2-astra`）一次跑通全部 4 个整改包（0 次重试），其中 `M6-D` 现场实测受保护脚本触发 `awaiting_approval` 并由用户人工放行。
- **第二轮独立复审（[astra-v0.1-reaudit-verdict.md](../audits/astra-v0.1-reaudit-verdict.md)）与收尾闭环**：初审 23 项 0 未解决，给出 `CONDITIONAL-GO`；本次收尾提交已彻底关闭最后 3 项卡点 + 3 项 P1 遗留：
  1. **业务垂直入口（[offline_test.go](../../packages/web/offline_test.go)）**：全面切换至 `StartGatedRun` / `PassRunGate` / `DispatchWithResult`，并增加缺门禁被拒、非人类验收被拒、L2 未批 `NotClaimed` 与批准后回执落盘的正反断言；
  2. **候选 ref 净树切断历史与提交消息脱敏（[autopilot.py](../../ops/ayin-forge/autopilot.py)）**：`_candidate()` 始终基于受信任 `base` 直接 `commit-tree` 生成纯净单提交树，复用已冻候选时强制复验单父链与提交消息脱敏，且所有 `_commit_tree` 写入均经敏感文本检查；
  3. **带外交互终端人工显式全长 SHA 审批边界（[store.py](../../ops/ayin-forge/store.py)、[server.py](../../ops/ayin-forge/server.py)、[cli.py](../../ops/ayin-forge/cli.py)、[main.tsx](../../ops/ayin-forge/ui/src/main.tsx)）**：共享 MCP 传输上的 `forge_approve_candidate` 与 `forge_ui_approve_candidate` 均硬禁受保护路径审批；仅允许本地交互终端（TTY）运行 `cli.py approve-candidate <id> --sha <候选SHA> --base-sha <基线SHA> --tree-sha <最终树SHA>`，并由 `pwd.getpwuid(os.getuid())` 服务端推导审批人身份落库留痕（看板抽屉提供一键复制命令）；
  4. **3 项 P1 加固**：[recovery_test.go](../../tests/resilience/recovery_test.go) 以 `unix.Flock` 串行化 `published.json` 单调撤销水位检查与 `Renameat2` 原子切流并附 `-race` 并发竞争回归；[planner.py](../../ops/ayin-forge/planner.py) 禁止 patch 覆盖调用方 `expected_graph_revision`；[test_forge.py](../../ops/ayin-forge/tests/test_forge.py) 补齐自包含旧库迁移与下游解锁单测（共 22 项单测）。
- **次日启动提醒**：在 Antigravity 插件管理中开关重载一次 `ayin-forge` 以使常驻 MCP 进程加载最新后端审批门禁与 schema 字段。

---

## M5-1 独立代码与安全终审（初审 RUN-92906db4，复验 RUN-3af694b9）

复核范围为施工前冻结点 `d77ac82` 至 `72b86d3`（95 个变更文件），涵盖 Forge、资产归拢、四组契约、业务实现、安全和恢复测试。以下结论限于隔离检查点。交付入口为[飞书测试租户配置](../guide/feishu-setup-guide.md)和[三张独立维护确认单](../guide/wave0-confirmations.md)。

| 检查面 | 复核结论与证据 |
| --- | --- |
| Forge 提交顺序 | **发现，生产发布前须修复**。[自动集成](../../ops/ayin-forge/autopilot.py)在检查脱敏前已暂存并提交脏树。拒绝合入仍会留下本地提交，违背提交前脱敏要求。维护者应在首次提交及依赖同步提交前检查暂存内容，回归验证拒绝时 HEAD 不变。 |
| 契约与账本 | [契约门禁](../../ops/scripts/check_repo.py)核验四个 schema 与 Go/Python 样例；[行为基线](../../packages/axis/baseline_test.go)与[离线业务测试](../../packages/web/offline_test.go)覆盖记账、动作回执、独立人工身份验收。 |
| 数据披露与身份 | [安全回归](../../packages/web/security_test.go)覆盖分空间检索和输出过滤。入站应用、租户和群绑定依赖可信传输；现有收件函数处理离线输入，测试身份由夹具注入。真实传输认证、真人身份和发送回执待联调。 |
| 故障恢复 | [M4-2 演练](../../tests/resilience/README.md)覆盖进程强杀、数据库页上限和合成副本空目录恢复。物理断电、独立介质恢复与宿主机全盘耗尽仍待验证。 |
| 工作树复验 | 初审脱敏命中 [security_test.go](../../packages/web/security_test.go) 第 26 行。追溯至 M4-1 提交 `2affeab`，该字面量仅用作临时归档中的合成私密文本。复验改用可读测试标记，保留披露与错误回显断言。仓库根运行 `python3 ops/scripts/check_repo.py`，schema、conformance、redaction、links、docs 五项通过，退出码 0。`GOPROXY=off python3 ops/scripts/run_go_tests.py` 七模块 vet 与 race 门禁通过。`python3 -m unittest discover -s ops/ayin-forge/tests -v` 十项通过。Forge UI 在临时副本用锁文件离线安装（跳过安装脚本），typecheck 和 build 通过。 |
| 双视图 | 人工对照指南首页、配置回执、三单与本交接：离线通过，真实租户待联调，三单待签。自动 docs 项仅检查索引及必备文档；links 项检查相对文件目标。 |

以下两条施工交接保留为当时失败记录，当前模块状态以上述基线及复跑为准。

## 施工交接（2026-12-07 17:39:03 +08:00）

- M3-2-2 未完成，父意图尚不可验收：基线 `63b21df` 的原命令 `cd packages/strata && go vet ./... && go test -race ./...` 在 vet 阶段因 SQLite 的传递依赖缺少校验和失败；`packages/lens` 独立 vet 同样因缺少 `go.sum` 失败。默认 Go 启动器受沙箱限制，改用 `/snap/go/current/bin/go` 和 `/tmp` 构建缓存后复现依赖问题。
- 离线 `go mod tidy` 无法取得缓存中缺失的依赖，网络访问也被沙箱阻断；未改版本或伪造校验和。现有合成测试源码覆盖回执、纠错与版本检索及 lens 重开，但本次未能执行，不能作为通过证据。需在具备依赖获取能力的隔离环境补全两模块依赖并重跑原命令及 lens 验证，再复核业务验收。

## 施工交接（2026-12-07 17:36:28 +08:00）

- M3-1-1 未完成：从 `eaf04c3` 恢复 axis 原型，接入两个并发基线向量；完整门禁中其余 28 条因适配器及任务、验收、闸门、恢复能力缺失而明确失败。现有账本按动作结算预留，不能代替基线的 run 预算语义。尚未修复这些业务缺口，不得合入并宣称 M3-1 验收通过。
- 验证：使用已有 Go 模块缓存与可写构建缓存运行原 `cd packages/axis && go vet ./... && go test -race ./...`；vet 通过，race 测试中两个并发向量通过，28 条未实现失败。

## 1. 已完成里程碑

- [x] **M2-2 已于 `5bd302d` 合入**：在 `tests/conformance/` 增加四组结构样例与 Go/Python 合成行为分类，在 `ops/scripts/check_repo.py` 增加一键门禁；本次复验结果见上表。

- [x] **M0.1 概念架构基线（V2.1）**：完成五平面分层、双形态节点、可维护操作面与工蜂解耦、民主集中制代表大会、时间流引擎、上游注册表与 Feature Card 概念设计。
- [x] **M0.2 Ring-0 边界审视**：确立 `AyinLink` 作为零向上依赖底座的定位及四个待预留接口边界。
- [x] **M0.3 2026 社区与商业竞品调研**：完成六大赛道全景扫描与四条直接架构反哺。
- [x] **M0.4 真实环境盘点与现实校准**：完成 `ayin-server` 硬件/内存/显存水位、设备网与现役服务资产初盘。
- [x] **M0.5 正式立项与唯一工作区落盘**：建立 `/home/ayin/Current_Works/AyinOS` 独立 Git 仓、`AGENTS.md`、初始 ADR（`0001`、`0002`）与 `/srv/ops` 登记。
- [x] **M0.6 首轮战略拍板（OD-01 / OD-03 / OD-04）**：固化 [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md) 与 [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)。
- [x] **M0.7 Phase 0.5 三项只读实证审计全部完成并归档**：
  - [Audit-1：Hermes 与存量控制面解耦审计](../audits/audit-1-hermes-and-control-planes.md)
  - [Audit-2：记忆底座迁移成本、多模态兼容性与可观测性审计](../audits/audit-2-memory-multimodal-and-observability.md)
  - [Audit-3：全域个人资产盘点与 Personal Asset Graph 提案](../audits/audit-3-asset-inventory-and-graph.md)
- [x] **M0.8 V3 架构与工程基线收敛 + 全仓“项目之宪”一致性清理**：完成 V3 三图总纲、施工域与统一 `ayin-forge` 编排设计、远期战略边界落盘、2026 前沿记忆/可观测调研、[飞书开放平台深度调研](../architecture/feishu-platform-capabilities-2026.md)，并完成全仓 30 份文档 0 死链 0 口径漂移统一清理。
- [x] **M0.9 用户 ELI5 核心拍板 + GPTAstra 三轮对抗式红队复审全部完成并吸收冻结**：
  - 首轮总审：[astra-design-review-v0.1.md](../audits/astra-design-review-v0.1.md)（7 P0 / 8 P1 / 排期修正）；
  - 物理密钥 × 现役 `authelia 4.39.28-touch3`（~23 MiB）三档心流鉴权校准：[astra-hwkey-flow-review-v0.1.md](../audits/astra-hwkey-flow-review-v0.1.md)；
  - 面向 10–30 年超大规模个人数据的记忆存储研讨：[astra-hyperscale-memory-review-v0.1.md](../audits/astra-hyperscale-memory-review-v0.1.md)（裁决 `D 起步 → A 演进` + M2 冻结 8 条不可逆不变量）；
  - 用户拍板 `v0.1` 方案 B，全部修补已写入 `ADR-0005/0006/0007`、`checkpoint-v0.1-plan.md`、`overview.md`、`consolidation-map.md` 与 `docs/guide/README.md`，顺手清零 3 处旧文档漂移。
- [x] **M1.0（`v0.1 / M0`）极简 ARTEX 施工插件 `ayin-forge` 落地与 AGY 插件激活**：在 [ops/ayin-forge/](../../ops/ayin-forge/README.md) 完成 SQLite WAL + FTS5 双图账本、隔离 Worktree `codex`/`dsh` 派发器、FastMCP 服务端与基于 `@modelcontextprotocol/ext-apps` 打包的单文件双图侧边栏 UI（`board.html` 525 KiB），打包安装至 `~/.gemini/config/plugins/ayin-forge/` 并通过 Antigravity `GetAllPlugins` 与 stdio MCP 端到端冒烟验收；同步确立“先建业务闭环、最后在独立上下文统一安全对抗加固（`M4`）”的防上下文污染原则。
- [x] **M1.1（`v0.1 / M1`）并行双工蜂实战验收完成（`M1-1` `dsh` + `M1-2` `codex`）**：
  - [m1-consolidation-ledger.md](../architecture/m1-consolidation-ledger.md)（`ffd23e8`）：清点 18 项组件、16 组孤儿/副本漂移、`~/.hermes/scripts/` 104 文件与 8 子目录、P0-6 唯一权威写者表、媒体缺口（`380,728` 引用 vs 1 服务器对象）与 48 GiB 控制盘硬预留，发现并登记 Restic 保留策略脚本与 runbook 漂移；
  - [control-core-v0.1-baseline.json](../../tests/baselines/control-core-v0.1-baseline.json) 与 [tests/baselines/README.md](../../tests/baselines/README.md)（`e70a9d6`）：从 `ayin-control-core`（HEAD `7c7b547`）只读提取 30 条 7 大类语言无关可重放核心行为基线向量。
- [x] **M1.2（`v0.1 / M2–M5`）首版垂直核心闭环与容灾演练交付（15/15 意图验收合入）**：完成 4 组跨域契约与 `check_repo.py`、Go 8 模块（`packages/{axis,strata,lens,vessel,web}` + `adapters/feishu` + `tests/{conformance,resilience}`）、离线飞书闭环、安全越权回归、真实 `SIGKILL`/满页/恢复演练与人类交付包（[feishu-setup-guide.md](../guide/feishu-setup-guide.md)、[wave0-confirmations.md](../guide/wave0-confirmations.md)）。
- [x] **M1.3（`Forge v0.4` + `v0.1 / M6` + 复审收尾闭环）**：按 GPT-6.2-Astra 首轮红队审计将 `ayin-forge` 升级至 v0.4（一等 Stage/Scope、隔离 squash + CAS 集成、受保护路径人工审批、`gate_receipts`、Plan A 蛇形拓扑 UI），通过 `M6-A/B/C/D` 全量整改（4/4 一次通过），并关闭复审 3 项卡点与 3 项 P1 遗留。

---

## 2. 核心架构决策台账

| 编号 | 决策主题 | 当前结论 / 审计建议 | 状态 / 落盘 |
|---|---|---|---|
| **OD-01** | 现役四套控制面收口与单入口路线 | 复用可用部件，大刀阔斧定制二开/自研 AyinOS 统一控制面与单入口；Audit-1 已完成 Hermes 解耦盘点与复用模块清单。 | `已拍板` → [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md)（待补交互模型与微内核语言栈拍板） |
| **OD-02** | 记忆层（`MemOS` vs 新底座）与 `Langfuse` / `ayin-lens` 取舍 | **已冻结（含超大规模演进）**：采纳 **Option C 绞杀 + `D 起步 → A 演进`**（分库 SQLite WAL + CAS 对象仓起步，零新增常驻 DB；历史按范围封存 Parquet + DuckDB 读；Qdrant 首选热窗向量，LanceDB/PG 留演进位；M2 冻结 8 条不可逆不变量；50 题私有黄金集考赢 + 越权/复活/纠错失效一票否决）；核销备份依赖后退役未投产 Langfuse，独立分库极轻 `ayin-lens`。 | `已冻结` → [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md) |
| **OD-03** | 本地模型与 16 GB VRAM 策略 | **已核销现状**：当前无任何长期服务依赖本地 LLM，`Qwen4-35B-A3B` 仅为 12-07 上午临时实验品；未来本地推理/多模态统一走**按需拉起 + 显存独占租约**（过期须确认旧进程退出且显存回落）。 | `已冻结` → [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) |
| **OD-04** | V1 节点拓扑与 Personal Asset Graph | **已冻结**：个人 5 节点核心与非个人/代维资产边界核销，三源分治零双写，确立**登记 ≠ 授权**（取登记能力 ∩ 实时健康 ∩ 任务授权交集），并纳入现役 `authelia 4.39.28-touch3`（~23 MiB）。 | `已冻结` → [ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md) |
| **OD-05** | 微内核栈、轻量个人鉴权、飞书与 L2 混合治理 | **已冻结**：Go 权威写者 + SQLite 物理分 4 库（`axis/strata/lens/forge`）+ Python/DuckDB 按需计算 + TS 前端；**V1 个人模式轻量鉴权**（复用现役 Authelia 物理密钥登录 + 手机飞书正常审批验收 + 统一现有成熟多级自动审批，受保护候选经 Forge 独立页一键批准；Astra 重型逐项签章退为远期多服务对象可选插件）；飞书混合多身份 + 持久月配额账本；L2 演进分诊台 + 重大变更红队对抗复审；双视图文档拓扑。 | `已冻结` → [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) |

---

## 3. 审计暴露的高优现实隐患（仅记录，未经授权绝不擅动）

1. **P0 安全与隐私隐患（Audit-2）**：
   - `memreranker-proxy` 监听 `0.0.0.0:8001` 并将 MemOS 检索查询与候选文档外发至第三方云端 `memos.memtensor.cn`；
   - `~/.hermes/mcp-servers/memos-mcp/server.py`（供 Claude Code 使用）存在硬编码明文 Neo4j 凭据直连 `:7474`；
   - `hermes-dashboard` 以 `0.0.0.0:9119 --insecure` 裸奔且重复拉起 5 个 stdio MCP。
2. **P0 稳定性与误杀隐患（Audit-1）**：
   - `basalt`（22.76 GiB）落在 `hermes-gateway.service` cgroup 内，`KillMode=mixed` 会导致重启网关时 `SIGKILL` 杀掉本地模型；
   - `hermes-gateway.service.d/cleanup.conf` 会在停服时全局 `pkill node.*_npx`，误杀 `acp-bridge`；
   - 36 个 systemd 单元依赖 `~/.hermes/hermes-agent/venv` 或 `~/.hermes/scripts/`，迁移前严禁删动 `~/.hermes`。
3. **P1 内存与磁盘减熵空间（Audit-1 / 2 / 3 合计）**：
   - 经授权按 Wave 0 清理僵尸控制面（~1.81 GiB）+ 将 `basalt` 独立按需化（22.76 GiB）+ 退役 Langfuse（~36.1 GB NVMe）+ 后续下线 Neo4j/MemOS API/Redis（~10.1 GiB RAM+Swap），可彻底根除 15 GiB Swap 满载并释放 **50+ GB NVMe**。
   - 另发现 `/srv/apps/freevideo`（49 GiB 含 15 GiB 模型）落在每日备份域内、`ayin-wechat` 同步因 `simple_struct.py` 哈希漂移已中断 13 天、`MEMORY.md`/`USER.md` 再次逼近 4,400/2,750 字符硬上限。

---

## 4. Phase 1 原定施工路线（历史计划）

1. **`v0.1 / M2`（`ayin-forge` 看板中 `M2-1` 已自动转为就绪）**：冻结 4 组最小跨域结构契约（轻量多级审批与动作账本、会话交接、通用感知事件与 8 条超大规模不变量、四域分库与恢复清单）+ 跨语言合成样例；
2. **`v0.1 / M3`**：专注打通第一条业务垂直核心闭环（离线飞书入站 → `axis` 记账 → 受限适配器 → `strata` + CAS 原件与纠错 → 多级审批/验收 → 可查回执动作 → 极简状态页），不边写业务边打繁琐安全补丁；
3. **`v0.1 / M4 ~ M5`**：在独立新上下文统一完成安全对抗加固 + 全套断电/容灾恢复实战演练 → 输出独立审计证据、飞书测试租户接入手册与三张拆单确认单。详见 [Checkpoint v0.1 施工计划](../engineering/checkpoint-v0.1-plan.md)。

## 5. 远期专题候选（明确不纳入 Phase 1）

以下构想已完整记录于 [strategic-horizons.md](../architecture/strategic-horizons.md)，一期仅保留极轻接口/字段预留，不拉入首期施工范围：
- 个人微信双向/主动接入专项研究（一期保持 `ayin-wechat` 只读归档不动）；
- 服务与项目双层注册自动投影；
- 从用户态向不可变定制 Linux 镜像 / AI-Native OS 的三阶下沉演进；
- 家人/朋友共享生活域、受托代维域与跨 AyinOS 实例联邦协作；
- 基于单一数据源的多维图谱 / 多层透视图交互式架构可视化看板；
- 前沿领域研究定期吸收雷达（Frontier Research Radar → L2 演进分诊台/对抗复审 → RSI）。
