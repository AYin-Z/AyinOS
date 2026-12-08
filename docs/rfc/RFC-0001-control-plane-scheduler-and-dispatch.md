# RFC-0001：宏观控制面、调度层与执行唤起协议

- **状态**：`Converged (v3)`（Phase 1.5 冻结基线：已吸收全部 P0/P1 红队修补、`ADR-0008` 二维正交 `EgressClass ⊥ SpaceACL` 与权威 IAM 落 `axis.db`、`ADR-0009` 倒置四层 DAG 与纯 Go `modernc.org/sqlite`、`DomainClock` 物理隔离评测与单调污点护栏）
- **日期**：2026-12-08
- **关联共识**：`Q1`（Go 单核持久化状态机）、`Q2`（五层对象树）、`Q3`（死规则 + 只读前台按需升级）、`Q4`（统一租约唤起 + 双物理执行器）、`Q6`（黑板句柄）、`Q11`（四档权限心流）、`Q13`（v0.2 极瘦全链路切片）
- **关联基线**：[ADR-0002](../adr/0002-architectural-principles-and-invariants.md) · [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) · [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) · [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) · 既有代码 [packages/axis/](../../packages/axis/README.md)

---

## 1. 设计目标与反目标

### 1.1 目标
1. **单一真相源与崩溃可恢复（Durable Execution）**：用单个静态 Go 守护进程 `ayinosd`（全工作区统一纯 Go `modernc.org/sqlite`、`CGO_ENABLED=0`，见 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md)）+ `axis.db`（SQLite WAL）持有全局控制流、权威 IAM（`SpaceACL`）、租约、检查点、预算与外部副作用回执，宿主机重启或子进程崩溃后可从任意中断点确定性恢复；**核心常驻内存目标 `≤ 80 MiB`，v0.2 全链路空转 DoD 验收上限 `< 150 MiB`**。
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
│                    (ephemeral --data-dir 实例额外支持 Eval Ingress)         │
│                                        ▼                                   │
│  [入口分发器 Task Router]  Stage 0: 0-LLM 硬规则锁下限 → Stage 1: 只读前台   │
│                                        ▼                                   │
│  [核心调度器 ayin-axis]    五层对象状态机 │ 权威 IAM │ 5 级队列 │ 4 类租约   │
│         │  (单一写协程串行写 axis.db WAL · Tier-1 零内部依赖 Go 叶子)        │
│         ▼                                        ▼                          │
│  [编排策略运行时 (RFC-0002)]           [统一本机 MCP Gateway & Sentinel]     │
│  Strategy.OnEvent -> []Command         (服务端 ScopedToken 绑定出境与空间)   │
│                                                  ▼                          │
│  [执行唤起层 ayin-vessel (Q4)]   InProcessThinRunner  │  SubprocessRunner   │
└────────────────────────────────────────────────────────────────────────────┘
         │                          │                          │
         ▼                          ▼                          ▼
   axis.db (WAL+IAM)   strata-user.db / strata-system.db   lens.db (WAL)
