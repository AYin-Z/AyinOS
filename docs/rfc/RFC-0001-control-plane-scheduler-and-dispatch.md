# RFC-0001：宏观控制面、调度层与执行唤起协议

- **状态**：`Draft`（Phase 1.5 详细架构设计冻结 · 待系统主人批注）
- **日期**：2026-12-08
- **关联共识**：`Q1`（Go 单核持久化状态机）、`Q2`（五层对象树）、`Q3`（死规则 + 只读前台按需升级）、`Q4`（统一租约唤起 + 双物理执行器）、`Q6`（黑板句柄）、`Q11`（四档权限心流）、`Q13`（v0.2 极瘦全链路切片）
- **关联基线**：[ADR-0002](../adr/0002-architectural-principles-and-invariants.md) · [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) · [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) · 既有代码 [packages/axis/](../../packages/axis/README.md)

---

## 1. 设计目标与反目标

### 1.1 目标
1. **单一真相源与崩溃可恢复（Durable Execution）**：用单个 Go 守护进程 `ayinosd` + `axis.db`（SQLite WAL）持有全局控制流、租约、检查点、预算与外部副作用回执，宿主机重启或子进程崩溃后可从任意中断点确定性恢复，常驻内存目标 `≤ 80 MiB`。
2. **原生承载“日常交互 + 后台时间流 + 系统自进化”三类负载**：避免后台任务和自进化提案寄生在虚假聊天会话里。
3. **根治 v0.1 摩擦漂移**：把日常 L0/L1 高效直通流与高危 L2/Ring-0 严格门禁流在数据结构层面正式分档，保留既有的 `packages/axis` 事务与交接原语，不推翻重写。
4. **确定性护栏前置 + 单调防降级**：所有安全边界与资源锁在无 LLM 的 Go 内核层执行；任何模型只能向更高治理级别升格，无权降级。

### 1.2 非目标
- 不引入 Temporal / Dapr / Kafka / Redis 等外部常驻中间件。
- 不把多 Agent 具体编排算法写死在调度循环里（编排逻辑由 [RFC-0002](RFC-0002-multi-orchestration-and-self-evolution.md) 的可插拔 `Strategy` 承载）。
- 不负责修改 AyinOS 自身代码（该职责物理隔离在独立进程与独立库的带外 `ayin-forge`）。

---

## 2. `ayinosd` 进程拓扑与既有 `packages/axis` 继承关系

### 2.1 单进程模块化边界

```text
┌────────────────────────────────────────────────────────────────────────────┐
│                           ayinosd (Single Go Binary)                       │
│                                                                            │
│  [Ingress 适配层]  Feishu WS Long-Conn │ Authelia Web │ Chronos │ SystemEv │
│                                        ▼                                   │
│  [入口分发器 Task Router]  Stage 0: 0-LLM 硬规则锁下限 → Stage 1: 只读前台   │
│                                        ▼                                   │
│  [核心调度器 ayin-axis]    五层对象状态机 │ 5 级优先级队列 │ 4 类硬资源租约   │
│         │  (单一写协程串行写 axis.db WAL)        │                          │
│         ▼                                        ▼                          │
│  [编排策略运行时 (RFC-0002)]           [统一本机 MCP Gateway & Sentinel]     │
│  Strategy.OnEvent -> []Command         (按 Run 短期 Token 过滤工具与代理模型)│
│                                                  ▼                          │
│  [执行唤起层 ayin-vessel (Q4)]   InProcessThinRunner  │  SubprocessRunner   │
└────────────────────────────────────────────────────────────────────────────┘
         │                      │                      │
         ▼                      ▼                      ▼
     axis.db (WAL)         strata.db + CAS          lens.db (WAL)
```

- **单写协程纪律**：`axis.db` 由 Go 进程内唯一序列化写通道（或 `BEGIN IMMEDIATE` 短事务 + `_busy_timeout=5000` + `_synchronous=FULL`）独占写入，消除 SQLite 并发 `SQLITE_BUSY` 抖动。
- **物理分库铁律（继承 ADR-0005/0007）**：`axis.db`（控制与事务）、`strata.db`（记忆与 CAS 元数据）、`lens.db`（遥测与审计留痕）、`forge.db`（带外独立进程）保持物理四分库，长查询或满盘绝不卡死控制面审批写入。

