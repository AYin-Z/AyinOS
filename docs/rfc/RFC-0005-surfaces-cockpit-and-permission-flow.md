# RFC-0005：交互面、嵌入式薄驾驶舱 `Cockpit API`、隔离预览与四档权限心流

- **状态**：`Converged (v2)`（Phase 1.5 冻结基线 · 已锁定 `#1` 嵌入式 Thin SPA [`//go:embed` + `packages/web/` CI stub]、`127.0.0.1:8781` 独立预览源 + 父框架决策条 + CSWSH 防御、`Forge Board` 深链至独立 Forge 审批页、物理隔离加固版 `--demo-mode`、统一 `WS /api/v1/stream`、Trace/Provenance 抽屉、`SurfaceCap × SpaceACL`、规范飞书话题键与统一 RSS 验收线）
- **日期**：2026-12-08
- **关联共识**：`Q3`（双轨入口：多常驻参谋层 + 重工作直操与上行感知）、`Q11`（L0–L2/Ring-0 权限心流与Forge 独立页一键批准）、`Q13`（v0.2 单机极瘦验收）、校内平台实战压测（多版本前端隔离预览 + 外部受托生产环境最小护栏 + 拒绝重型单体二开）
- **前置依赖**：[总蓝图](../architecture/master-blueprint.md) · [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) · [RFC-0001 (v3)](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002 (v4)](RFC-0002-multi-orchestration-and-self-evolution.md) · [RFC-0003 (v5)](RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) · [飞书工程接入前置单](../guide/feishu-setup-guide.md)

---

## 1. 核心架构原则：Headless 引擎 + 统一 `Cockpit API` + 嵌入式 Thin SPA

主核 `ayinosd` 作为纯粹的 Headless 状态机与执行引擎，只向外暴露一套版本化、强类型的 **`Cockpit API`**；所有交互面（飞书、IDE 侧边栏、嵌入式 Web 驾驶舱、终端 CLI）都是无状态的“薄皮肤”，平等消费同一套实时真相源，彻底根治过去 `hermes-web-ui` / `hermes-dashboard` / `cloudcli` / `ayin-paseo` 各自维护一套状态、端口满天飞的架构债。

**三源物理信任切割（消除同源 XSS 与自批风险）**：

| 浏览器所见入口 | 信任边界 |
|---|---|
| Cockpit（上游 `:8780`） | Authelia 后的主控源，操作 Matter、L1/L2 与 PTY。 |
| `<run_id>.preview.<domain>`（上游 `:8781`） | 每 Run 独立源，经逐步 preview.sock 取预览，只转发允许的资源请求。 |
| Forge 独立审批源 | 看板/卡片深链打开 Forge 的页面；Authelia 后直达 Forge，审批记录仅写 forge.db。 |

---

## 2. 统一 `Cockpit API`、CSWSH 防御与实时交互契约

### 2.1 REST + WebSocket 核心端点（`127.0.0.1:8780` 仅环回监听，后端位于 `packages/web/`）

| 能力域 | 端点 | 用途与安全语义 |
|---|---|---|
| **全景与对象树** | `GET /api/v1/matters`, `GET /api/v1/matters/{id}/tree`, `GET /api/v1/matters/{id}/blackboard` | 查看活跃/历史 `Matter`、嵌套 `Run` DAG、`Step` 状态与黑板摘要流（按调用者 `SurfaceCap × SpaceACL` 过滤） |
| **实时事件与终端流** | `POST /api/v1/ws-ticket`（签发 30s 一次性 WS 票据）<br>`WS /api/v1/stream?matter_id=...&ticket=...`（配 SSE 降级）<br>`WS /api/v1/runs/{id}/pty?ticket=...` | 统一实时事件总线（淘汰旧 `WS /api/v1/ws`），推送 `step.delta`、`dag.node_state`、`approval.pending`、`lens.metrics`；事件票据按 Run 限定订阅，接管时另取 PTY 票据附着终端 |
| **重工作直操与双向接管** | `POST /api/v1/runs`, `POST /api/v1/runs/{id}/attach`, `POST /api/v1/matters/adopt`, `POST /api/v1/runs/{id}/handoff`, `POST /api/v1/matters/{id}/override` | 任何直操动作原子落库并写 Tier-1 `human_override` 黑板条目（`producer_run_id` 可空），所有常驻 Envoy 毫秒级同步感知 |
| **审批与回滚** | `GET /api/v1/approvals?state=pending`, `POST /api/v1/approvals/{id}/decide`, `POST /api/v1/evolutions/{id}/rollback` | 幂等处理 L1 撤销与 L2 审批（强绑定 `approval_id + action_digest`）；**Ring-0 代码提交审批归独立 `ayin-forge` 直接鉴权，绝不盲信 `ayinosd` API** |
| **溯源与系统进化视图** | `GET /api/v1/lens/summary`, `GET /api/v1/evolutions/daily-digest`, `GET /api/v1/assets/nodes`<br>`GET /api/v1/runs/{id}/trace`, `GET /api/v1/strata/provenance/{id}` | 展示 `AyinLink` 节点/跳板子网健康、RAM/磁盘水位、进化日报，以及只读 **v0.2.x 增量端点及抽屉：全链路 Trace 与记忆溯源/纠错链**（作为 View 1 / View 4 抽屉呈现，不新增第 5 视图） |

