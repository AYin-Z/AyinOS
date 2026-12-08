# RFC-0005：交互面、可二开驾驶舱 `Cockpit API`、实时预览与四档权限心流

- **状态**：`Draft`（Phase 1.5 详细架构设计冻结 · 待系统主人批注）
- **日期**：2026-12-08
- **关联共识**：`Q3`（双轨入口：多常驻参谋层 + 重工作直操与上行感知）、`Q11`（L0–L2/Ring-0 权限心流与恢复 `ayin-forge` 侧边栏一键批准）、`Q13`（v0.2 单机极瘦验收）、校内平台实战压测（多版本前端实时预览 + 外部受托生产环境最小护栏 + 基于成熟客户端二开）
- **前置依赖**：[RFC-0001 (v2)](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002 (v3)](RFC-0002-multi-orchestration-and-self-evolution.md) · [RFC-0003 (v4)](RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) · [飞书工程接入前置单](../guide/feishu-setup-guide.md)

---

## 1. 核心架构原则：Headless 引擎 + 统一 `Cockpit API` + 成熟客户端二开

AyinOS **绝不**从零手写一个庞大脆弱的自研 IDE 或全功能 Web 聊天套壳。主核 `ayinosd` 作为纯粹的 Headless 状态机与执行引擎，只向外暴露一套版本化、强类型的 **`Cockpit API`**；所有交互面（飞书、IDE 侧边栏、成熟 Web 驾驶舱二开、终端 CLI）都是无状态的“薄皮肤”，平等消费同一套实时真相源，彻底根治过去 `hermes-web-ui` / `hermes-dashboard` / `cloudcli` / `ayin-paseo` 各自维护一套状态、端口满天飞的架构债。

```text
  [手机/随身轻交互]        [主力重工作驾驶舱 (成熟架构二开)]           [终端与救火]
  飞书长连接 + CardKit    IDE 侧边栏 MCP App │ Web 驾驶舱(Paseo UI二开)  ayinos CLI
        │                         │                     │                  │
        └─────────────────────────┴──────────┬──────────┴──────────────────┘
                                             ▼  (Nginx + Authelia SSO / 127.0.0.1)
              ┌──────────────────────────────────────────────────────────┐
              │       ayinosd · Cockpit API & Preview Proxy Layer        │
              │  • REST /api/v1/*    对象树、黑板、审批、接管、进化日报  │
              │  • WS   /api/v1/ws   实时流(工具调用/DAG/PTY终端/水位)   │
              │  • HTTP /preview/<run_id>/  多版本前端实时反代(含HMR)    │
              └──────────────────────────────┬───────────────────────────┘
                                             ▼
                         axis (状态/权限/黑板) + vessel (执行/接管) + lens (指标)
```

---

## 2. 统一 `Cockpit API` 与实时交互契约

### 2.1 REST + WebSocket 核心端点（`127.0.0.1:8780` 仅环回监听）

| 能力域 | 端点 | 用途与安全语义 |
|---|---|---|
| **全景与对象树** | `GET /api/v1/matters`, `GET /api/v1/matters/{id}/tree`, `GET /api/v1/matters/{id}/blackboard` | 查看所有活跃/历史 `Matter`、嵌套 `Run` DAG、`Step` 状态与黑板摘要流 |
| **实时事件与终端流** | `WS /api/v1/stream?matter_id=...`（配 SSE 降级） | 低延迟推送 4 类事件：`step.delta`（工具/输出流）、`dag.node_state`（节点状态变化）、`approval.pending`（待批弹窗）、`lens.metrics`（费用/内存/Bandit 状态）；接管时复用 `WS /api/v1/runs/{id}/pty` 附着交互终端 |
| **重工作直操与双向接管** | `POST /api/v1/runs`（直建指定策略/执行器 Run）、`POST /api/v1/runs/{id}/attach`（人接管）、`POST /api/v1/matters/adopt`（交参谋接手）、`POST /api/v1/runs/{id}/handoff`（热切执行器）、`POST /api/v1/matters/{id}/override`（写 Tier-1 `human_override`） | 任何从驾驶舱/IDE/CLI 发起的直操动作均原子落库并写黑板最高优先级，所有常驻 Envoy 毫秒级同步感知 |
| **审批与回滚** | `GET /api/v1/approvals?state=pending`, `POST /api/v1/approvals/{id}/decide`, `POST /api/v1/evolutions/{id}/rollback` | 幂等处理 L1 撤销、L2/Ring-0 一键批准或驳回，强绑定 `approval_id + candidate_sha/action_digest` 防竞态与重放 |
| **系统与进化视图** | `GET /api/v1/lens/summary`, `GET /api/v1/evolutions/daily-digest`, `GET /api/v1/assets/nodes` | 展示 `AyinLink` 节点与子网跳板可达性、磁盘/RAM 水位、每日进化日报与 Astra 复盘报告 |

