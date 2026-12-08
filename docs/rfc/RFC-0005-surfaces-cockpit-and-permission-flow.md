# RFC-0005：交互面、嵌入式薄驾驶舱 `Cockpit API`、隔离预览与四档权限心流

- **状态**：`Converged (v2)`（Phase 1.5 冻结基线 · 已锁定 `#1` 嵌入式 Thin SPA [`//go:embed` + `packages/web/` CI stub]、`127.0.0.1:8781` 独立预览源 + 父框架决策条 + CSWSH 防御、`Forge Board` 直连独立 `ayin-forge` 审批边界、物理隔离加固版 `--demo-mode`、统一 `WS /api/v1/stream`、Trace/Provenance 抽屉、`SurfaceCap × SpaceACL`、规范飞书话题键与统一 RSS 验收线）
- **日期**：2026-12-08
- **关联共识**：`Q3`（双轨入口：多常驻参谋层 + 重工作直操与上行感知）、`Q11`（L0–L2/Ring-0 权限心流与恢复 `ayin-forge` 侧边栏一键批准）、`Q13`（v0.2 单机极瘦验收）、校内平台实战压测（多版本前端隔离预览 + 外部受托生产环境最小护栏 + 拒绝重型单体二开）
- **前置依赖**：[总蓝图](../architecture/master-blueprint.md) · [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) · [RFC-0001 (v3)](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002 (v4)](RFC-0002-multi-orchestration-and-self-evolution.md) · [RFC-0003 (v5)](RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) · [飞书工程接入前置单](../guide/feishu-setup-guide.md)

---

## 1. 核心架构原则：Headless 引擎 + 统一 `Cockpit API` + 嵌入式 Thin SPA

主核 `ayinosd` 作为纯粹的 Headless 状态机与执行引擎，只向外暴露一套版本化、强类型的 **`Cockpit API`**；所有交互面（飞书、IDE 侧边栏、嵌入式 Web 驾驶舱、终端 CLI）都是无状态的“薄皮肤”，平等消费同一套实时真相源，彻底根治过去 `hermes-web-ui` / `hermes-dashboard` / `cloudcli` / `ayin-paseo` 各自维护一套状态、端口满天飞的架构债。

**三源物理信任切割（消除同源 XSS 与自批风险）**：

```text
  [手机/随身轻交互]        [主力重工作驾驶舱]                           [独立 Ring-0 审批面]
  飞书长连接 + CardKit     Web Thin SPA (//go:embed) │ IDE Matter面板   IDE Forge Board (MCP App)
         │                            │                      │                     │
         │                            ▼ Nginx+Authelia       ▼                     ▼ 直接 RPC (禁经 ayinosd 转发!)
         │                 ┌────────────────────┐  ┌─────────────────────┐  ┌─────────────────────────┐
         └────────────────►│  127.0.0.1:8780    │  │  127.0.0.1:8781     │  │  独立进程 ayin-forge    │
                           │  Cockpit API + SPA │  │  独立预览源反代      │  │  (ops/ayin-forge +      │
                           │ • / (//go:embed)   │  │  preview.<domain>   │  │   独立 forge.db)        │
                           │ • /api/v1/*        │  │ • /preview/<run_id>/│  │ • APP_ONLY_META         │
                           │ • WS /api/v1/stream│  │ • 零 /api/v1/* 路由  │  │ • 40位 candidate_sha    │
                           │ • WS /runs/{id}/pty│  │ • 零 Cockpit Cookie  │  └─────────────────────────┘
                           └──────────┬─────────┘  └──────────┬──────────┘
                                      ▼                       ▼ (per-step preview.sock)
                        axis (状态/IAM/黑板) + vessel (执行/UDS沙箱) + strata + lens
```

---

## 2. 统一 `Cockpit API`、CSWSH 防御与实时交互契约

### 2.1 REST + WebSocket 核心端点（`127.0.0.1:8780` 仅环回监听，后端位于 `packages/web/`）