### 2.2 与 v0.1 既有 `packages/axis` 的继承映射（不推翻已验证底座）

| 既有 v0.1 原语 | 文件位置 | 在新架构中的角色 | 演进方式 |
|---|---|---|---|
| `Action` / `Prepare` / `DispatchWithResult` / `ReconcileWithResult` / `RecoverUncertain` | [ledger.go](../../packages/axis/ledger.go), [dispatch.go](../../packages/axis/dispatch.go) | 五层模型最底层 **`Action`（外部副作用事务）** | **直接复用**，外键挂载 `step_id` / `matter_id` |
| `CreateSession` / `CheckWriter` / `BeginHandoff` / `InventoryHandoff` / `RevokeHandoff` / `TakeOver` | [handoff.go](../../packages/axis/handoff.go) | **检查点热切（Q8）与写权围栏（Epoch Fencing）** | **直接复用**，对接短期 Token 吊销 |
| `InitBudget` / `StartGatedRun` / `PassRunGate` / `Accept` | [run.go](../../packages/axis/run.go), [gate.go](../../packages/axis/gate.go), [completion.go](../../packages/axis/completion.go) | **预算冻结锁与高危发布门禁** | **保留为 `l2_gated` 档**；新增轻量 `l0_auto` / `l1_reversible` 路径避免日常对话走 5 门禁 |

---

## 3. 五层领域对象模型与 SQLite DDL 契约

### 3.1 对象层级与所有权划分

| 层级 | 实体 | 主键 / 生命周期 | 持有权（Single Owner） | 典型实例 |
|---|---|---|---|---|
| **L1 交互视图** | `Thread` | `thread_id`（UUIDv7） | 仅持有外部入口映射 `(channel, chat_id, ext_thread_id)` 与面向人类的消息投影；**不持有任务状态与预算** | 一个飞书话题、一个 Web 对话标签页 |
| **L2 事项与黑板** | `Matter` | `matter_id`（UUIDv7） | 持有**共享黑板（`blackboard_entries`）**、总预算上限、`TrustZone`、`domain`（`user.task` / `system.heal` / `system.evolution`）；可关联 `0..N` 个 `Thread` | “重构 vessel 模块”、“微信断链自愈”、“Skill-X 自进化提案” |
| **L3 编排实例** | `Run` | `run_id`（UUIDv7） | 绑定一种编排 `strategy`、治理档位 `governance_mode`、`parent_run_id`（支持任意树/DAG 嵌套）、持久化策略状态快照 `state_blob` 与检查点序号 | 单 Agent 响应、Supervisor DAG、智囊团讨论、正交审计子 Run |
| **L4 原子执行** | `Step` | `step_id`（UUIDv7） | 绑定一次具体 `DispatchEnvelope`、执行器类型（`in_process` / `codex` / `dsh` / `a2a`）、`ExecutionLease`、独立重试计数与产物句柄 | 调用一次轻循环、在 Worktree 跑一轮 Codex、跑一次 `go test -race` |
| **L5 副作用事务** | `Action` | `action_key` | 复用既有 `axis.Action`：参数哈希、幂等键、预算预留、`unknown` 回执对账与审批回执 | 发一条飞书卡片、写一条日历、合入一次 Git、改一次宿主机配置 |

### 3.2 `axis.db` 核心扩展 DDL（v0.2 增量表）