**强制跨站与 CSWSH 防御（P0 安全红线）**：
- `127.0.0.1:8780` 上全部写操作 `POST /api/v1/*` 以及 `WS /api/v1/stream`、`WS /api/v1/runs/{id}/pty` 必须同时校验：
  1. 严格 `Origin` 头精确匹配配置的 Cockpit 源（拒绝所有逐 Run 预览源 及任意第三方源）；
  2. `Sec-Fetch-Site: same-origin`（对浏览器请求强制）；
  3. WS 和预览票据由已认证主体请求，服务端绑定 `(subject, endpoint, matter_id, run_id, purpose, writer_epoch)`，寿命 30 秒。握手时比对全部绑定、当前 grant/租约/epoch 后原子消费，重放或串用一律拒绝。事件流、PTY 读/写、预览导航与 HMR 分用途签发；SSE 降级沿用相同对象授权。撤权、租约结束或交接立即作废票据并断开存量会话。每条 PTY 输入还须复核该主体当前活跃写锁及 epoch。
  4. CLI/原生 IDE 走独立认证的本机 UDS（校验 peer credentials 并绑定主体），执行同一对象授权。浏览器与 IDE 内嵌网页继续严格校验 Origin 和 Sec-Fetch-Site，缺头拒绝。

### 2.2 锁定方案 `#1`：嵌入式 Thin SPA（`apps/cockpit/` → `packages/web/` `//go:embed`）

正式锁定 **方案 `#1`（组合式 MIT Thin SPA 经 `//go:embed` 编入 `ayinosd`）**，**否决**二开 `ayin-paseo`（React Native Web 墙 + ~299 MiB Node 进程债）及任何重型单体（LibreChat / LobeChat / Open WebUI / OpenHands）：

- **技术栈（100% MIT 核心，零新增常驻 Node/Python 进程，~2.5k–4k LOC 胶水）**：
  - `apps/cockpit/`（`pnpm` workspace）：React 19 + Vite + TypeScript + `shadcn/ui` + **`@assistant-ui/react`**（`ExternalStoreRuntime`）+ **`@xyflow/react`**（`dagre`）+ **`@xterm/xterm`** + TanStack Query；
  - `apps/cockpit/packages/ui-shared/`：沉淀 Web 驾驶舱与 IDE 侧边栏共享组件（`ApprovalCard`、`DagMiniGraph`、`BlackboardFeed`、生成的 API TS 类型）；
  - `apps/cockpit/apps/web-cockpit/`：v0.2 仅构建 **4 个聚焦视图**（View 1 事项总控台 [多 Envoy 对话 + DAG + PTY]、View 2 审批与进化日报中心、View 3 多版本隔离预览对比页、View 4 `lens` 费用/宿主机/`AyinLink` 健康）；
  - `apps/cockpit/apps/ide-mcp-app/`：轻量 IDE 侧边栏 MCP App（Active Matter 面板接 `:8780`，**Forge Board 只读摘要与深链**）；