| 能力域 | 端点 | 用途与安全语义 |
|---|---|---|
| **全景与对象树** | `GET /api/v1/matters`, `GET /api/v1/matters/{id}/tree`, `GET /api/v1/matters/{id}/blackboard` | 查看活跃/历史 `Matter`、嵌套 `Run` DAG、`Step` 状态与黑板摘要流（按调用者 `SurfaceCap × SpaceACL` 过滤） |
| **实时事件与终端流** | `POST /api/v1/ws-ticket`（签发 30s 一次性 WS 票据）<br>`WS /api/v1/stream?matter_id=...&ticket=...`（配 SSE 降级）<br>`WS /api/v1/runs/{id}/pty?ticket=...` | 统一实时事件总线（淘汰旧 `WS /api/v1/ws`），推送 `step.delta`、`dag.node_state`、`approval.pending`、`lens.metrics`；接管时经 `WS /pty` 附着交互终端 |
| **重工作直操与双向接管** | `POST /api/v1/runs`, `POST /api/v1/runs/{id}/attach`, `POST /api/v1/matters/adopt`, `POST /api/v1/runs/{id}/handoff`, `POST /api/v1/matters/{id}/override` | 任何直操动作原子落库并写 Tier-1 `human_override` 黑板条目（`producer_run_id` 可空），所有常驻 Envoy 毫秒级同步感知 |
| **审批与回滚** | `GET /api/v1/approvals?state=pending`, `POST /api/v1/approvals/{id}/decide`, `POST /api/v1/evolutions/{id}/rollback` | 幂等处理 L1 撤销与 L2 审批（强绑定 `approval_id + action_digest`）；**Ring-0 代码提交审批归独立 `ayin-forge` 直接鉴权，绝不盲信 `ayinosd` API** |
| **溯源与系统进化视图** | `GET /api/v1/lens/summary`, `GET /api/v1/evolutions/daily-digest`, `GET /api/v1/assets/nodes`<br>`GET /api/v1/runs/{id}/trace`, `GET /api/v1/strata/provenance/{id}` | 展示 `AyinLink` 节点/跳板子网健康、RAM/磁盘水位、进化日报，以及只读 **全链路 Trace 与记忆溯源/纠错链**（作为 View 1 / View 4 抽屉呈现，不新增第 5 视图） |

**强制跨站与 CSWSH 防御（P0 安全红线）**：
- `127.0.0.1:8780` 上全部写操作 `POST /api/v1/*` 以及 `WS /api/v1/stream`、`WS /api/v1/runs/{id}/pty` 必须同时校验：
  1. 严格 `Origin` 头精确匹配配置的 Cockpit 源（拒绝 `preview.<domain>` 及任意第三方源）；
  2. `Sec-Fetch-Site: same-origin`（对浏览器请求强制）；
  3. WebSocket 握手强制校验经 `POST /api/v1/ws-ticket` 签发的短期（`30s`）一次性内存票据，彻底封堵 **Cross-Site WebSocket Hijacking (CSWSH)** 与跨子域 CSRF。

### 2.2 锁定方案 `#1`：嵌入式 Thin SPA（`apps/cockpit/` → `packages/web/` `//go:embed`）

正式锁定 **方案 `#1`（组合式 MIT Thin SPA 经 `//go:embed` 编入 `ayinosd`）**，**否决**二开 `ayin-paseo`（React Native Web 墙 + ~299 MiB Node 进程债）及任何重型单体（LibreChat / LobeChat / Open WebUI / OpenHands）：