```sql
-- 1. 交互线程视图（纯入口路由映射）
CREATE TABLE threads (
    id              TEXT PRIMARY KEY,              -- UUIDv7
    channel         TEXT NOT NULL,                 -- 'feishu' | 'web' | 'cli'
    external_chat   TEXT NOT NULL DEFAULT '',      -- e.g. feishu chat_id
    external_thread TEXT NOT NULL DEFAULT '',      -- e.g. feishu thread_id (omt_xxx)
    trust_zone      TEXT NOT NULL DEFAULT 'owner', -- 'owner' | 'external_group' | 'untrusted'
    default_envoy   TEXT NOT NULL DEFAULT 'main',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE(channel, external_chat, external_thread)
);

-- 2. 长期事项与黑板容器（原生支持业务与自进化）
CREATE TABLE matters (
    id              TEXT PRIMARY KEY,              -- UUIDv7
    domain          TEXT NOT NULL,                 -- 'user.task' | 'system.heal' | 'system.evolution'
    title           TEXT NOT NULL,
    status          TEXT NOT NULL,                 -- 'open' | 'waiting_human' | 'paused' | 'done' | 'failed' | 'archived'
    trust_zone      TEXT NOT NULL,                 -- 继承且不可宽于创建源
    priority        INTEGER NOT NULL DEFAULT 10,   -- 数值越小优先级越高 (P0=0..P4=40)
    budget_limit    INTEGER NOT NULL DEFAULT 0,    -- 统一微元/Token 计价单位
    budget_spent    INTEGER NOT NULL DEFAULT 0,
    evolution_json  TEXT NOT NULL DEFAULT '',      -- 仅 system.evolution 填充不可变 EvolutionContract (RFC-0002)
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

-- Thread 与 Matter 多对多关联（支持单话题多事项 & 跨入口查同一事项）
CREATE TABLE thread_matters (
    thread_id       TEXT NOT NULL REFERENCES threads(id),
    matter_id       TEXT NOT NULL REFERENCES matters(id),
    pinned          INTEGER NOT NULL DEFAULT 0,
    linked_at       TEXT NOT NULL,
    PRIMARY KEY (thread_id, matter_id)
);

-- 3. 编排运行实例（支持 parent_run_id 嵌套与动态政体分档）
CREATE TABLE runs (
    id                TEXT PRIMARY KEY,            -- UUIDv7
    matter_id         TEXT NOT NULL REFERENCES matters(id),
    parent_run_id     TEXT REFERENCES runs(id),    -- 顶层 Run 为 NULL
    strategy          TEXT NOT NULL,               -- 'single_agent' | 'supervisor_dag' | 'envoy_group' | 'event_actor' | 'reflection_debate'
    governance_mode   TEXT NOT NULL,               -- 'l0_auto' | 'l1_reversible' | 'l2_confirm' | 'ring0_protected'
    policy_floor_json TEXT NOT NULL,               -- Stage 0 锁死的不可降级下限 (JSON)
    status            TEXT NOT NULL,               -- 'queued' | 'running' | 'waiting_children' | 'waiting_gate' | 'handoff' | 'succeeded' | 'failed' | 'canceled'
    state_blob        TEXT NOT NULL DEFAULT '{}',  -- Strategy 持久化私有状态快照
    checkpoint_seq    INTEGER NOT NULL DEFAULT 0,
    scopes_json       TEXT NOT NULL DEFAULT '[]',  -- 路径/资源作用域白名单
    budget_subcap     INTEGER NOT NULL DEFAULT 0,
    writer_epoch      INTEGER NOT NULL DEFAULT 1,  -- 每次热切严格递增，防旧执行器幽灵写入
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

-- 4. 原子执行步骤与租约
CREATE TABLE steps (
    id                TEXT PRIMARY KEY,            -- UUIDv7
    run_id            TEXT NOT NULL REFERENCES runs(id),
    seq               INTEGER NOT NULL,
    runner_kind       TEXT NOT NULL,               -- 'in_process' | 'codex' | 'dsh' | 'claude' | 'a2a' | 'deterministic_gate'
    model_id          TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL,               -- 'pending' | 'leased' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'canceled'
    envelope_hash     TEXT NOT NULL,               -- 不可变 DispatchEnvelope SHA-256
    token_jti         TEXT NOT NULL DEFAULT '',    -- 绑死本次 Step 的短期 MCP/Sentinel Token ID（退出/热切立吊销）
    attempt           INTEGER NOT NULL DEFAULT 1,
    summary_ref       TEXT NOT NULL DEFAULT '',    -- 产出的黑板条目 RefID
    error_code        TEXT NOT NULL DEFAULT '',
    started_at        TEXT NOT NULL DEFAULT '',
    finished_at       TEXT NOT NULL DEFAULT ''
);

-- 5. 执行租约与心跳（崩溃/孤儿进程回收依据）
CREATE TABLE leases (
    step_id           TEXT PRIMARY KEY REFERENCES steps(id),
    owner_node        TEXT NOT NULL DEFAULT 'ayin-server',
    runner_pid        INTEGER NOT NULL DEFAULT 0,  -- 子进程 PGID（进程内 Runner 为 0）
    acquired_at       TEXT NOT NULL,
    heartbeat_at      TEXT NOT NULL,
    expires_at        TEXT NOT NULL,
    revoked           INTEGER NOT NULL DEFAULT 0
);

-- 6. 排他资源锁与配额桶
CREATE TABLE resource_locks (
    resource_key      TEXT PRIMARY KEY,            -- e.g. 'worktree:/path', 'gpu:vram0', 'quota:feishu:2026-12'
    kind              TEXT NOT NULL,               -- 'exclusive' | 'quota'
    holder_run_id     TEXT NOT NULL DEFAULT '',
    quota_used        INTEGER NOT NULL DEFAULT 0,
    quota_limit       INTEGER NOT NULL DEFAULT 0,
    expires_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

-- 7. 持久化调度事件队列（单写者事件循环驱动源）
CREATE TABLE scheduler_events (
    seq               INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id          TEXT NOT NULL UNIQUE,        -- 幂等键
    kind              TEXT NOT NULL,               -- 'ingress.msg' | 'step.event' | 'gate.decision' | 'chronos.tick' | 'system.fault' | 'lease.expired'
    matter_id         TEXT NOT NULL DEFAULT '',
    run_id            TEXT NOT NULL DEFAULT '',
    priority          INTEGER NOT NULL DEFAULT 10,
    payload_json      TEXT NOT NULL,
    processed_at      TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL
);
CREATE INDEX idx_sched_pending ON scheduler_events(priority, seq) WHERE processed_at = '';
```