```

- **SQLite 连接契约**：沿用 [Strata 开库方式](../../packages/strata/open.go)，modernc DSN 重复传 `_pragma=busy_timeout(5000)`、`_pragma=synchronous(FULL)`、`_pragma=foreign_keys(ON)`，写连接设 `_txlock=immediate`。初始化先限时重试启用 WAL。对每条物理连接（含读池及重连）回读 journal_mode=wal、busy_timeout=5000、synchronous=2、foreign_keys=1，失败即弃连接。Axis 独占写队列串行提交短事务；CI 在纯 Go 发布产物实跑 FTS5 及带旧库的恢复样例。
- **物理分库铁律（继承 ADR-0005/0007/0008）**：`axis.db`（控制、事务与**唯一权威 IAM `spaces/space_edges/space_grants`**）、`strata-user.db` 与 `strata-system.db`（用户/系统物理分库记忆仓 + CAS）、`lens.db`（遥测与审计留痕）、`forge.db`（带外独立进程）保持物理隔离，需另给共享根盘上的控制账本和 WAL 预留峰值空间。
- **倒置依赖与零兄弟依赖叶子（[ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md)）**：`packages/axis` 作为 Tier-1 零内部依赖 Go 叶子模块，统一定义 `DomainClock`、`OrchestrationStrategy`、`ContextPackAssembler`、`HandoffPackBuilder`、`HarnessAdapter`、`MemoryBackend`、`RouterPolicy`、`SLOEvaluator` 核心接口，由 `packages/vessel`（Tier 2）与外部插件实现，彻底消除 `axis ↔ vessel` 循环依赖。
- **双时钟正交契约（防虚拟快进误杀子进程）**：
  - **`DomainClock`**（依赖注入，领域逻辑严禁裸调 `time.Now()`）：驱动 `ayin-chronos` 节律、RSI 灰度观察窗、`evolution_lessons` 冷却期、Bandit 聚合、记忆衰减及评测模式下的 UUIDv7 生成；
  - **`RuntimeMonotonicClock`**（真实 OS 单调时钟）：专用于真实子进程 `leases` 心跳超时、`SIGTERM → 5s SIGKILL` 宽限、HTTP/SQLite I/O 超时，确保快进 `DomainClock` 永不误杀活跃子进程。
- **实例启动契约**：在打开任何数据库、加载密钥或连接服务之前解析并锁定 `prod|eval|demo|private-bench` profile，拒绝冲突参数。Eval/Demo 启动器以独立 OS 身份/命名空间创建私有空目录（0700），分配私有 runtime、UDS 和独立端口，清空继承环境凭据，只挂只读合成夹具。通过挂载与网络命名空间屏蔽生产 DB、密钥、Forge、Ops、生产 UDS 和服务发现；拒绝目录别名、旧目录、生产资源引用及端点冲突。离线 Demo 锁定 Cassette 回放并断网，缺录制或未命中即失败。验收含 prod 与 eval 同时启动。
- **`private-bench`（仅限 MemOS 切流 S2 盲评）**：用独立只读进程挂载经授权、已定级的冻结私有快照与只读 50 题黄金集，核对两者版本及摘要。沿用非生产实例的身份、凭据和命名空间隔离。只在内存计算，经本地只读结果通道返回指标。生产库、Forge、Ops 均无写入路径，禁用外部动作、录制及遥测外发。唯一推理出口为本机 GPU 或 ADR-0008 签审的 `official_compliant_direct` 直连 API。逐题按题目与实际召回材料的最高 `egress_rank` 校验目的地，rank 3 仅本机 GPU，缺许可或可用合规端点即停。

### 2.2 与 v0.1 既有 `packages/axis` 的继承映射（不推翻已验证底座）

| 既有 v0.1 原语 | 文件位置 | 在新架构中的角色 | 演进方式 |
|---|---|---|---|
| `Action` / `Prepare` / `DispatchWithResult` / `ReconcileWithResult` / `RecoverUncertain` | [ledger.go](../../packages/axis/ledger.go), [dispatch.go](../../packages/axis/dispatch.go) | 五层模型最底层 **`Action`（外部副作用事务）** | **直接复用**，外键挂载 `step_id` / `matter_id` |
| `CreateSession` / `CheckWriter` / `BeginHandoff` / `InventoryHandoff` / `RevokeHandoff` / `TakeOver` | [handoff.go](../../packages/axis/handoff.go) | **检查点热切（Q8）与写权围栏（Epoch Fencing）** | **直接复用**，对接短期 Token 吊销 |
| `InitBudget` / `StartGatedRun` / `PassRunGate` / `Accept` | [run.go](../../packages/axis/run.go), [gate.go](../../packages/axis/gate.go), [completion.go](../../packages/axis/completion.go) | **预算冻结锁与高危发布门禁** | **保留为 `l2_confirm` 档**；新增轻量 `l0_auto` / `l1_reversible` 路径避免日常对话走 5 门禁 |

---

## 3. 五层领域对象模型与 SQLite DDL 契约

### 3.1 对象层级与所有权划分

| 层级 | 实体 | 主键 / 生命周期 | 持有权（Single Owner） | 典型实例 |
|---|---|---|---|---|
| **L1 交互视图** | `Thread` | `thread_id`（UUIDv7） | 仅持有外部入口映射 `(channel, chat_id, ext_thread_id)` 与面向人类的消息投影；**不持有任务状态与预算** | 一个飞书话题、一个 Web 对话标签页 |
| **L2 事项与黑板** | `Matter` | `matter_id`（UUIDv7） | 持有**共享黑板（`blackboard_entries`）**、双维预算上限（微美元 + Token）、`space_id`/`max_egress_cap`/`asset_domain`、`domain`（`user.task` / `system.heal` / `system.evolution` / 隔离实例专用 `eval.benchmark`）；可关联 `0..N` 个 `Thread` | “重构 vessel 模块”、“微信断链自愈”、“Skill-X 自进化提案” |
| **L3 编排实例** | `Run` | `run_id`（UUIDv7） | 绑定一种编排 `strategy`、治理档位 `governance_mode`、`parent_run_id`（支持任意树/DAG 嵌套）、持久化策略状态快照 `state_blob` 与检查点序号 | 单 Agent 响应、Supervisor DAG、智囊团讨论、正交审计子 Run |
| **L4 原子执行** | `Step` | `step_id`（UUIDv7） | 绑定一次具体 `DispatchEnvelope`、执行器类型（`in_process` / `codex` / `dsh` / `a2a`）、`ExecutionLease`、独立重试计数与产物句柄 | 调用一次轻循环、在 Worktree 跑一轮 Codex、跑一次 `go test -race` |
| **L5 副作用事务** | `Action` | `action_key` | 复用既有 `axis.Action`：参数哈希、幂等键、预算预留、`unknown` 回执对账与审批回执 | 发一条飞书卡片、写一条日历、合入一次 Git、改一次宿主机配置 |

### 3.2 `axis.db` 核心扩展 DDL（v0.2 增量表）

下列为目标结构。v0.1 已有 `runs(id,task,state,reserved)`，以及引用原 Run ID 的门禁、动作和预算。升级先做一致备份并关闭派发，在单个版本化迁移事务中建立新表与 `runs_new`，保留原四列和原 ID，按原 task 映射 Matter；无确证的历史空间使用隔离空间、无 grant、污点 3。保留每笔预留和终态回执，未终结的旧状态须先恢复对账，禁止自动重派。按 SQLite 重建表流程在独占连接临时停用外键检查，复制、换名、恢复索引和触发器，提交前核对行数、预算合计、门禁与回执，运行 `foreign_key_check` 并原子推进 `user_version`，失败回滚，重新启用外键。迁移器识别已完成版本；携历史 Run、审批及 unknown 动作的旧库须两次启动结果一致。旧入口统一经新版账本写入，事务同时维护原四列、预算和新版 Run。未知旧状态保持封锁，升级失败从一致备份恢复。

撤权先按 ADR-0008 §2.1 在挂载围栏内同步终止受影响的 S1 Step 并拆除挂载命名空间，再在 IAM 变更事务中递增全局 `grant_epoch`，每次交付按 ADR-0008 §2.1 复核。角色按操作显式匹配：read_summary 仅读已清关摘要，read_full 可读正文，write、curate、admin 分别授权写入、纠错和管理，不隐含跨空间读取。external 空间仅接收 rank 0 且显式获写授权的已发布内容或本空间输入。父→子 `includes_readonly` 仅允许显式包含范围的读取，无反向授权，不传写/管理，取各上限交集；strict 子空间需显式授权。`kind='eval'` 仅隔离 eval profile 可创建/打开；Demo 使用专属合成空间。未知入口默认 cap 0 且无 grant，拒绝交付（rank 0 本身不授予读取权）。

```sql
-- 0. 权威 IAM / SpaceACL（ADR-0008：axis.db 为唯一真源，不设多余 allow_cross_egress 字段）
CREATE TABLE iam_revision (
    singleton INTEGER PRIMARY KEY CHECK(singleton=1),
    grant_epoch INTEGER NOT NULL CHECK(grant_epoch>=0)
);
INSERT INTO iam_revision VALUES(1,0);