- **技术栈（100% MIT 核心，零新增常驻 Node/Python 进程，~2.5k–4k LOC 胶水）**：
  - `apps/cockpit/`（`pnpm` workspace）：React 19 + Vite + TypeScript + `shadcn/ui` + **`@assistant-ui/react`**（`ExternalStoreRuntime`）+ **`@xyflow/react`**（`dagre`）+ **`@xterm/xterm`** + TanStack Query；
  - `apps/cockpit/packages/ui-shared/`：沉淀 Web 驾驶舱与 IDE 侧边栏共享组件（`ApprovalCard`、`DagMiniGraph`、`BlackboardFeed`、生成的 API TS 类型）；
  - `apps/cockpit/apps/web-cockpit/`：v0.2 仅构建 **4 个聚焦视图**（View 1 事项总控台 [多 Envoy 对话 + DAG + PTY + Trace 抽屉]、View 2 审批与进化日报中心、View 3 多版本隔离预览对比页、View 4 `lens` 费用/宿主机/`AyinLink` 健康 [含 Strata Provenance 抽屉]）；
  - `apps/cockpit/apps/ide-mcp-app/`：轻量 IDE 侧边栏 MCP App（Active Matter 面板接 `:8780`，**Forge Board Ring-0 审批直接调用独立 `ayin-forge` MCP Server**）；
- **零 `pnpm` 依赖的 Go CI 隔离（Build Tag Stub）**：
  - `packages/web/embed_stub.go`（`//go:build !cockpit_embed`）提供内置轻量占位，确保 `go test -race ./...` 与 `ops/scripts/run_go_tests.py` **永远不依赖 Node/pnpm**；
  - `packages/web/embed_prod.go`（`//go:build cockpit_embed`，`//go:embed all:webdist`）仅在发布构建 `CGO_ENABLED=0 go build -tags cockpit_embed ./cmd/ayinosd` 时打包静态资源；
- **`ayin-paseo` 过渡纪律**：Phase 1 / v0.2 构建期间保持现役 `ayin-paseo.service` 原封不动作为临时移动/编码伴随工具，不向其投入二开成本；待 v0.2 飞书 CardKit 2.0 + Thin SPA 达标后退役 `ayin-paseo` 全家桶，净回收 **~299 MiB RAM**。

### 2.3 隔离源多版本前端实时预览反代（`127.0.0.1:8781` → `preview.<domain>`）

承接“并行做出 2–3 版前端优化方案实时看稿/演示”场景，同时彻底修复同源 XSS 劫持 Cockpit API 漏洞：

1. **物理独立监听与隔离源**：
   - `ayinosd` 在独立回环端口 **`127.0.0.1:8781`** 启动预览反代，经宿主机 Nginx 映射为**独立源 `preview.<domain>`**；
   - `:8781` **严禁挂载任何 `/api/v1/*` 路由**，且 Nginx/Authelia 不向 `preview.<domain>` 下发 Cockpit API 会话 Cookie 作用域，即使预览页内 AI 生成的 JS 被投毒，也绝对无法伪造 `POST /api/v1/approvals/*/decide` 或 `POST /api/v1/runs`；
2. **S1 UDS 预览隧道与租约**：
   - S1 前端 Worker 运行在 `bwrap --unshare-net` 私网内，通过每步受控 UDS（`/run/ayinos/steps/<step_id>/preview.sock`）将私网 Vite/Next 服务（含 WebSocket HMR）映射至 `:8781/preview/<run_id>/`，默认租约 `TTL = 2h`，闲置超时或 `Run` 归档自动销毁；
3. **父框架决策条（拒绝向不可信 HTML 注入脚本）**：
   - **严禁**向 `/preview/<run_id>/` 的响应 HTML 中注入任何浮条脚本；
   - 2-up / 3-up 对比视图与顶部决策条（「采纳此版本 / 提修改意见 / 丢弃」）**纯粹渲染在 `:8780` 父 Cockpit SPA 外框中**，沙箱化 `<iframe>` 仅加载隔离源 `https://preview.<domain>/preview/<run_id>/`，点击拍板直接从父帧调用 `POST /api/v1/matters/{id}/override` 写入 `human_override`。

---

## 3. 飞书轻交互面规范（长连接 + CardKit 2.0 + `SurfaceCap × SpaceACL`）