---

## 4. 入口分发器与单调防降级规则引擎（Q3）

当任意事件（飞书消息、Web 提交、`chronos` 触发、`env.system.*` 告警）进入 `ayinosd` 时，必须按严格两阶段顺序经过入口分发器：

### Stage 0：0-LLM 确定性策略下限引擎（Policy Floor）

在**任何 LLM 被调用之前**，Go 内核纯代码根据输入元信息计算出不可变结构体 `PolicyFloor`：

```go
type PolicyFloor struct {
    TrustZone         string   // "owner" | "external_group" | "untrusted"
    MinGovernance     string   // "l0_auto" < "l1_reversible" < "l2_confirm" < "ring0_protected"
    AllowedMCPTools   []string // 显式白名单（缺省拒绝）
    DeniedScopes      []string // 禁止触碰的路径或数据空间
    MandatoryAuditor  string   // "none" | "deterministic" | "orthogonal_llm"
    MaxStepBudget     int64
}
```

**强制规则表（首批固化规则）**：
1. `ingress.trust_zone == "external_group"` → 强制 `AllowedMCPTools` 仅含该群绑定的只读项目工具，**彻底剔除个人记忆 `strata:owner`、宿主机 `ops`、写代码与 `SpawnRun(write)` 工具**；
2. `event.kind == "system.fault.fatal"` → 直接路由至 **L1 无 LLM 反射弧**（确定性重启/回滚保险丝，不唤醒任何 LLM）；
3. `scopes` 命中受保护路径（`AyinLink` / `packages/axis` / `ops/scripts/check_repo.py` / `ops/ayin-forge` / `docs/specs`）→ 强制锁定 `MinGovernance = "ring0_protected"` + `MandatoryAuditor = "orthogonal_llm"`；
4. **单调防降级不变量（Monotonicity Invariant）**：后续任何前台 Envoy 派生子 `Run` 或编排策略切换，内核均校验 `child.Policy >= parent.PolicyFloor` 且 `child.AllowedTools ⊆ parent.AllowedTools`（或显式升级治理档位后经内核授与的受限写权）。**任何模型永远无权把硬规则锁定的治理级别降级。**