CREATE TABLE spaces (
    space_id            TEXT PRIMARY KEY,          -- 'owner:personal' | 'social:friend:<slug>' | 'project:<slug>' | 'research:<slug>' | 'external:<slug>' | 'system:<slug>'
    kind                TEXT NOT NULL CHECK(kind IN ('owner','social_friend','project','research','external','system','eval')),
    display_name        TEXT NOT NULL,
    default_egress      INTEGER NOT NULL CHECK(typeof(default_egress)='integer' AND default_egress IN (0,1,2,3)),
    max_allowed_egress  INTEGER NOT NULL CHECK(typeof(max_allowed_egress)='integer' AND max_allowed_egress IN (0,1,2,3)),
    isolation_mode      TEXT NOT NULL DEFAULT 'strict' CHECK(isolation_mode IN ('strict','inherit_parent')),
    created_at          TEXT NOT NULL,
    archived_at         TEXT,
    CHECK(default_egress <= max_allowed_egress),
    CHECK(kind != 'external' OR max_allowed_egress = 0)
);

-- 严格向下继承边（父授权覆盖子空间，绝不允许子 Worker 向上提权；写入时检查无环且深度 <= 4）
CREATE TABLE space_edges (
    parent_space_id     TEXT NOT NULL REFERENCES spaces(space_id),
    child_space_id      TEXT NOT NULL REFERENCES spaces(space_id),
    edge_kind           TEXT NOT NULL CHECK(edge_kind IN ('subspace_of','includes_readonly')),
    max_egress_cap      INTEGER NOT NULL CHECK(typeof(max_egress_cap)='integer' AND max_egress_cap IN (0,1,2,3)),
    PRIMARY KEY (parent_space_id, child_space_id),
    CHECK (parent_space_id != child_space_id)
);

-- 主体到空间显式授权（降密只能通过人类 L2 签发的 DeclassificationEnvelope，不设跨级放行开关）
CREATE TABLE space_grants (
    grant_id            TEXT PRIMARY KEY,
    principal_id        TEXT NOT NULL,             -- 'owner:ayin' | 'envoy:<id>' | 'run:<id>' | 'group:<surface_id>'
    space_id            TEXT NOT NULL REFERENCES spaces(space_id),
    role                TEXT NOT NULL CHECK(role IN ('read_summary','read_full','write','curate','admin')),
    max_egress_cap      INTEGER NOT NULL CHECK(typeof(max_egress_cap)='integer' AND max_egress_cap IN (0,1,2,3)),
    granted_by          TEXT NOT NULL,
    granted_at          TEXT NOT NULL,
    expires_at          TEXT,
    revoked_at          TEXT
);
CREATE INDEX idx_space_grants_principal ON space_grants(principal_id, revoked_at);

-- 1. 交互线程视图（纯入口路由映射）
CREATE TABLE threads (
    id              TEXT PRIMARY KEY,              -- UUIDv7
    channel         TEXT NOT NULL,                 -- 'feishu' | 'web' | 'cli' | 'eval' (仅隔离评测实例)
    external_chat   TEXT NOT NULL DEFAULT '',      -- e.g. feishu chat_id
    external_thread TEXT NOT NULL DEFAULT '',      -- 飞书统一键: thread_id || root_message_id || message_id
    surface_cap     INTEGER NOT NULL DEFAULT 0 CHECK(typeof(surface_cap)='integer' AND surface_cap IN (0,1,2,3)),
    default_envoy   TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    UNIQUE(channel, external_chat, external_thread)
);

-- 2. 长期事项与黑板容器（原生支持业务、自进化与隔离评测）
CREATE TABLE matters (
    id                    TEXT PRIMARY KEY,        -- UUIDv7
    domain                TEXT NOT NULL,           -- 'user.task' | 'system.heal' | 'system.evolution' | 'eval.benchmark'
    title                 TEXT NOT NULL,
    status                TEXT NOT NULL,           -- 'open' | 'waiting_human' | 'paused' | 'done' | 'failed' | 'archived'
    space_id              TEXT NOT NULL REFERENCES spaces(space_id),
    max_egress_cap        INTEGER NOT NULL CHECK(typeof(max_egress_cap)='integer' AND max_egress_cap IN (0,1,2,3)),
    asset_domain          TEXT NOT NULL DEFAULT 'personal' CHECK(asset_domain IN ('personal','local_host','external_prod')),
    priority              INTEGER NOT NULL DEFAULT 10, -- 数值越小优先级越高 (P0=0..P4=40)
    budget_limit_microusd INTEGER NOT NULL DEFAULT 0,  -- 费用上限（微美元，1 USD = 1_000_000）
    budget_spent_microusd INTEGER NOT NULL DEFAULT 0,
    token_limit           INTEGER NOT NULL DEFAULT 0,  -- Token 上限（独立于费用计价）
    token_spent           INTEGER NOT NULL DEFAULT 0,
    evolution_json        TEXT NOT NULL DEFAULT '',    -- 仅 system.evolution 填充不可变 EvolutionContract (RFC-0002)
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL
);