### 2.2 成熟驾驶舱与 IDE 客户端二开选型（拒绝造轮子）

按“轻交互 vs 重直驱”分轨，直接复用成熟生态并做极薄适配：
1. **IDE 侧边栏原生驾驶舱（主力日常编码直操面）**：
   - 以 **MCP App / 轻量 IDE 侧边栏面板**形态接入 `Cockpit API`，你在 Antigravity / VS Code / Cursor 编码时无需切窗口即可看到：当前 `Matter` 的 DAG 节点进度、黑板关键发现、待你一键批准的 L2 / Ring-0（含 `ayin-forge`）卡片，以及一键「我来接管 Worktree / 交给架构师收尾」按钮；
   - 底层代码编辑、Diff 审阅与终端直接复用 IDE 原生能力，零重复造轮子。
2. **独立 Web 驾驶舱（多机全局监控、DAG 编排与多版本看稿）**：
   - 基于成熟开源 Agent 工作台骨架（例如收编/二开现役 **`ayin-paseo` UI** 或极简 React + **React Flow** DAG 画布 + **xterm.js** 终端组件）构建独立静态前端，打包后由 `ayinosd` 同端口静态托管，经宿主机既有 **Nginx + Authelia SSO** 暴露，**零新增常驻 Node 后端进程**（直接省下旧 `hermes-web-ui` + `hermes-dashboard` + `cloudcli` ~1 GiB 内存）；
   - v0.2 先交付极瘦必选 4 视图：**① 活跃 Matter/DAG 与双向接管台；② 待审批/进化日报中心；③ 多版本 `/preview` 对比页；④ `lens` 费用/节点健康面板**。

### 2.3 多版本前端实时预览反代（`/preview/<run_id>/`）

直接承接“并行做出 2–3 版高质感前端优化方案实时看稿/给领导演示”的真实场景：
- **隔离启动与租约**：一线前端 `Worker` 在 `Tier S1` 沙箱 Worktree 内拉起 Vite/Next/静态预览服务，只能监听本机随机高端口 `127.0.0.1:<port>`，并向 `vessel` 登记临时预览租约（默认 `TTL = 2h`，闲置超时或 `Run` 归档自动杀进程释放端口与内存）；
- **Authelia 保护反代**：`ayinosd` 提供 `/preview/<run_id>/` 反向代理（完整透传 HTTP + WebSocket HMR），经宿主机 Nginx + Authelia 鉴权后，你在笔记本、手机或现场演示机上直接点开链接即可对比 3 版交互效果；
- **一键拍板收口**：预览页顶部挂极轻浮条「采纳此版本 / 提修改意见 / 丢弃」，点击后直接写入该 `Matter` 的 `human_override` 黑板，由 `Coordinator` 自动清理落选分支并推进选中版本合入。

---

## 3. 飞书轻交互面规范（长连接 + CardKit 2.0 + 多常驻 Envoy）

严格吸收 [飞书工程接入前置单](../guide/feishu-setup-guide.md) 的 6 条实盘平台约束，作为移动端与随身异步总控面：

1. **零公网暴露建连**：`ayinosd` 内嵌飞书 WebSocket 长连接客户端（复用并扩充 v0.1 `adapters/feishu/inbox.go`），主动向外建连同时接收 `im.message.receive_v1`、`im.message.reaction.created_v1` 与 `card.action.trigger`（停用旧版 `_v1` 防双发）；
2. **3 秒硬 ACK + 双层幂等**：收到事件立即按 `(tenant, event_id)` 与 `(tenant, message_id)` 去重并事务写入 `threads` / `scheduler_events`，**`< 500ms` 内返回 ACK/Toast**，所有模型推理与执行全部异步入队；
3. **CardKit 2.0 两阶段防坑渲染**：
   - **阶段 A（流式期）**：开启 `streaming_mode: true`，按 **`250–500ms` 节流窗口**合并刷新步骤进度正文（严禁逐 Token 调 API 烧配额；单卡 JSON 硬限 `≤ 28 KB` 留安全余量，超长正文自动转黑板链接）；
   - **阶段 B（完结/交互期）**：收到最终态或待审批门禁时，先显式关闭 `streaming_mode: false`，再渲染 L1 撤销 / L2 审批 / 热切按钮（绕开流式期间按钮回调不刷新的平台限制）；