### Stage 1：默认只读轻量前台与结构性升格

- 常规主人请求过 Stage 0 后，**不走额外分类小模型**，直接交由 `default_envoy` 在 **`InProcessThinRunner`**（`single_agent` + `l0_auto`）中接手；
- **权责物理切分**：前台 Envoy 的默认短期 Token **只包含只读工具**（查日历、查记忆、读文件、查系统状态）+ 一个调度原语 `axis.spawn_run`；**它物理上没有写文件、改代码、发外网或动宿主机的工具**；
- **升格路径（双向触发）**：
  1. **主动升格**：前台查清现场后，需要改代码/多模块施工/智囊团讨论时，显式调用 `axis.spawn_run(strategy="supervisor_dag", scopes=[...], goal=...)` 由内核校验后派生子 `Run`；
  2. **内核强制升格**：任意子 `Run` 的同一 `Step` 连续失败 **2 次** → 内核自动将模型从默认主力（如 `gpt-6.2-sol`）升格为高推理审计模型（如 `gpt-6.2-astra`）或自动挂载正交审计子 `Run`；命中 L2 工具 → 暂停执行并向原 `Thread` 推送一键审批卡。

---

## 5. 调度主循环、优先级与四类硬资源租约

### 5.1 5 级优先级队列与防饥饿

| 优先级 | 值 | 负载类型 | 抢占语义 |
|---|---:|---|---|
| **P0** | `0` | L1 致命止血 / 自动回滚保险丝 | 立即抢占调度槽，允许暂停 P3/P4 |
| **P1** | `10` | 人类实时交互（飞书/Web 直接发话、热切指令） | 优先于所有后台任务 |
| **P2** | `20` | 人类点击审批后的恢复续跑、子 Run 完成唤醒 | 紧随实时交互 |
| **P3** | `30` | `ayin-chronos` 定时主动事务（日报、同步巡检） | 受并发上限约束 |
| **P4** | `40` | 后台整理、前沿研究雷达、非紧急自进化演练 | 仅在宿主机空闲且内存/Swap 安全水位内启动 |

*(防饥饿保护：P2/P3 任务在队列等待超过 10 分钟，有效调度权重每 5 分钟上浮 1 级，最高不超过 P1。)*

### 5.2 四类硬资源租约（`resource_locks`）

1. **`worktree:<repo>:<path_or_branch>`（互斥锁）**：同一时刻只允许 1 个活跃写 `Run` 持有同一 Worktree 或重叠写作用域，彻底消除并发修改冲突；
2. **`gpu:vram0`（16 GB VRAM 独占租约，落地 ADR-0004）**：按需拉起本地 LLM / Whisper / VLM 前必须拿到此锁；**租约释放或过期前，必须确认旧进程 PID 已退出且 `nvidia-smi` 显存回落至基线阈值以下**，否则拒绝交给下一个任务；
3. **`quota:feishu:<YYYY-MM>`（月配额硬桶）**：按 `10,000` 次/月保守兜底硬账本扣减（含流式刷卡合并与 P4 静默降级保护，80% 水位起停止非紧急推送）；
4. **`budget:matter:<matter_id>`（微元/Token 预算池）**：复用既有 `axis` 预算预留/结算机制；子 `Run` 的 `budget_subcap` 严格从父 `Matter` 余额切出，超支立即暂停并通知人类追加或终止。

### 5.3 崩溃恢复与孤儿回收（`ayinosd` 启动自愈）

`ayinosd` 每次启动完成 DB 打开后，**在开放外部 Ingress 之前**执行确定性恢复四步曲：
1. **扫 `leases WHERE revoked=0`**：检查本机 `runner_pid`（进程组 PGID）是否仍存活；若已死或 `expires_at < now`，立即标记 `revoked=1`、吊销对应 `token_jti`、并将该 `Step` 转入 `timed_out` 发回事件队列由对应 `Strategy` 决定重试或升格；若残留孤儿进程仍存活但租约已过期，向整个 `-PGID` 发 `SIGTERM` → 5 秒后 `SIGKILL` 干净收割；
2. **扫 `actions WHERE state='unknown'`**：调用既有 `axis.RecoverUncertain` 触发幂等回执对账，绝不盲目重发外部写入；
3. **扫 `runs WHERE status='handoff'`**：按既有 `axis.Handoff` 状态机检查是否停在撤销旧写权或接管前，幂等续完或回滚；
4. **扫 `resource_locks WHERE expires_at < now`**：清理过期互斥锁（`gpu:vram0` 须额外探测进程退出与显存回落后才释放）。