-- Thread 与 Matter 多对多关联（支持单话题多事项 & 跨入口查同一事项）
CREATE TABLE thread_matters (
    thread_id       TEXT NOT NULL REFERENCES threads(id),
    matter_id       TEXT NOT NULL REFERENCES matters(id),
    pinned          INTEGER NOT NULL DEFAULT 0,
    linked_at       TEXT NOT NULL,
    PRIMARY KEY (thread_id, matter_id)
);

-- 3. 编排运行实例（支持 parent_run_id 嵌套、单调污点高水位与可复现实验标签）
CREATE TABLE runs (
    id                     TEXT PRIMARY KEY,       -- UUIDv7
    task                   TEXT NOT NULL REFERENCES tasks(id),
    state                  TEXT NOT NULL,           -- v0.1 账本状态
    reserved               INTEGER NOT NULL,        -- v0.1 预算预留
    matter_id              TEXT NOT NULL REFERENCES matters(id),
    parent_run_id          TEXT REFERENCES runs(id), -- 顶层 Run 为 NULL
    strategy               TEXT NOT NULL,          -- 'single_agent' | 'supervisor_dag' | 'envoy_group' | 'event_actor' | 'reflection_debate'
    governance_mode        TEXT NOT NULL,          -- 'l0_auto' | 'l1_reversible' | 'l2_confirm' | 'ring0_protected'
    policy_floor_json      TEXT NOT NULL,          -- Stage 0 锁死的不可降级下限 (JSON)
    status                 TEXT NOT NULL,          -- 'queued' | 'running' | 'waiting_children' | 'waiting_gate' | 'handoff' | 'succeeded' | 'failed' | 'canceled'
    state_blob             TEXT NOT NULL DEFAULT '{}', -- Strategy 持久化私有状态快照
    checkpoint_seq         INTEGER NOT NULL DEFAULT 0,
    scopes_json            TEXT NOT NULL DEFAULT '[]', -- 路径/资源作用域白名单
    space_grants_json      TEXT NOT NULL DEFAULT '[]', -- 窄化后的空间授权快照
    taint_egress_rank      INTEGER NOT NULL DEFAULT 0 CHECK(typeof(taint_egress_rank)='integer' AND taint_egress_rank IN (0,1,2,3)), -- 单调高水位污点，热切/升格严禁降级外泄
    budget_subcap_microusd INTEGER NOT NULL DEFAULT 0,
    token_subcap           INTEGER NOT NULL DEFAULT 0,
    writer_epoch           INTEGER NOT NULL DEFAULT 1, -- 每次热切严格递增，防旧执行器幽灵写入
    experiment_id          TEXT,                   -- 可空：基准评测实验 ID（同步落 lens.db）
    treatment_arm          TEXT,                   -- 可空：对照/处理臂标签
    seed                   INTEGER,                -- 可空：确定性随机种子
    epoch_idx              INTEGER,                -- 可空：多纪元纵向实验序号
    created_at             TEXT NOT NULL,
    updated_at             TEXT NOT NULL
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

-- 5. DispatchStep 先提交 state='reserved'。subprocess 以 step_id/attempt 确定性预分配 cgroup_path，
--    started 前 PID/start ticks 为空。in_process 以 boot_id + owner_instance_id 标识 S0 宿主。
CREATE TABLE leases (
    step_id           TEXT PRIMARY KEY REFERENCES steps(id),
    owner_node        TEXT NOT NULL DEFAULT 'ayin-server',
    boot_id           TEXT NOT NULL,
    kind              TEXT NOT NULL CHECK(kind IN ('subprocess','in_process')),
    state             TEXT NOT NULL CHECK(state IN ('reserved','running','released')),
    owner_instance_id TEXT NOT NULL,                -- ayinosd 每次进程启动分配的新身份
    runner_pid        INTEGER,
    process_start_ticks INTEGER,
    attempt           INTEGER NOT NULL,             -- 与 steps.attempt 同代
    cgroup_path       TEXT UNIQUE,                  -- subprocess 在派发事务预留，S0 为 NULL
    heartbeat_mono_ns INTEGER NOT NULL,             -- reserved 时初始化为预留时刻
    deadline_mono_ns  INTEGER NOT NULL,             -- 同 boot 内先约束启动时间，running 后按心跳续期
    acquired_at       TEXT NOT NULL,                -- 墙钟仅供审计
    revoked           INTEGER NOT NULL DEFAULT 0,   -- 吊销执行权可早于清理完成
    CHECK((kind='in_process' AND cgroup_path IS NULL
                             AND runner_pid IS NULL AND process_start_ticks IS NULL)
       OR (kind='subprocess' AND cgroup_path IS NOT NULL
           AND (runner_pid IS NULL) = (process_start_ticks IS NULL)
           AND (state!='reserved' OR runner_pid IS NULL)
           AND (state!='running' OR runner_pid IS NOT NULL)))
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

## 4. 双轨入口、多常驻 Envoy 交互层与下层直操上行感知（Q3 & 批注修订）

> **交互范式定位（“多身份参谋层 + 直操工作台”双层共脊）**：类似把“日常个人助理层”与“重度工程工作台”融合为同源双轨——但上层不是单一聊天框，而是**由多个轻量声明式常驻身份构成的参谋层（Envoy Layer）**；下层则是可直接操盘编排器与解耦手脚的重工作驾驶舱；**上下层共享同一根 `axis` 事件脊柱与 `Matter` 黑板，任何下层直操都会实时回流被上层主脑感知，绝不意图割裂**。

### 4.1 两种一级交互模式（均过 Stage 0 安全底线）

1. **对话式多常驻参谋层（Conversational Multi-Envoy Layer · 飞书 / 轻 Web）**：
   - 注册在 `registry/envoys/*.yaml` 中的**多个极轻声明式常驻身份**（零独立重进程，统一建模为 **`Persona × SurfaceCap × SpaceACL`**，共用同一 `ayinosd` 内核与黑板）：
     - **秘书 / 总控 Envoy**：日常日程、提醒、快问快答、跨事项汇总与兜底分流；
     - **项目经理 Envoy**：长周期 `Matter` 跟踪、里程碑、阻塞项与多任务推进；
     - **架构师 Envoy**：系统设计、RFC/ADR 审定、工程 DAG 规划与技术评审；
     - **老师 / 研学导师 Envoy**：深度原理拆解、论文研读、概念对齐与学习复盘；
     - **外派硬隔离 Envoy**：拉入外部团队群的独立最小权限 App，物理隔离个人记忆与密钥。
   - 你可直接对接任一常驻身份（飞书独立单聊 / `@` 提及 / 话题群多身份讨论）；常规主人请求过 Stage 0 后，**不走额外分类小模型**，由目标 Envoy 在 `InProcessThinRunner` 直接响应。前台默认 Token **只有只读工具 + `axis.spawn_run` 原语**，查事直出、写代码或重任务结构性必须 `SpawnRun` 升格。
2. **重工作直操层（Direct-Drive Workbench · Web 驾驶舱 / CLI）**：
   - 人类作为总架构师**可直接越过参谋层，直接对接编排器与执行层**：
     - 手动选择编排策略（`single_agent` / `supervisor_dag` / `reflection_debate`）并自由拼装解耦的 **`Harness × Model × Skill × Scoped MCP`** 组合直接发起 `Run`/`Step`；
     - 直接对单个执行器（Codex / DSH / Claude / 吸纳进来的 ARTEX 等）直连干活，随时暂停、热切、手动编辑黑板或覆盖门禁；
     - 仍强制经过 Stage 0 死规则底线与 `lens` 留痕，并享受统一 Sentinel 代理与 MCP Gateway。

### 4.2 下层直操上行感知机制（Human Direct-Drive Echo · 杜绝意图割裂）

为了确保你在重工作模式直接干预下层执行器后，编排层主脑与上层各个常驻 Envoy（秘书 / 项目经理 / 架构师 / 老师）**不会与你的真实意图割裂、也不会用过时计划覆写你的手改结果**，建立强制性的**单一事件脊柱回流机制**：

1. **所有下层直操强制写事件与最高权威黑板条目**：Web 驾驶舱 / CLI 中的任何人工直操（手动派发/取消/热切 `Step`、手动改目标、手动批准/驳回、手动修改黑板），均向 `scheduler_events` 写入一等事件 `human.direct_action`，并在所属 `Matter` 的黑板追加一条 **`kind = 'human_override'`（Tier-1 最高权威、不可截断）** 的不可变条目；
2. **工作树人工手改自动感知（`human.worktree_delta`）**：哪怕你在终端/IDE 里绕过驾驶舱直接手改了受管 Worktree 文件，内核在为该 `Matter` 派发下一个 `Step` 前，会执行 10ms 级 `git status / diff --stat` 与上一 `checkpoint_seq` 对比，自动把你的手改摘要登记为 `human.worktree_delta` 黑板条目并刷新基线，**严禁 AI 盲目覆写人工改动**；
3. **编排主脑与参谋层即时对齐**：活跃的 `Supervisor` / `Planner` 与任意常驻 `Envoy` 在下一轮 `OnEvent` 或对话唤醒时，其 `ContextPack` 顶部（Tier-1）必然携带最新的 `human_override` 与 `human.worktree_delta` 列表，自动围绕你的最新直操重新对齐计划与状态认知。

### 4.3 Stage 0：0-LLM 确定性策略下限引擎（Policy Floor）

在**任何 LLM 被调用之前**（无论参谋层对话还是重工作直操），Go 内核纯代码根据输入元信息计算出不可变结构体 `PolicyFloor`：

```go
type PolicyFloor struct {
    SurfaceCap            int               // ADR-0008 数值秩 0..3
    SpaceGrants           map[string]int    // space_id -> max_egress_cap (源自 axis.db 权威 IAM)
    MaxEgressCap          int               // 事项级最高允许出境敏感度
    AssetDomain           string            // "personal" | "local_host" | "external_prod"
    MinGovernance         string            // "l0_auto" < "l1_reversible" < "l2_confirm" < "ring0_protected"
    AllowedMCPTools       []string          // 事项级显式工具白名单上限（缺省拒绝）
    DeniedScopes          []string          // 禁止触碰的路径或数据空间
    MandatoryAuditor      string            // "none" | "deterministic" | "orthogonal_llm"
    MaxStepBudgetMicroUSD int64             // 单步费用上限（微美元）
    MaxStepTokens         int64             // 单步 Token 上限
}
```

**强制规则表（首批固化规则）**：
1. **外部群硬隔离**：`已登记 external_group 且 surface_cap == 0`（`external_group` 入口）→ 强制 `SpaceGrants` 仅限该群绑定的 `external:<slug>`（及显式授予的 `T2_SHAREABLE` 摘要只读空间），**彻底剔除 `owner:*` / `social:friend:*`、`ops`、写代码与 `SpawnRun(write)` 工具**；
2. **致命反射弧**：`event.kind == "system.fault.fatal"` → 直接路由至 **L1 无 LLM 反射弧**（确定性重启/回滚保险丝，不唤醒任何 LLM）；
3. **Ring-0 不可变资产硬锁**：`scopes` 命中受保护路径（`ring0/ayin-link` / `AyinLink` / `packages/axis` / `ops/scripts/check_repo.py` / `ops/ayin-forge` / `docs/specs` / **`registry/providers/egress-policy.yaml`**）→ 强制锁定 `MinGovernance = "ring0_protected"` + `MandatoryAuditor = "orthogonal_llm"`；
4. **外部生产目标**：先以服务端注册表解析 target_id 并核对动词。任何生产写入强制 L2，即使 `matters.asset_domain` 缺失、默认 personal 或被错标；未知目标/动词拒绝。读动词使用生产端只读身份。Broker 独立复验批准与实际工件，完整动词表见 RFC-0005 §5。
5. **单调防降级不变量（Monotonicity Invariant，消除 S0→S1 派生死锁）**：前台 Envoy 仅持只读工具 + `axis.spawn_run`，当其派生子 `Run` 或编排策略切换时，内核相对 **`Matter.PolicyFloor`**（而非前台单步只读工具集）校验：
   - `child.Policy >= parent.PolicyFloor`；
   - `child.AllowedTools ⊆ Matter.PolicyFloor.AllowedMCPTools`（且需满足对应治理档位，如写工具须升格至 `l1_reversible`/`l2_confirm`）；
   - `child.SpaceGrants ⊆ parent.SpaceGrants` 且 `child.MaxEgressCap <= parent.MaxEgressCap`（严格单调窄化，永不向上提权）。
6. **污点安全内核自动升格（Taint-Safe Escalation）**：同一 `Step` 连续失败 **2 次** → 仅当候选高阶模型的 `Sentinel DestClearance >= run.taint_egress_rank` 时，方允许自动升格模型（如 `T1` 工程任务从 `gpt-6.2-sol → gpt-6.2-astra`）；若该 `Run` 已触碰 `T0_TRUSTED_API`/`T0_LOCAL_ONLY` 数据，**严禁**自动升格至海外 `T1` 模型，改为同清关等级最强模型或挂起请求人工介入。命中 L2 工具 → 暂停执行并向原 `Thread` 推送一键审批卡。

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

*(防饥饿保护：P2/P3 任务在队列等待超过 10 分钟，有效调度权重每 5 分钟上浮 1 级，最高不超过 P1。**P4 后台压力准入（可配置）**：不再静态一刀切 `4 GiB`，仅当 Linux PSI 内存压力显著升高（`/proc/pressure/memory` `some avg10 > 20%`）或 `MemAvailable < 2 GiB` 时限流；磁盘实行统一双阈值护栏——根分区 `/` 达 **`83%`** 拒收新 Business Staging 写入（见 RFC-0006 §4）、达 **`85%`** 暂停大对象写入类 P4 后台任务；未来 `/srv/vol1` 独立按 **`80%`** 硬告警线治理。)*

### 5.2 四类硬资源租约（`resource_locks`）

1. **`worktree:<repo>:<path_or_branch>`（互斥锁）**：同一时刻只允许 1 个活跃写 `Run` 持有同一 Worktree 或重叠写作用域，彻底消除并发修改冲突；
2. **`gpu:vram0`（16 GB VRAM 独占租约，落地 ADR-0004）**：按需拉起本地 LLM / Whisper / VLM 前必须拿到此锁；**租约释放或过期前，必须确认旧进程 PID 已退出且 `nvidia-smi` 显存回落至基线阈值以下**，否则拒绝交给下一个任务；
3. **`quota:feishu:<YYYY-MM>`（月配额硬桶）**：按 `10,000` 次/月保守兜底硬账本扣减（含流式刷卡合并与 P4 静默降级保护，80% 水位起停止非紧急推送）；
4. **`budget:matter:<matter_id>`（微美元 + Token 双轨预算池）**：复用既有 `axis` 预算预留/结算机制，分别独立核算 `budget_limit_microusd` 与 `token_limit`；子 `Run` 的子预算严格从父 `Matter` 余额切出，任一维度超支立即暂停并通知人类追加或终止。

### 5.3 崩溃恢复与孤儿回收（`ayinosd` 启动自愈）

运行调度器的实例每次打开自身 DB 后，**在开放外部 Ingress 之前**执行确定性恢复四步曲（租约/进程心跳过期判定统一使用 OS **`RuntimeMonotonicClock`**，与领域 **`DomainClock`** 严格解耦）：
1. **先收回旧执行权，再对账**。恢复者取得本实例数据目录的独占派发权，封锁旧 attempt 的启动、回调与续租，扫描全部 `reserved` 和 `running` 租约。
   - **subprocess**：同一 boot 内按内核预留的本节点 Step/attempt 专属 `cgroup_path` 检查整个子树，即使 `started` 未落库、PID 为空也必须扫描。若已登记的 PID 仍在组内，同时核对启动 ticks。确认组的归属后，对该组残留孤儿同步写 `cgroup.freeze=1`，等到 `frozen 1` 再写 `cgroup.kill=1`，等到 `populated 0` 并拆除挂载命名空间。禁止按裸 PID/PGID 杀进程。归属或清理结果不明时撤 Token、断流并保持围栏。组尚未创建或已空且确认无迟到启动时可进入对账。跨 boot 的旧进程已消亡，禁止用旧 PID 或路径终止新 boot 的进程。
   - **in_process**：S0 goroutine 的租约绑定 `(boot_id, owner_instance_id)`，宿主进程退出即失效。同一 boot 重启也分配新实例 ID。失效租约不得续期或借新进程身份接管，无需扫描 cgroup。
   - 证明持有者已退出后吊销旧身份并置 `released`。完成下述回执和资源锁对账后才允许新 attempt。
2. **逐笔核对未完动作**：扫描已准备未派发、已认领/已派发未收回执及 unknown。可证明从未派发的动作重验当前权限后才可派发。可能已产生外部效果的动作按业务幂等键向目标对账；无确定回执保留 unknown、预算与围栏。
3. **扫 `runs WHERE status='handoff'`**：按既有 `axis.Handoff` 状态机检查是否停在撤销旧写权或接管前，幂等续完或回滚；
4. **复核资源锁**：执行器占用的锁随本步租约核验 boot_id、进程身份与单调期限；跨 reboot 先对账并重新认领。墙钟上的配额窗口不得触发进程回收。确认无活跃持有者后才清理过期互斥锁（`gpu:vram0` 须额外探测进程退出与显存回落后才释放）。

---

## 6. 调度层 → 执行层统一唤起协议（Q4）

### 6.1 不可变派发信封（`DispatchEnvelope`）

调度层绝不把原始数据库句柄或全局环境变量传给执行器，只签发如下不可变结构（序列化后计算 `envelope_hash` 落库）：

```go
type DispatchEnvelope struct {
    StepID              string            `json:"step_id"`
    RunID               string            `json:"run_id"`
    MatterID            string            `json:"matter_id"`
    WriterEpoch         int64             `json:"writer_epoch"`
    RunnerKind          string            `json:"runner_kind"`            // "in_process" | "codex" | "dsh" | "claude" | "a2a" | "deterministic_gate" | "hermes-acp"
    ModelRoute          string            `json:"model_route"`            // 逻辑路由名，由 Sentinel 解析实际模型与出口
    DestClearance       int               `json:"dest_clearance"`         // Sentinel 解析出的目标出口清关等级（服务端绑定进 ScopedToken，严禁轻信客户端 Header）
    SpaceCeilings       map[string]int    `json:"space_ceilings"`         // 服务端绑定的 space_id -> max_egress_cap（窄化交集）
    GrantEpoch          int64             `json:"grant_epoch"`
    TaintEgressRank     int               `json:"taint_egress_rank"`     // 当前 Run 单调污点高水位
    SentinelEndpoint    string            `json:"sentinel_endpoint"`      // 进程内走内存直调；Tier S1 (bwrap --unshare-net) 走每步专属 UDS (sentinel.sock)
    MCPGatewayEndpoint  string            `json:"mcp_gateway_endpoint"`   // 进程内走内存直调；Tier S1 走每步专属 UDS (mcp.sock)
    ScopedToken         string            `json:"-"`                      // 仅经受限内存/环境注入，服务端绑定 jti+DestClearance+SpaceCeilings，绝不落盘或入日志
    ContextPack         ContextPack       `json:"context_pack"`           // 由 ContextPackAssembler 拼装（默认 0-LLM 4 档）+ 不可变句柄 (RFC-0002)
    SkillRefs           []string          `json:"skill_refs"`             // 本次需物化注入的声明式 Skill ID
    WorkspaceDir        string            `json:"workspace_dir"`          // 隔离 Worktree 或临时只读目录
    TimeoutSec          int               `json:"timeout_sec"`
    BudgetLimitMicroUSD int64             `json:"budget_limit_microusd"`
    TokenLimit          int64             `json:"token_limit"`
    AllowedTools        []string          `json:"allowed_tools"`          // 与 ScopedToken 服务端策略双向对齐
}
```

### 6.2 统一流式事件协议（`ExecutionEvent`，NDJSON）

无论底层是进程内轻循环还是独立子进程（Codex / DSH / Claude / 远端 A2A），Adapter 必须将输出归一化为 **7 种标准事件**：

| `event_type` | 方向 / 含义 | 关键载荷字段 | 内核处理动作 |
|---|---|---|---|
| `started` | 已预留的执行器就绪 | 两类均绑定 step_id、attempt、boot_id、owner_instance_id。subprocess 另报 runner_pid、process_start_ticks 与预留的 cgroup_path | 核验身份与组归属后，有条件地将当前 attempt 从 reserved 更新为 running，同事务填入子进程身份并激活心跳。拒绝旧代或已释放租约的回调。 |
| `heartbeat` | 存活续租（每 10s） | `rss_kib`, `elapsed_ms` | 仅当前 running 租约可顺延 `leases.deadline_mono_ns`（默认 +30s） |
| `progress` | 阶段性文本或流式增量 | `stage`, `delta_text`, `pct` | 飞书/Web 逐批执行 ADR-0008 末端裁决，获准正文按 250–500ms 合并推送。 |
| `tool_call` | 记录工具调用起止与脱敏摘要 | `tool_name`, `duration_ms`, `ok`, `trace_ref`, `metadata_json`(可选不透明扩展) | 写入 `lens.db` 遥测留痕（不提前固化因果图 Schema） |
| `artifact` | 产出新黑板数据实体 | `kind`, `uri`, `sha256`, `summary` | 落盘 `blackboard_entries` 返回不可变 `RefID` |
| `approval_needed` | 命中 L2 / Ring-0 门禁请求人工确认 | `action_key`, `risk_level`, `preview`, `candidate_sha` | 暂停 `Run` 至 `waiting_gate`，L2 推送审批卡，Ring-0 仅发 Forge 深链 |
| `terminal` | 执行结束（成功 / 失败 / 超时 / 取消） | `outcome`, `summary(<=800字)`, `usage_tokens`, `exit_code`, `error_code` | **立即吊销 `ScopedToken`**，确认子进程组已空或 S0 协程已退出，将本代租约置 released，写入 `scheduler_events` 唤醒 `Strategy.OnEvent` |

### 6.3 双物理执行器实现边界

1. **`InProcessThinRunner`（轻活与交互直通）**：
   - 运行在 `ayinosd` 同进程 goroutine 内，直接以 `ScopedToken` 调用本机 Sentinel（OpenAI/Anthropic 兼容 HTTP）与本机 MCP Gateway（内存直调，零网络开销）；
   - **三段式活性超时（取代静态 60s 一刀切）**：① **空闲/卡死超时**：连续 `120s` 无任何 token 输出或工具回执才判卡死（只要在推进就不杀）；② **单次工具调用超时**：常规读工具 `30s`、慢查询/外网检索 `90s`；③ **软提醒与硬预算顶**：累计达 `15` 轮工具或 `5` 分钟仍未收敛时向人类提示“继续 / 升级拆子 Run”，硬顶受 `budget_subcap` 与绝对上限 `15` 分钟约束。**严禁执行任意本机 Shell 命令**。
2. **`SubprocessHarnessRunner`（重活，1–30 分钟）**：
   - 派发事务提交后，在预留的本步 cgroup 内创建子进程（首次执行即受该组约束，禁止先启动再迁入），使用 `SysProcAttr{Setpgid: true}` 在独立进程组拉起 `codex` / `dsh` / `claude` / 确定性验证脚本；
   - 运行目录挂载于隔离临时沙箱或已持锁的 Git Worktree，动态生成只包含本机 `SentinelURL + MCPGatewayURL + ScopedToken` 与选中 `SkillRefs` 的隔离配置；
   - 取消、热切或超时发生时：① 先在服务端吊销 `ScopedToken`（毫秒级断权），② 核验 §5.3 进程启动身份后向该 Step cgroup 发 `SIGTERM` → 5 秒兜底 `SIGKILL`，③ 扫描工作树脏文件生成交接哈希。

---

## 7. `ayin-chronos` 时间流事件接入契约

`ayin-chronos` 是 **`packages/axis` 内部的时间触发子模块**（绝非独立常驻服务），统一消费注入的 **`DomainClock`** 且**严禁直接执行任何外部副作用或直接调用模型**；它只负责将 4 类驱动信号转化为带幂等 `event_id` 的 `scheduler_events` 写入 `axis.db`：
1. **语义静默窗（`debounced_window`）**：同类高频感知事件（如连续微信/录音片段）合并静默 N 秒后投递一条批处理事件；
2. **周期节律（`rhythmic_pulse`）**：替代宿主机旧 Hermes cron 的确定性定时触发（日报、体检、前沿研究雷达）；
3. **截止期势能（`deadline_pressure`）**：基于 `Matter` 截止期动态提升调度优先级；
4. **状态漂移检测（`drift_trigger`）**：监听 `env.system.*`（如采集断链、服务异常、Swap/磁盘越线）投递 `system.heal` 或 `system.evolution` 事项。

---

## 8. 四阶段里程碑落位（对齐全仓冻结路线）

| 能力项 | `v0.2`（Core MVP） | `v0.2.x`（4C 与 Eval 就绪） | `v0.25 / S1`（Strata 切流） | `v0.3+`（规模扩容） |
|---|---|---|---|---|
| `ayinosd`（纯 Go `modernc.org/sqlite`）+ `axis.db`（含权威 IAM `spaces/space_grants`）+ 崩溃恢复 | **必建** | 巩固 | 巩固 | 分片归档 |
| `DomainClock` / `RuntimeMonotonicClock` 双时钟 + `runs` 实验列 + `--data-dir` 物理隔离 | **必建** | 接入 `adapters/eval/` 与 `--demo-mode` | 支撑 50 题评测 | 多节点基准 |
| Stage 0 策略下限（含 `external_prod_write` L2 与污点安全升格）+ 4 常驻 Envoy | **必建** | 4C 现场演练 | 接入多空间 ACL | 外部群多身份细粒度策略 |
| `InProcessThinRunner` + `SubprocessHarnessRunner`（`codex` + `dsh`）+ `worktree`/`quota`/`budget` 租约 | **必建** | Cassette/Chaos 演练 | `gpu:vram0` 实机租约接管本地 Embedding | `claude`/`hermes-acp`/`ayin-node` |
| `ayin-chronos` 周期节律 + 漂移触发（供 Ring-2 自进化闭环） | **最小版必建** | 虚拟时钟快进验证 | 夜间巩固调度 | 语义静默窗 + 迁出旧 Hermes cron |

---

## 9. Phase 1.5 收敛状态

- **已确认锁定**：① 主控二进制 `ayinosd`（CLI `ayinos`）全链路纯 Go `modernc.org/sqlite`（`CGO_ENABLED=0`），核心常驻目标 `≤ 80 MiB`、v0.2 空转 DoD `< 150 MiB`；② `axis.db` 唯一权威持有 `SpaceACL` IAM 与双轨预算（微美元 + Token）；③ `PolicyFloor` 修复 S0→S1 派生单调性、锁定 `external_prod_write` L2 与 `registry/providers/egress-policy.yaml` Ring-0 边界、强制污点安全自动升格；④ 双时钟（`DomainClock` vs `RuntimeMonotonicClock`）与物理实例隔离 `--data-dir`；⑤ 飞书统一线程键 `thread_id || root_message_id || message_id`。
- **下一步**：全部 **6 篇 RFC**（`RFC-0001 ~ RFC-0006`）与 `ADR-0008 / 0009` 收敛通过终审后，直接进入 `v0.2` Sprint 1 施工。