4. **配额与防刷屏硬护栏**：按 **1 万次/月** 兜底硬账本记账（接近 80% 自动切精简摘要模式）；**严禁借飞书群消息做 Bot-to-Bot 编排**（全部多参谋协同都在 `axis` 内核完成，仅把最终发言按对应 Envoy 身份投递至同一 `thread_id`）；
5. **话题映射与表情微回执**：默认「一件事一话题（`root_message_id ↔ matter_id`）」；收到消息即回 `Typing` 表情，完成换 `DONE`，你对某条回复点 👎 立即触发 `lens` 负反馈信号并弹出纠错入口；
6. **外派隔离群边界（`Persona × TrustZone`）**：v0.2 先在独立测试企业/测试 App 跑通对内 4 位常驻参谋（秘书/项目经理/架构师/老师）；v0.3 为“外派版项目经理”单独启用已实名/企业认证的最小权限飞书 App，硬锁定 `trust_zone = external_group`，零个人记忆/日历/宿主机权限。

---

## 4. 四档权限心流（Q11）与 `ayin-forge` 侧边栏一键批准

| 权限档位 | 适用动作示例 | 执行心流 | 防误操作与安全锁 |
|---|---|---|---|
| **L0 · 零摩擦自动** | 全机只读检索、`ops.read.*` 诊断、沙箱内构建/单测、黑板摘要写入、外部生产只读拉日志/只读审计 | 静默自动执行，记入 `lens.db` | 受 `PolicyFloor` 与 `ScopedToken` 作用域硬约束 |
| **L1 · 可逆自动 + 留痕** | 隔离 Worktree 写代码、Ring-2 声明式 Skill/Bandit 灰度、可逆配置微调 | 先执行，成功汇总进每日日报（失败实时报）；卡片与驾驶舱附「一键撤销」 | 写前必须登记可逆回滚锚点（Git SHA / 配置快照） |
| **L2 · 执行前一键确认** | `Ops Surface` 宿主机真实写运维、对外发信/外部群外发、陌生外部仓库正式部署 `/srv/apps`、**外部受托生产环境写操作（见 §5）** | `Run` 挂起为 `waiting_gate`；在**飞书卡片 + IDE 侧边栏 + Web 驾驶舱**同步弹出结构化审批卡（点击「批准 / 驳回」一步生效） | 审批卡强绑定 `approval_id + action_digest + target_host/path + rollback_plan`；默认 TTL `30m` 过期自动失效；并发点击由服务端单写事务幂等去重 |
| **Ring-0 · 不可变核硬阻断 + 一键批准** | 修改 `AyinLink`、`axis` 内核状态机与权限核、最高法院验证核、`ayin-forge` 自身 | **严禁自动生效**；`ayin-forge` 跑完确定性全量测试与异构审计后，在 **IDE 侧边栏 MCP App（Forge Board）或飞书卡片**呈现变更摘要与「一键批准」按钮 | **正式按 Q11 恢复 `ayin-forge` 侧边栏一键批准**（v0.2 实施时解禁，同时保留 v0.1 全部安全底座：完整 40 位 `candidate_sha` 绑定、单父提交净树校验、`APP_ONLY_META` 仅人类 UI 可调用、拒绝任何 LLM 工具伪造批准） |

---

## 5. 外部受托生产环境最小内核护栏（架构 vs Skill 边界锁定）

针对“替学校/客户维护部署在外部内网服务器上的真实生产系统（前后端审计、热更新、大批量数据导入）”场景，确立清晰的 **「业务流程下沉 Skill × 内核只留两条防炸护栏」** 边界：