---

## 6. 调度层 → 执行层统一唤起协议（Q4）

### 6.1 不可变派发信封（`DispatchEnvelope`）

调度层绝不把原始数据库句柄或全局环境变量传给执行器，只签发如下不可变结构（序列化后计算 `envelope_hash` 落库）：

```go
type DispatchEnvelope struct {
    StepID          string            `json:"step_id"`
    RunID           string            `json:"run_id"`
    MatterID        string            `json:"matter_id"`
    WriterEpoch     int64             `json:"writer_epoch"`
    RunnerKind      string            `json:"runner_kind"`      // "in_process" | "codex" | "dsh" | "claude" | "a2a" | "deterministic_gate"
    ModelRoute      string            `json:"model_route"`      // 逻辑路由名，由 Sentinel 解析实际模型与出口
    SentinelURL     string            `json:"sentinel_url"`     // 本机代理地址 (127.0.0.1)
    MCPGatewayURL   string            `json:"mcp_gateway_url"`  // 统一本机 MCP Gateway 地址
    ScopedToken     string            `json:"-"`                // 仅经受限环境/内存注入，绝不落盘或入日志
    ContextPack     ContextPack       `json:"context_pack"`     // 0-LLM 拼装的目标 + 上游≤800字摘要 + 不可变句柄 (RFC-0002)
    SkillRefs       []string          `json:"skill_refs"`       // 本次需物化注入的声明式 Skill ID
    WorkspaceDir    string            `json:"workspace_dir"`    // 隔离 Worktree 或临时只读目录
    TimeoutSec      int               `json:"timeout_sec"`
    BudgetLimit     int64             `json:"budget_limit"`
    AllowedTools    []string          `json:"allowed_tools"`    // 与 ScopedToken 服务端策略双向对齐
}
```

### 6.2 统一流式事件协议（`ExecutionEvent`，NDJSON）

无论底层是进程内轻循环还是独立子进程（Codex / DSH / Claude / 远端 A2A），Adapter 必须将输出归一化为 **7 种标准事件**：

| `event_type` | 方向 / 含义 | 关键载荷字段 | 内核处理动作 |
|---|---|---|---|
| `started` | Runner 已启动并绑定租约 | `runner_pid`, `started_at` | 写入 `leases` 表，激活心跳倒计时 |
| `heartbeat` | 存活续租（每 10s） | `rss_kib`, `elapsed_ms` | 顺延 `leases.expires_at`（默认 +30s） |
| `progress` | 面向人类/看板的阶段性文本或流式增量 | `stage`, `delta_text`, `pct` | 经节流合并器（250–500ms）刷向飞书 CardKit / Web SSE |
| `tool_call` | 记录工具调用起止与脱敏摘要 | `tool_name`, `duration_ms`, `ok`, `trace_ref` | 写入 `lens.db` 遥测留痕 |
| `artifact` | 产出新黑板数据实体 | `kind`, `uri`, `sha256`, `summary` | 落盘 `blackboard_entries` 返回不可变 `RefID` |
| `approval_needed` | 命中 L2 / Ring-0 门禁请求人工确认 | `action_key`, `risk_level`, `preview`, `candidate_sha` | 暂停 `Run` 至 `waiting_gate`，推送一键审批卡 |
| `terminal` | 执行结束（成功 / 失败 / 超时 / 取消） | `outcome`, `summary(<=800字)`, `usage_tokens`, `exit_code`, `error_code` | **立即吊销 `ScopedToken`**，回收进程组，写入 `scheduler_events` 唤醒 `Strategy.OnEvent` |

### 6.3 双物理执行器实现边界