严格吸收 [飞书工程接入前置单](../guide/feishu-setup-guide.md) 的平台约束，作为移动端与随身异步总控面：

1. **零公网暴露建连**：`ayinosd` 内嵌飞书 WebSocket 长连接客户端（扩充 `adapters/feishu/inbox.go`），同时接收 `im.message.receive_v1`、`im.message.reaction.created_v1` 与 `card.action.trigger`（停用旧版 `_v1` 防双发）；
2. **3 秒硬 ACK + 双层幂等**：收到事件立即按 `(tenant, event_id)` 与 `(tenant, message_id)` 去重并事务写入 `threads` / `scheduler_events`，**`< 500ms` 内返回 ACK/Toast**，所有模型推理与执行异步入队；
3. **CardKit 2.0 两阶段防坑渲染**：
   - **阶段 A（流式期）**：开启 `streaming_mode: true`，按 **`250–500ms` 节流窗口**合并刷新步骤进度正文（严禁逐 Token 调 API 烧配额；单卡 JSON 硬限 `≤ 28 KB`，超长转黑板链接）；
   - **阶段 B（完结/交互期）**：收到最终态或待审批门禁时，先显式关闭 `streaming_mode: false`，再渲染 L1 撤销 / L2 审批 / 热切按钮；
4. **配额与防刷屏硬护栏**：按 **1 万次/月** 兜底硬账本记账（80% 水位自动切精简摘要模式）；**严禁借飞书群消息做 Bot-to-Bot 编排**（多参谋协同全在 `axis` 内核完成）；
5. **规范话题键映射与表情微回执**：采用与 `RFC-0001` 一致的规范飞书话题键 **`external_thread = thread_id || root_message_id || message_id`** 实现「一件事一话题 ↔ `matter_id`」；收到消息回 `Typing` 表情，完成换 `DONE`，点 👎 立即触发 `lens` 返工负反馈并弹出纠错入口；
6. **交互面权限绑定（`SurfaceCap × SpaceACL`）**：
   - 每个飞书 App / Web 表面在 `axis.db` 绑定显式 `SurfaceCap` 与 `space_grants`：v0.2 独立测试企业/对内 4 位常驻参谋绑定主人面（`owner:personal`, `project:*`, `research:*`）；v0.3 外派群独立飞书 App 硬锁 `SurfaceCap = T2_SHAREABLE` + `space_grants = [external:<slug>]`，零个人记忆/日历/宿主机权限。

---

## 4. 四档权限心流（Q11）与独立 `ayin-forge` Ring-0 审批边界

| 权限档位 | 适用动作示例 | 执行心流 | 防误操作与安全锁 |
|---|---|---|---|
| **L0 · 零摩擦自动** | 全机只读检索、`ops.read.*` 诊断、沙箱内构建/单测、黑板摘要写入、`extprod.read.*` 外部生产只读审计 | 静默自动执行，记入 `lens.db` | 受 `Matter.PolicyFloor` 与服务端 `ScopedToken` 作用域硬约束 |
| **L1 · 可逆自动 + 留痕** | 隔离 Worktree 写代码、Ring-2 声明式 Skill/Bandit 灰度、可逆配置微调 | 先执行，成功汇入每日日报（失败实时报）；卡片与驾驶舱附「一键撤销」 | 写前必须登记可逆回滚锚点（Git SHA / 配置快照） |
| **L2 · 执行前一键确认** | `Ops Surface` 宿主机真实写运维、对外发信/外部群外发、陌生外部仓库正式部署 `/srv/apps`、**`external_prod_write` 外部受托生产环境写操作（见 §5）** | `Run` 挂起为 `waiting_gate`；在**飞书卡片 + IDE 侧边栏 + Web 驾驶舱**同步弹出结构化审批卡（点击「批准 / 驳回」一步生效） | 强绑定 `approval_id + action_digest + target_host/path + rollback_plan`；默认 TTL `30m` 过期失效；服务端单写事务幂等去重 |
| **Ring-0 · 不可变核硬阻断 + 独立一键批准** | 修改 `AyinLink`、`axis` 内核状态机与权限核、`registry/providers/egress-policy.yaml`、最高法院验证核、`ayin-forge` 自身 | **严禁自动生效**；`ayin-forge` 跑完确定性全量测试与异构审计后，在 **IDE 侧边栏 `Forge Board` MCP App** 呈现变更摘要与「一键批准」 | **独立信任边界（P0 修复）**：`Forge Board` 虽可复用 `packages/ui-shared` 组件，但其 Ring-0 审批 RPC **必须直连独立进程 `ayin-forge`**（独立 `forge.db`），**绝不经由 `ayinosd` Cockpit API 代理或盲信 `ayinosd` 状态**；保留完整 40 位 `candidate_sha` 绑定、单父提交净树校验与 `APP_ONLY_META` 仅人类 UI 可调用校验 |