- **下沉为项目级 Skill（不污染 `ayinosd` 内核）**：具体项目的 Nginx/Tomcat/Docker 热更新步骤、无 VPN 时的离线构建打包清单、前端多版本构建命令、后端代码安全审计清单、业务数据库表结构迁移与回滚脚手架——全部写成声明式 `registry/skills/project-<name>/SKILL.md`，随项目演进随时迭代；
- **内核仅保留 2 条通用防炸护栏**：
  1. **护栏 1：`asset_domain = external_prod` 凭据物理隔离**：任何外部生产系统的 SSH 私钥、跳板凭据、生产 DB 账号统一收存在 `/srv/data/ayinos/secrets/external/<project>/`（`0600`），与个人主系统凭据物理隔离；常规 `S0/S1` 沙箱零可见，仅当 `Matter` 显式绑定该 `asset_domain` 且目标动作过审批后，才由 `vessel` 临时通过内存/单步通道注入；
  2. **护栏 2：`external_prod_write` 强制 L2 闸门**：对标记为 `external_prod` 的目标资产，只读审计/拉日志归 `L0/L1`；**任何写入动作（上传发布包、热更新、重启线上进程、写生产库）在 Stage 0 策略核强制抬升为 `L2`**，审批卡强制必填 4 要素（目标主机与网段 / 变更 Diff 或包 SHA-256 / 预检健康态 / 已验证回滚指令），防止任何 Agent 误触他人生产环境。

---

## 6. v0.2 MVP 可执行验收标准（DoD）

Phase 1.5 冻结并进入 v0.2 编码后，必须全部满足以下 **7 项硬验收判据** 才算 v0.2 交付完成（取代 v0.1 离线单元测试库形态）：

1. **真进程开机常驻**：`ayinosd` 作为独立 systemd 用户服务在 `ayin-server` 稳定运行（空载 RSS `< 150 MiB`），`axis.db` / `strata.db` / `lens.db` 物理分库 WAL 正常读写，断电/杀进程重启后活跃 `Matter/Run` 零丢态、零重发；
2. **五层底座与沙箱实跑**：Sentinel 本机代理（零明文 Key 下发，消费 `AyinLink` 逻辑出口）+ 统一本机 Streamable HTTP MCP Gateway + `Tier S0/S1`（`bwrap` + `cgroups v2` + `Coordinator → Worker` 暴露面裁剪）全链路跑通，越权读写密钥目录被 OS 级拒绝；
3. **双轨入口与双向接管实测**：① 4 位常驻 Envoy（秘书/项目经理/架构师/老师）可流畅对话并按需升格派发 `supervisor_dag`；② 实测 `ayinos attach`（人接管参谋 Run）与 `ayinos adopt`（人手干到一半交给参谋续跑）并验证 `human_override` 回流黑板；③ 实测 Codex ↔ DSH 检查点热切（旧 Token 毫秒级 `401`）；
4. **飞书真机闭环**：独立测试企业/测试 App WebSocket 长连接在线，实现测试群「一件事一话题」、CardKit 2.0 两阶段流式更新（`streaming_mode: false` 后挂交互按钮）与手机端一键审批 L2 动作；
5. **驾驶舱与 `/preview` 实时反代**：`Cockpit API`（REST + WS）+ 极简 Web 驾驶舱（Authelia 保护）与 IDE 侧边栏接入跑通，实测同时起 2 版前端 `/preview/<run_id>/` 在线预览并一键采纳清理；
6. **闭环 RSI 首条实证**：跑通至少 1 条真实 Ring-2 自进化（如 Skill 改进或 Bandit 路由权重调整），产出冻结 `EvolutionContract` → 灰度观察 → 无 LLM `SLOEvaluator` 裁决 → `/srv/data/ayinos/evolution-logs/` 人类可读审计日志与每日日报；
7. **独立红队与回归绿灯**：全部 Go 模块 `go vet` + `go test -race` 全绿、`check_repo.py`（普通与 `-O`）全绿，且 `gpt-6.2-astra` 只读代码审计给出无阻断 `GO`。

---

## 7. 待你批注确认的 3 个细节点

1. **Web 驾驶舱二开起点**：你是更倾向于**直接基于现役 `ayin-paseo` UI 改造对接 `Cockpit API`**（顺手收敛掉 Paseo 的独立维护成本），还是**从干净的轻量 React + React Flow + xterm.js 骨架薄写**（零 Paseo 历史包袱，仅做 4 个核心页面）？
2. **外部生产护栏颗粒度**：把外部项目部署/热更新/离线打包全下沉到项目级 Skill，内核只守住 **`asset_domain = external_prod` 凭据隔离 + `external_prod_write` 强制 L2 审批** 这两条，是否既足够安全又不会给日常开发添繁琐阻力？
3. **`ayin-forge` 侧边栏一键批准**：v0.2 实施时恢复 `ayin-forge` MCP App 侧边栏一键批准 Ring-0/受保护路径候选提交（仍保留完整 `candidate_sha` 绑定与 `APP_ONLY_META` 人类专属调用校验），是否符合你的心流预期？