1. **`InProcessThinRunner`（轻活，1–3 秒）**：
   - 运行在 `ayinosd` 同进程 goroutine 内，直接以 `ScopedToken` 调用本机 Sentinel（OpenAI/Anthropic 兼容 HTTP）与本机 MCP Gateway（内存直调，零网络开销）；
   - 硬限制：单次 `Step` 最多 `6` 轮工具调用、超时 `60s`，仅用于只读前台、智囊团发言与轻量摘要，**严禁执行任意本机 Shell 命令**。
2. **`SubprocessHarnessRunner`（重活，1–30 分钟）**：
   - 使用 `SysProcAttr{Setpgid: true}` 在独立进程组拉起 `codex` / `dsh` / `claude` / 确定性验证脚本；
   - 运行目录挂载于隔离临时沙箱或已持锁的 Git Worktree，动态生成只包含本机 `SentinelURL + MCPGatewayURL + ScopedToken` 与选中 `SkillRefs` 的隔离配置；
   - 取消、热切或超时发生时：① 先在服务端吊销 `ScopedToken`（毫秒级断权），② 向 `-PGID` 发 `SIGTERM` → 5 秒兜底 `SIGKILL`，③ 扫描工作树脏文件生成交接哈希。

---

## 7. `ayin-chronos` 时间流事件接入契约

`ayin-chronos` 作为 `ayinosd` 内嵌的极轻定时与信号监听器，**严禁直接执行任何外部副作用或直接调用模型**；它只负责将 4 类驱动信号转化为带幂等 `event_id` 的 `scheduler_events` 写入 `axis.db`：
1. **语义静默窗（`debounced_window`）**：同类高频感知事件（如连续微信/录音片段）合并静默 N 秒后投递一条批处理事件；
2. **周期节律（`rhythmic_pulse`）**：替代宿主机旧 Hermes cron 的确定性定时触发（日报、体检、前沿研究雷达）；
3. **截止期势能（`deadline_pressure`）**：基于 `Matter` 截止期动态提升调度优先级；
4. **状态漂移检测（`drift_trigger`）**：监听 `env.system.*`（如采集断链、服务异常、Swap/磁盘越线）投递 `system.heal` 或 `system.evolution` 事项。

---

## 8. v0.2 必建范围 vs v0.3+ 预留位

| 能力项 | v0.2（单机极瘦开机可用） | v0.3+（按实证扩容） |
|---|---|---|
| `ayinosd` + `axis.db` 7 张新表 + 崩溃恢复 | **必建** | 性能调优与分片归档 |
| Stage 0 硬规则引擎 + 只读前台 Envoy | **必建** | 复杂多外派群细粒度策略 |
| `InProcessThinRunner` + `SubprocessHarnessRunner`（`codex` + `dsh`） | **必建** | `claude` / `hermes-acp` / 远端 `ayin-node` |
| `worktree` 锁 + `quota:feishu` 桶 + `budget` 池 | **必建** | `gpu:vram0` 实机显存租约接管 `basalt`/Whisper |
| `ayin-chronos` 周期节律 + 漂移触发（供自进化闭环） | **最小版必建** | 语义静默窗 + 截止期势能 + 迁出 16 个旧 Hermes cron |

---

## 9. 待你批注确认的 4 个细节点

1. **进程内轻循环（`InProcessThinRunner`）单步工具轮次与超时上限**：初定最多 `6` 轮工具调用 / `60s` 超时，超出提示升级派单；是否符合你对“轻对话秒回、重活不卡前台”的体感？
2. **宿主机内存/Swap 准入水位**：调度器对 `P4` 后台任务（整理、研究雷达、非紧急自进化）默认在 `MemAvailable < 4 GiB` 或磁盘 `> 83%` 时自动暂停派发，是否合理？
3. **单写协程 vs SQLite 短事务并发**：`axis.db` 明确采用单进程单写协程序列化（读走 WAL 并发只读连接池），你是否认可这一极简无锁并发模型？
4. **命名确认**：主控守护进程二进制暂定名 `ayinosd`（命令客户端 `ayinos`），与带外维护工具 `ayin-forge` 物理区分；是否有更偏好的命名？