---

## 5. 外部受托生产环境最小内核护栏（业务下沉 Skill × 内核两条防炸红线）

- **下沉为项目级 Skill（不污染 `ayinosd` 内核）**：具体项目的 Nginx/Tomcat/Docker 热更新步骤、无 VPN 离线打包清单、多版本前端构建命令、安全审计清单、数据库迁移与回滚脚手架——全部写成声明式 `registry/skills/project-<name>/SKILL.md`；
- **内核仅保留 2 条通用防炸护栏**：
  1. **护栏 1：`asset_domain = external_prod` 凭据零入 LLM 沙箱**：外部生产 SSH 私钥、跳板凭据、生产 DB 账号统一收存 `/srv/data/ayinos/secrets/external/<project>/`（`0600`），与个人凭据物理隔离；**常规 `S0/S1` LLM 沙箱永远不可见且不注入原始明文凭据**，所有外部读写经 `RFC-0003 §2.2` 无 LLM `extprod` Broker 在沙箱外确定性执行；
  2. **护栏 2：`external_prod_write` 强制 L2 闸门**：只读拉日志/审计归 `L0/L1`；**任何写入动作在 Stage 0 策略核强制抬升为 `L2`**，审批卡强制必填 4 要素（目标主机与网段 / 变更 Diff 或包 SHA-256 / 预检健康态 / 已验证回滚指令）。

---

## 6. 加固版 `--demo-mode` 与 v0.2 MVP 可执行验收标准（DoD）

### 6.1 物理隔离加固版 `--demo-mode`（供 `v0.2.x` 4C 2027 单容器评审与开源复现）
- `ayinosd --data-dir <ephemeral_dir> --demo-mode` 作为独立进程运行，绕过外部 Nginx/Authelia/Feishu/EasyTier 依赖并加载剧本化 Cassette 场景（演示跨机协同、无损热切、沙箱防注入、记忆纠错与 Trace/Provenance）；
- **强制启动安全锁（P0 修复）**：
  1. 若 `--data-dir` 解析指向生产目录 `/srv/data/ayinos` 或目标目录内存在 `secrets/` 子目录，**进程硬拒绝启动（exit non-zero）**；
  2. 强制仅绑定 `127.0.0.1`（或隔离容器回环），物理禁用 `Ops Surface` 写操作与真实飞书外发；
  3. 严禁挂载个人 `strata-user.db`（零 `Tier-0` 个人数据接触）。

### 6.2 v0.2 MVP 7 项硬验收判据（DoD）

Phase 1.5 冻结并进入 v0.2 编码后，全部满足以下 **7 项硬验收判据** 才算 v0.2 交付完成：