- **零 `pnpm` 依赖的 Go CI 隔离（Build Tag Stub）**：
  - `packages/web/embed_stub.go`（`//go:build !cockpit_embed`）提供内置轻量占位，确保 `go test -race ./...` 与 `ops/scripts/run_go_tests.py` **永远不依赖 Node/pnpm**；
  - `packages/web/embed_prod.go`（`//go:build cockpit_embed`，`//go:embed all:webdist`）仅在发布构建 `CGO_ENABLED=0 go build -tags cockpit_embed ./cmd/ayinosd` 时打包静态资源；
- **`ayin-paseo` 过渡纪律**：Phase 1 / v0.2 构建期间保持现役 `ayin-paseo.service` 原封不动作为临时移动/编码伴随工具，不向其投入二开成本；待 v0.3+ 验收飞书与 Thin SPA 替代效果后退役 `ayin-paseo` 全家桶，净回收 **~299 MiB RAM**。

### 2.3 隔离源多版本前端实时预览反代（`127.0.0.1:8781` → `<run_id>.preview.<domain>`）

承接“并行做出 2–3 版前端优化方案实时看稿/演示”场景，同时彻底修复同源 XSS 劫持 Cockpit API 漏洞：

1. 预览代理在自身边界验证已认证主体，只向 Worker 转发清关后的请求。Nginx 按已登记的 `<run_id>.preview.<domain>` 路由到独立回环 `:8781`，该监听不挂 Cockpit API。Cockpit 使用 host-only Cookie。代理剥离 Cookie、Authorization、转发身份头和上游 Set-Cookie，仅按白名单传递资源/HMR 所需头。Cookie 跨端口共享，本地部署也须提供逐 Run 主机名与相同隔离，否则关闭预览。[RFC 6265 §8.5](https://datatracker.ietf.org/doc/html/rfc6265#section-8.5)
2. 首次导航（含顶层与 iframe）使用 §2.1 的专用票据，核验 Run 源、目的、主体与清关后原子兑换短期 host-only、Secure、HttpOnly 的预览会话。票据从地址清除；页面、子资源与 HMR 升级均逐请求校验会话/对象，HMR 仅接受精确匹配当前 Run 预览源的 Origin 与 same-origin Fetch Metadata，并另消费其专用票据。仅反代仍有效的本步 preview.sock（最长 2h）。撤权、交接或到期立即关闭 HMR 并拒绝后续资源。
3. 2-up/3-up 页面在 Cockpit 父帧呈现决策条。逐 Run iframe 仅授 `sandbox="allow-scripts allow-same-origin"`，禁止顶层导航、表单和弹窗；预览源与父帧隔离。父帧经自身 API 提交采纳决策。
4. 若本 Run 含私有挂载或已接触敏感输入，`:8781` 必须对该 Run 的所有代理响应统一写入以下强制头（含文档、资源和错误页）。代理从受信路由配置展开精确的 Run 主机与 Cockpit 源，覆盖上游头，禁止 Worker 放宽策略。首次加载前即确定策略，公开预览升级为私有前关闭旧会话并重新加载。

   ```http
   Content-Security-Policy: default-src 'self'; script-src 'self' 'unsafe-inline'; connect-src 'self' wss://<run_id>.preview.<domain>; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; form-action 'none'; frame-ancestors https://<cockpit-origin>; base-uri 'none'
   Referrer-Policy: no-referrer
   Cross-Origin-Resource-Policy: same-origin
   ```

   验收用同一私有预览校验本 Run 资源和已授权 HMR 可用，外源 fetch、WebSocket、图片、字体和表单的测试接收端均收到零请求。私有脚本还可能导航当前文档，故可执行私有预览须在能将浏览器出网（含导航）限定到该 Run 的上下文运行。无法施加该限制时只提供代理生成的转义纯文本预览。验收含外源导航与重定向。[CSP 导航指令](https://www.w3.org/TR/CSP3/#directives-navigation)

5. 验收须证明并发握手至多一次成功，只读事件票据打不开 PTY，旧写锁不能输入，A 的预览凭据打不开 B（含顶层与 HMR），预览 Worker 收不到 Cockpit Cookie，低清关预览收不到私密挂载正文。

---

## 3. 飞书轻交互面规范（长连接 + CardKit 2.0 + `SurfaceCap × SpaceACL`）

严格吸收 [飞书工程接入前置单](../guide/feishu-setup-guide.md) 的平台约束，作为移动端与随身异步总控面：

1. **零公网暴露建连**：`ayinosd` 内嵌飞书 WebSocket 长连接客户端（扩充 `adapters/feishu/inbox.go`），同时接收 `im.message.receive_v1`、`im.message.reaction.created_v1` 与 `card.action.trigger`（停用旧版 `_v1` 防双发）；
2. **3 秒硬 ACK + 双层幂等**：收到事件立即按 `(tenant, event_id)` 与 `(tenant, message_id)` 去重并事务写入 `threads` / `scheduler_events`，**`< 500ms` 内返回 ACK/Toast**，所有模型推理与执行异步入队；
3. **CardKit 2.0 两阶段防坑渲染**：
   - **阶段 A（流式期）**：开启 `streaming_mode: true`，按 **`250–500ms` 节流窗口**逐批复核飞书目的地、收件空间与实际进度污点，只刷新许可正文，拒绝时仅发获准的状态投影（严禁逐 Token 调 API 烧配额；单卡 JSON 硬限 `≤ 28 KB`，超长转黑板链接）；
   - **阶段 B（完结/交互期）**：收到最终态或待审批门禁时，先显式关闭 `streaming_mode: false`，再渲染 L1 撤销 / L2 审批 / 热切按钮；
4. **配额与防刷屏硬护栏**：按 **1 万次/月** 兜底硬账本记账（80% 水位自动切精简摘要模式）；**严禁借飞书群消息做 Bot-to-Bot 编排**（多参谋协同全在 `axis` 内核完成）；
5. **规范话题键映射与表情微回执**：采用与 `RFC-0001` 一致的规范飞书话题键 **`external_thread = thread_id || root_message_id || message_id`** 实现「一件事一话题 ↔ `matter_id`」；收到消息回 `Typing` 表情，完成换 `DONE`，点 👎 立即触发 `lens` 返工负反馈并弹出纠错入口；
6. **交互面权限绑定（`SurfaceCap × SpaceACL`）**：
   - 每个飞书 App / Web 表面在 `axis.db` 绑定显式 `SurfaceCap` 与 `space_grants`：v0.2 独立测试企业/对内 4 位常驻参谋绑定主人面（`owner:personal`, `project:*`, `research:*`）；v0.3 外派群独立飞书 App 硬锁 `SurfaceCap = T2_SHAREABLE` + `space_grants = [external:<slug>]`，零个人记忆/日历/宿主机权限。

---

## 4. 四档权限心流（Q11）与独立 `ayin-forge` Ring-0 审批边界

| 权限档位 | 适用动作示例 | 执行心流 | 防误操作与安全锁 |
|---|---|---|---|
| **L0 · 零摩擦自动** | 全机只读检索、`ops.read.*` 诊断、沙箱内构建/单测、黑板摘要写入、§5 两个枚举的外部生产只读查询 | 静默自动执行，记入 `lens.db` | 受 `Matter.PolicyFloor` 与服务端 `ScopedToken` 作用域硬约束 |
| **L1 · 可逆自动 + 留痕** | 隔离 Worktree 写代码、Ring-2 声明式 Skill/Bandit 灰度、可逆配置微调 | 先执行，成功汇入每日日报（失败实时报）；卡片与驾驶舱附「一键撤销」 | 写前必须登记可逆回滚锚点（Git SHA / 配置快照） |
| **L2 · 执行前一键确认** | `Ops Surface` 宿主机真实写运维、对外发信/外部群外发、陌生外部仓库正式部署 `/srv/apps`、**`external_prod_write` 外部受托生产环境写操作（见 §5）** | `Run` 挂起为 `waiting_gate`；在**飞书卡片 + IDE 侧边栏 + Web 驾驶舱**同步弹出结构化审批卡（点击「批准 / 驳回」一步生效） | 强绑定 `approval_id + action_digest + target_host/path + rollback_plan`；默认 TTL `30m` 过期失效；服务端单写事务幂等去重 |
| **Ring-0 · 独立人工确认** | 修改内核、策略、IAM 或发布验证器 | IDE Forge Board 与飞书仅显示已清关摘要及深链；在 Forge 独立页桌面/手机一键确认，也可经带外本地交互 CLI | `ayin-forge` 直接服务审批端点，验证 Authelia 认证主体与一次性挑战，禁止经 `ayinosd` 代理。 |

依 [ADR-0007 修订的 Ring-0 决策](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)，Forge 独立页的一次确认即可批准该候选，硬件二因素仅由 Authelia 登录策略选用。深链 GET 仅展示候选摘要、完整 40 位 candidate_sha、目标基线与最终树，预取/预览无副作用。Forge 从受信 Authelia 边界取得并验证获准的人类主体，签发短期、会话绑定的挑战，签名覆盖 `(human_subject, purpose='ring0_approve', candidate_sha, final_tree_sha, base_sha, nonce)`。人类点击一次后同源抗 CSRF 的 POST 显式确认。Forge 只信任来自认证边界的身份断言，忽略客户端身份头。Forge 核验签名、身份、用途、过期及全元组，在 forge.db 原子消费 nonce 并记回执；发布前复算单父候选最终树、保护路径及基线，按 base_sha 做 ref CAS。树/基线漂移、错人、重放均拒绝，重启先对账发布回执。CLI 在本地 TTY 显式确认同一候选/树/基线，独立识别人类主体。保留现有 [test_forge.py](../../ops/ayin-forge/tests/test_forge.py) 对共享 MCP 批准的拒绝回归，`APP_ONLY_META` 仅控制 UI 可见性。完整保护清单见 ADR-0008 §2.2。

---

## 5. 外部受托生产环境最小内核护栏（业务下沉 Skill × 内核两条防炸红线）

v0.2 Broker 仅支持下表动词。服务端目标注册表固定 target_id、环境、后端地址、身份、允许动词和参数 Schema；先解析目标再定级，忽略客户端自行声明的主机、凭据或风险等级。生产写目标必触发 L2，包括 Matter 缺标签或默认 personal 时。未知目标、参数或动词一律拒绝。生产读动词只允许以下无副作用查询，使用目标端强制只读凭据。

| 动词 | 输入与 Broker 固定行为 |
|---|---|
| `extprod.read.health`（Broker `read_health`） | 仅 target_id，调用登记的只读健康探针。 |
| `extprod.read.logs`（Broker `read_logs`） | target_id、登记的日志流 ID、限定时间窗与行数上限；返回清关后的日志。 |
| `extprod.apply.static_bundle`（Broker `deploy_static_bundle`） | target_id、release_id、登记的 target_dir、不可变静态资源包引用与 rollback_rev；仅安装已校验的静态文件，不接受可执行文件、链接、钩子或命令。 |
| `extprod.apply.upsert_batch`（Broker `batch_upsert`） | target_id、batch_id、登记的数据集与 schema 版本、不可变数据批引用、rollback_rev；执行预置参数化 upsert，按批记录幂等键。 |

Worker 在 S1 内运行清洗脚本；Broker 只执行预装处理器，生产凭据仅在沙箱外使用。L2 卡展示目标、Diff/工件 SHA-256、预检、已验证的回退版本及操作。Broker 独立核对人类批准、TTL 和 `approval_id`，将目标注册版本纳入 canonical_params，按带类型、长度明确的规范编码计算 `action_digest = SHA256(target_id, verb, canonical_params, SHA256(immutable_artifact_bytes), rollback_rev)`，从固定内容句柄复验并使用同一批字节。参数、目标注册版本或字节变化须重新批准。写前持久登记意图/认领，写后记录目标回执；崩溃后按业务键对账所有未派发或未收回执项，结果不明保持 unknown。

---

## 6. 加固版 `--demo-mode` 与 v0.2 MVP 可执行验收标准（DoD）

### 6.1 物理隔离加固版 `--demo-mode`（供 `v0.2.x` 4C 2027 单容器评审与开源复现）
- `ayinosd --data-dir <ephemeral_dir> --demo-mode` 作为独立进程运行，绕过外部 Nginx/Authelia/Feishu/EasyTier 依赖并加载剧本化 Cassette 场景（演示跨机协同、无损热切、沙箱防注入、记忆纠错与 Trace/Provenance）；
- Eval 与 Demo 均执行 RFC-0001 §2.1 的不可变 profile 启动契约。隔离器先创建私有空目录和独立 UDS/端口，清空环境凭据并在 OS 层隔离生产库、密钥、Forge、Ops、生产 UDS。仅挂合成夹具。离线 Demo 禁网、仅 Cassette 回放；缺失录制、生产路径别名、继承生产 DB 引用均须在开库前失败。

### 6.2 v0.2 MVP 7 项硬验收判据（DoD）

Phase 1.5 冻结并进入 v0.2 编码后，按总蓝图 §4.1 的分期，全部满足以下 **7 项硬验收判据** 才算 v0.2 交付完成：

1. **真进程开机常驻与统一纯 Go SQLite**：`ayinosd`（基于纯 Go `modernc.org/sqlite`、`CGO_ENABLED=0` 静态构建）作为独立 `systemd --user` 服务稳定运行（**常驻空载目标 `≤ 80 MiB`，硬验收上限 `< 150 MiB` RSS**），`axis.db` / `strata-user.db` / `strata-system.db` / `lens.db` 物理四分库 WAL 正常读写，断电/杀进程重启后活跃 `Matter/Run` 零丢态、零重发；
2. **五层底座与 OS 沙箱实跑**：Sentinel（Ring-0 `egress-policy.yaml` + `ADR-0008` + `AyinLink` 逻辑出口与降级）+ 统一本机 MCP Gateway（服务端绑定 `ScopedToken`）+ `Tier S0/S1`（`bwrap --unshare-net` + 每步 UDS + `cgroups v2` + `Coordinator → Worker` 暴露面裁剪）全链路跑通，红队验证 S1 无法触达宿主机 `:9090/:7474/:8000/:6333/:8780` 与 `~/.ssh`/`secrets/`；
3. **双轨入口与双向接管实测**：① 4 位常驻 Envoy（秘书/项目经理/架构师/老师）流畅对话并按需升格派发 `supervisor_dag`（v0.2 硬验收锁定 `single_agent` + `supervisor_dag` 两策略）；② 实测 `ayinos attach` 与 `ayinos adopt` 验证 `human_override` 回流黑板；③ 实测 Codex ↔ DSH 防污点检查点热切（旧 Token 毫秒级 `401`）；
4. **飞书真机闭环**：独立测试企业/测试 App WebSocket 长连接在线，实现规范话题键「一件事一话题」、CardKit 2.0 两阶段流式更新（`streaming_mode: false` 后挂交互按钮）与手机端一键审批 L2 动作；
5. **嵌入式驾驶舱与隔离 `/preview/` 反代**：`Cockpit API`（`:8780`，含 CSWSH 票据防御及逐对象鉴权）+ `//go:embed` Thin SPA（4 视图）+ IDE 侧边栏（只读 Forge 深链）跑通；实测在隔离源 `:8781`（`<run_id>.preview.<domain>`）同时起 2 版前端 `/preview/<run_id>/` 在线预览，经父帧决策条一键采纳清理；
6. **闭环 RSI 首条实证**：跑通至少 1 条真实 Ring-2 自进化（如 Skill 改进或 Bandit 路由权重调整），产出冻结 `EvolutionContract` → 灰度观察 → 无 LLM `SLOEvaluator` 裁决 → `/srv/data/ayinos/evolution-logs/` 人类可读审计日志与每日日报（含验证过的一键回滚）；
7. **独立红队与回归绿灯**：全部 Go 模块（无需 `pnpm`）`go vet` + `go test -race` 全绿、`check_repo.py`（普通与 `-O`，含导入 DAG / 单 SQLite 驱动 / Ring-0 守卫）全绿，且 `gpt-6.2-astra` 只读代码审计给出无阻断 `GO`。

---

## 7. 已锁定用户决策（Phase 1.5 收敛结论）

1. **Web 驾驶舱选型（已锁定）**：采用 **方案 `#1` 嵌入式 Thin SPA**（`apps/cockpit/` React 19 + `shadcn/ui` + `@assistant-ui/react` + `@xyflow/react` + `@xterm/xterm` 经 `packages/web/` `//go:embed` 编入 `ayinosd`，CI 用 build-tag stub 隔离 `pnpm`）；`ayin-paseo` 保持原封不动直至退役；
2. **外部生产护栏（已锁定）**：业务热更新/打包/审计流程全下沉项目级 Skill，内核只守住 **`asset_domain = external_prod` 零密钥入沙箱的无 LLM Broker + `external_prod_write` 强制 L2 四要素审批**；
3. **Ring-0 批准**：只读侧边栏/飞书深链打开 Forge 独立认证页，一键确认与本地 CLI 均按 §4 独立校验。