1. **真进程开机常驻与统一纯 Go SQLite**：`ayinosd`（基于纯 Go `modernc.org/sqlite`、`CGO_ENABLED=0` 静态构建）作为独立 `systemd --user` 服务稳定运行（**常驻空载目标 `≤ 80 MiB`，硬验收上限 `< 150 MiB` RSS**），`axis.db` / `strata-user.db` / `strata-system.db` / `lens.db` 物理四分库 WAL 正常读写，断电/杀进程重启后活跃 `Matter/Run` 零丢态、零重发；
2. **五层底座与 OS 沙箱实跑**：Sentinel（Ring-0 `egress-policy.yaml` + `ADR-0008` + `AyinLink` 逻辑出口与降级）+ 统一本机 MCP Gateway（服务端绑定 `ScopedToken`）+ `Tier S0/S1`（`bwrap --unshare-net` + 每步 UDS + `cgroups v2` + `Coordinator → Worker` 暴露面裁剪）全链路跑通，红队验证 S1 无法触达宿主机 `:9090/:7474/:8000/:6333/:8780` 与 `~/.ssh`/`secrets/`；
3. **双轨入口与双向接管实测**：① 4 位常驻 Envoy（秘书/项目经理/架构师/老师）流畅对话并按需升格派发 `supervisor_dag`（v0.2 硬验收锁定 `single_agent` + `supervisor_dag` 两策略）；② 实测 `ayinos attach` 与 `ayinos adopt` 验证 `human_override` 回流黑板；③ 实测 Codex ↔ DSH 防污点检查点热切（旧 Token 毫秒级 `401`）；
4. **飞书真机闭环**：独立测试企业/测试 App WebSocket 长连接在线，实现规范话题键「一件事一话题」、CardKit 2.0 两阶段流式更新（`streaming_mode: false` 后挂交互按钮）与手机端一键审批 L2 动作；
5. **嵌入式驾驶舱与隔离 `/preview/` 反代**：`Cockpit API`（`:8780`，含 CSWSH 票据防御与 Trace/Provenance 端点）+ `//go:embed` Thin SPA（4 视图）+ IDE 侧边栏（Ring-0 直连 `ayin-forge`）跑通；实测在隔离源 `:8781`（`preview.<domain>`）同时起 2 版前端 `/preview/<run_id>/` 在线预览，经父帧决策条一键采纳清理；
6. **闭环 RSI 首条实证**：跑通至少 1 条真实 Ring-2 自进化（如 Skill 改进或 Bandit 路由权重调整），产出冻结 `EvolutionContract` → 灰度观察 → 无 LLM `SLOEvaluator` 裁决 → `/srv/data/ayinos/evolution-logs/` 人类可读审计日志与每日日报（含验证过的一键回滚）；
7. **独立红队与回归绿灯**：全部 Go 模块（无需 `pnpm`）`go vet` + `go test -race` 全绿、`check_repo.py`（普通与 `-O`，含导入 DAG / 单 SQLite 驱动 / Ring-0 守卫）全绿，且 `gpt-6.2-astra` 只读代码审计给出无阻断 `GO`。

---

## 7. 已锁定用户决策（Phase 1.5 收敛结论）

1. **Web 驾驶舱选型（已锁定）**：采用 **方案 `#1` 嵌入式 Thin SPA**（`apps/cockpit/` React 19 + `shadcn/ui` + `@assistant-ui/react` + `@xyflow/react` + `@xterm/xterm` 经 `packages/web/` `//go:embed` 编入 `ayinosd`，CI 用 build-tag stub 隔离 `pnpm`）；`ayin-paseo` 保持原封不动直至退役；
2. **外部生产护栏（已锁定）**：业务热更新/打包/审计流程全下沉项目级 Skill，内核只守住 **`asset_domain = external_prod` 零密钥入沙箱的无 LLM Broker + `external_prod_write` 强制 L2 四要素审批**；
3. **`ayin-forge` 侧边栏一键批准（已锁定）**：v0.2 恢复 `Forge Board` MCP App 侧边栏一键批准 Ring-0 候选提交，强制直连独立 `ayin-forge` 进程 + 完整 40 位 `candidate_sha` 绑定 + `APP_ONLY_META` 仅人类 UI 可调用校验。
