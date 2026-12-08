# RFC-0002：多编排并存内核、黑板数据面与闭环自进化架构

- **状态**：`Converged (v4)`（Phase 1.5 冻结基线：已吸收全部 P0/P1 红队修补——黑板 `space_id` + 单调 `egress_rank` 与可空 `producer_run_id`、`registry/providers/egress-policy.yaml` 锁定 Ring-0、可插拔 Go 核心接口下沉 `packages/axis`、`lens.db` 解耦原始返工信号与 DuckDB 外部导出、独立 `ayin-forge` Ring-0 直连验签及 v0.2 严格 2 策略 DoD）
- **日期**：2026-12-08
- **关联共识**：`Q5`（6 原语 + 5 策略并存嵌套 + `ayin-forge` 物理独立）、`Q6`（精炼摘要 + 不可变句柄黑板）、`Q10`（Ring-2/1 高自治灰度 + SLO 自主核验 + 人类可审计日志）、`Q11`（L0–L2/Ring-0 权限心流）、`Q13`（v0.2 极瘦切片）
- **前置依赖**：[RFC-0001：宏观控制面、调度层与执行唤起协议](RFC-0001-control-plane-scheduler-and-dispatch.md) · [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md)

---

## 1. 核心架构公理

本 RFC 建立在 5 条不可妥协的系统公理之上：
1. **编排逻辑与持久化执行正交**：`ayin-axis` 内核不认识“智囊团”或“辩论”的业务细节，只提供 **6 个确定性持久化原语**；所有编排范式都是挂载在原语上的**纯函数式状态转移插件（`Strategy`）**，从而原生支持多范式共存与任意嵌套。
2. **数据面与控制面分离（Blackboard Pattern）**：策略事件流只传 ≤800 字结构化摘要与不可变句柄，原文留数据面按需拉取，杜绝上下文爆炸与提示词污染。
3. **最高法院确定性终审**：无 LLM 的确定性验证器（编译器、`go test -race`、JSON Schema、脱敏器、黄金评测核、SLO 指标判定器）永远凌驾于任何多模型共识之上，打破同源/异源模型回音室幻觉。
4. **目标正交隔离**：执行者的目标函数是“交付变更”，审计者的目标函数是“寻找反例、越权与回归”；自进化执行者永远无权修改自己的考卷（`EvolutionContract`）。
5. **物理故障域隔离**：主运行面 `ayinosd` 可以自我演进、可以提出改自己代码的提案，但**真正执行代码修改与灰度发版的 `ayin-forge` 保持独立进程与独立 `forge.db`**——主核被改崩时，带外维修层依然存活并能执行回滚。

---

## 2. 六个通用内核原语与统一 `Strategy` 接口（Q5）

### 2.1 纯函数式 `Strategy` 接口（崩溃后可确定性续跑）

所有编排策略都必须实现同一 Go 接口。**铁律：`Init` 与 `OnEvent` 禁止直接做任何网络请求、写文件或调 LLM**——它们只消费当前持久化状态与事件，返回新状态与一组待内核事务化执行的 `[]Command`：

```go
type OrchestrationStrategy interface {
    Name() string // "single_agent" | "supervisor_dag" | "envoy_group" | "event_actor" | "reflection_debate"

    // Run 首次进入调度时触发，输出初始状态快照与第一批指令
    Init(ctx StrategyReadView, input RunInput) (nextState json.RawMessage, cmds []Command, err error)

    // 每次收到子 Run 终态、Step 终态、门禁结果、定时/外部消息时触发
    OnEvent(ctx StrategyReadView, state json.RawMessage, ev StrategyEvent) (nextState json.RawMessage, cmds []Command, err error)
}
```

> **为什么必须是纯状态转移函数？** 因为 `ayin-axis` 在单次 SQLite 事务中原子写入 `(runs.state_blob = nextState, runs.checkpoint_seq += 1)` 并持久化落盘全部 `cmds`（转入 `steps` / `runs` / `scheduler_events`）。进程在任意微秒掉电重启，都不会出现“状态推进了但指令没发”或“指令发了两遍”的撕裂。按 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md)，`OrchestrationStrategy` 及下方 `ContextPackAssembler` / `HandoffPackBuilder` / `RouterPolicy` / `SLOEvaluator` 全部作为核心接口定义在 Tier-1 零内部依赖叶子 `packages/axis` 中，并通过 `StrategyReadView` 注入 `DomainClock`（禁止裸调 `time.Now()`）。

### 2.2 内核暴露的 6 个极简原语（`Command`）

| # | 原语（`Command`） | 参数与语义 | 内核强制守卫（不可绕过） |
|---|---|---|---|
| **1** | **`SpawnRun`** | 指定 `strategy`、`goal`、`scopes`、`space_grants`、`budget_subcap`、`governance_mode`、`context_refs` 派生子 `Run` | 单调防降级校验：`child.Policy >= parent.PolicyFloor`、`child.AllowedTools ⊆ Matter.PolicyFloor.AllowedMCPTools`、`child.SpaceGrants ⊆ parent.SpaceGrants`、`child.MaxEgressCap <= parent.MaxEgressCap`、按历史、挂载与句柄实际输入继承污点、冻结双轨子预算、最大嵌套深度 `≤ 4` |
| **2** | **`DispatchStep`** | 构造 `DispatchEnvelope` 派发给 `in_process` / `codex` / `dsh` / `claude` / `a2a` / `deterministic_gate` / `hermes-acp` | 检查资源租约（`worktree` / `gpu` / `quota`）、校验 `DestClearance >= run.taint_egress_rank`、服务端签发绑定 `DestClearance + SpaceCeilings` 的短期 `ScopedToken`，同事务写入本次 attempt 的租约（见下文） |
| **3** | **`JoinRuns`** | 声明等待一组子 `Run`（`mode: all \| any \| quorum(k)` + `timeout_sec`） | 将当前 `Run` 置 `waiting_children` 休眠（0 CPU），任一条件满足或超时即发 `join.resolved` 事件唤醒 |
| **4** | **`WriteBlackboard`** | 向所属 `Matter` 黑板写入结构化摘要（`≤ 800` 字符）+ 不可变内容句柄、`space_id` 与单调 `egress_rank` | 强制执行字数硬上限、脱敏扫描与单调污点继承（$\text{egress\_rank} = \max_i(\text{input}_i.\text{egress\_rank})$）；写后不可覆写，仅可追加新版本并标记 `supersedes_ref` |
| **5** | **`RouteMessage`** | 向关联 `Thread`（人类可见卡片）、指定 `Envoy` 身份或同 `Matter` 兄弟 `Run` 发送强类型消息 | 先按每个接收面的当前授权与出口清关筛选，再经过飞书月配额账本与节流合并器；外部群严禁泄露 `owner` 域句柄 |
| **6** | **`RequestGate` / `RequestHandoff`** | ① 唤起确定性验证器或人类 L2/Ring-0 一键审批；② 触发检查点级 `axis.Handoff` 切换执行器 | 门禁未决前挂起 `Run`（`waiting_gate`）；热切时先吊销旧 `ScopedToken` 并递增 `writer_epoch` |

`DispatchStep` 在启动执行器前提交 `state='reserved'`。对于 `kind='subprocess'`，内核用受控根目录与 `step_id/attempt` 生成独占的 `cgroup_path`，PID 与启动 ticks 留空。对于 `kind='in_process'`，S0 绑定 `boot_id + owner_instance_id`，进程退出即失效。两类租约在 `started` 时核验并转为 `running`，退出清理后转为 `released`。同一步仅在旧代已释放且回执对账完成后才能替换为新 attempt。验收须在子进程已启动、`started` 未落盘时强制中断调度器，验证恢复先按预留路径冻结、杀净孤儿再对账。另在同一 boot 内重启，验证旧 S0 不能续租。[租约 DDL 与恢复顺序见 RFC-0001 §3.2、§5.3](RFC-0001-control-plane-scheduler-and-dispatch.md)。

---

## 3. 五种编排范式的统一落盘与防病灶护栏

| 编排策略 | 对应范式 | 内部状态机（`state_blob`） | 防失控 / 防病灶硬护栏 | 典型适用场景 |
|---|---|---|---|---|
| **`single_agent`** | 单 Agent 自治 | `{turn, max_turns, model_route}` | 轻循环遵循 RFC-0001 v2 活性超时（`120s` 无输出才断、单步工具 `30–90s`、`15` 轮/`5m` 软提示）；重 `Worker` 受 `budget_subcap` 约束；只读前台无写权，必须靠 `SpawnRun` 升格 | 日常问答、日程/记忆查询、简单单文件修改 |
| **`supervisor_dag`** | 层级监督 + 有向无环图 | `{nodes: map[id]NodeState, deps, max_retries, active_parallel}` | 强制 DAG 无环检测（重用 `forge` 校验思路）；单节点最大重试 `2` 次（第 2 次仅在污点和清关允许时升格）；子 Worker 严格上下文隔离只看显式 `context_refs`；每个写节点必过 `deterministic_gate` | 跨文件工程施工、多路并行调研汇总 |
| **`envoy_group`** | 受控接力与群聊 | `{roster[], speaker_idx, round, max_rounds, consensus_state}` | **防乒乓**：内核 `SpeakerSelector` 禁同一 Envoy 连续发言、设硬上限（默认 `max_rounds = 6`）；**防污染**：各 Envoy 只读共享黑板压缩摘要，不互相吞全量历史长文本；飞书侧仅按 Envoy App ID 渲染，严禁 Bot-to-Bot 事件驱动 | 飞书智囊团多视角讨论、方案头脑风暴 |
| **`event_actor`** | 事件驱动异步 Actor | `{subscriptions[], cursor, cooldown_until, pending_batch[]}` | 休眠 0 CPU；订阅主题白名单隔离；同类事件自带冷却防抖（防告警风暴，复用 `packages/lens/faults.go`） | 跨天监控采集漂移、长周期等待外部回执、前沿研究雷达 |
| **`reflection_debate`** | 反思评估 + 正交对抗 | `{round, max_rounds(<=3), builder_ref, auditor_ref, gate_receipt}` | **破除集体幻觉**：① Builder（如 Sol）与 Auditor（如 Astra）必须**异构模型且目标正交**（审计只许提反例与漏洞清单）；② 最高法院确定性验证器（单测/Schema/脱敏）拥有**一票否决终审权**；③ 超 `3` 轮未收敛直接挂起呈报人类 | 高危重构、核心契约变更、疑难 Bug 攻坚、Ring-1/Ring-0 自进化审核 |

### 3.1 异构策略嵌套示例（实证可组合性）

```text
Matter("重构 vessel 适配层") [budget: 50k, trust_zone: owner]
 └─ Run#1 [strategy=envoy_group, max_rounds=4]         ← 飞书智囊团 3 位参谋 2 轮定方案，结论写黑板 Ref#A
     └─ SpawnRun → Run#2 [strategy=supervisor_dag]     ← 自动派生工程 DAG，消费 Ref#A
         ├─ Run#2.1 [single_agent, codex, worktree-1]  ← 实现接口并跑单测，产出 Diff Ref#B
         ├─ Run#2.2 [single_agent, dsh,   worktree-2]  ← 补齐文档与契约，产出 Diff Ref#C
         └─ Join(all) → SpawnRun → Run#3 [reflection_debate] ← 异构 Astra 正交审计 + go test -race 终审
```

- **取消与预算级联铁律（防失控僵尸子孙）**：父 `Run` 被人类取消或 `Matter` 预算耗尽时，内核沿 `parent_run_id` 树**自顶向下递归取消所有子 `Run`、毫秒级吊销全部子 `ScopedToken` 并向全部活跃子进程组发终止信号**——避免父任务已停但底下并行子 Agent 继续在后台烧 Token、写文件或推卡片。

---

## 4. 数据面黑板协议（Q6）

### 4.0 黑板在系统架构中的精确位置

黑板不是独立新服务，而是**横在控制面（`axis.db`）与数据面（`strata`/CAS/Worktree）之间的共享索引公告栏**，按 `matter_id` 分区：

```text
   [人类直操 / 编排主脑 / 子 Worker A & B / 常驻 Envoy / Astra 审计]
              │                                       ▲
  写摘要+指针(<=800字)                     按需读原文 blackboard.read(ref_id)
              ▼                                       │
  ┌──────────────────────────────────────────────────────────┐
  │ ★ 黑板索引表 axis.db: blackboard_entries (按 Matter 分区) │
  │   RefID | space_id | egress_rank | kind | 摘要 | URI/SHA │
  └────────────────────────────┬─────────────────────────────┘
                               │ 指向真实数据实体（不进控制消息总线）
                               ▼
  [数据本体：strata-user.db / strata-system.db / CAS 原件仓 / Git Worktree Diff]
```

### 4.1 `blackboard_entries` 数据结构

```sql
CREATE TABLE blackboard_entries (
    ref_id          TEXT PRIMARY KEY,              -- e.g. 'BB-<UUIDv7>'
    matter_id       TEXT NOT NULL REFERENCES matters(id),
    producer_run_id TEXT REFERENCES runs(id),      -- 可空：支持活跃 Run 之外的 Matter 级 human_override / human_worktree_delta 写入
    producer_step   TEXT NOT NULL DEFAULT '',
    space_id        TEXT NOT NULL REFERENCES spaces(space_id), -- ADR-0008 SpaceACL 归属
    egress_rank     INTEGER NOT NULL CHECK(typeof(egress_rank)='integer' AND egress_rank IN (0,1,2,3)),
    kind            TEXT NOT NULL,                 -- 'human_override' | 'human_worktree_delta' | 'summary' | 'artifact' | 'diff' | 'gate_receipt' | 'audit_finding' | 'evolution_log'
    summary         TEXT NOT NULL,                 -- 硬约束 <= 800 字符（UTF-8 rune），写入前过脱敏扫描
    content_uri     TEXT NOT NULL DEFAULT '',      -- 'strata://...' | 'cas://sha256/...' | 'git://<repo>@<sha>' | 'file://...'
    content_sha256  TEXT NOT NULL DEFAULT '',
    supersedes_ref  TEXT NOT NULL DEFAULT '',      -- 版本演进链，不覆写旧条目
    created_at      TEXT NOT NULL
);
CREATE INDEX idx_bb_matter ON blackboard_entries(matter_id, created_at);
```

### 4.2 可插拔 `ContextPackAssembler` / `HandoffPackBuilder`（默认 0-LLM 4 档组装）

调度层构造 `DispatchEnvelope.ContextPack` 与跨执行器/人机交接包时，统一通过 `packages/axis` 定义的可插拔接口 **`ContextPackAssembler`** 与 **`HandoffPackBuilder`** 执行（生产默认采用零成本 0-LLM 4 档确定性实现；研究/实验臂可无缝切换为 **Causal Minimal-Sufficient Handoff Slicing** 等前沿算法，零分叉内核循环）：
- **装配与持久化**：由装配层记录交付给本次执行的输入句柄/版本（含重放上下文和挂载清单）。写黑板时依据这份记录核对所有来源与目标空间并取整数 `max(input.egress_rank)`，禁止跨空间持久化摘要或复制句柄（仅允许人类 L2 显式签发脱敏新事件）。读黑板、重放历史及交接包解引用时执行 ADR-0008 的交付围栏，核对实际 grant、数据版本与表面/目的地清关，先提交 Run 高水位再放行。人工条目亦受同一约束。
1. **Tier 1（最高权威，不可截断）**：① 本次 `Step` 的精确目标、作用域白名单 `scopes`、硬验收标准与不可违背红线；② **本 `Matter` 最新的 `human_override` 与 `human_worktree_delta` 条目**（确保编排主脑与所有常驻 Envoy 100% 感知你在下层的直接操作，绝不意图割裂或覆写人工改动）；
2. **Tier 2（必含，高优先）**：直接上游依赖 `Step/Run` 产出的 `summary`（每条 `≤ 800` 字）及最新失败门禁的精简报错尾部；
3. **Tier 3（句柄索引）**：本 `Matter` 下其余合规黑板条目的紧凑索引表（仅含 `ref_id | kind | 1 行标题 | content_sha256`）；
4. **Tier 4（按需拉原文）**：下游子 Agent 如需查阅某份完整报告、大文件或日志，通过统一本机 MCP Gateway 调用只读工具 `blackboard.read(ref_id, offset, limit)`；Gateway 强制核验服务端绑定的 `ScopedToken`（`MatterID` + `SpaceACL` + `DestClearance`）。

---

## 5. 受控闭环自进化架构（RSI · Q10 & Q11）

> **成熟工程借鉴与诚实边界**：本节组合了三类已验证实践——① 渐进灰度 + 指标对比 + 自动回滚借鉴云原生 **Flagger / Argo Rollouts / Netflix Kayenta**；② 不可篡改考卷与防作弊吸收 **Sakana AI Darwin Gödel Machine (DGM)** 与 **SWE-bench / Inspect AI** 实证教训；③ 流动民主路由借鉴 **RouteLLM / 多臂老虎机（滑动平均限幅 + 探索下限）**。因“全栈代码级闭环自进化”在业界仍属深水区，v0.2 先在零二进制风险的 **Ring-2** 跑通闭环验证，跑稳后再放开 Ring-1 自动灰度。

### 5.1 三环可变边界与放行矩阵

| 环级 | 纳管资产范围 | 施工位置 | 必须通过的裁决门禁 | 放行方式 | 回滚保险丝 |
|---|---|---|---|---|---|
| **Ring-2 声明式快环** | `registry/skills/*.md`、Envoy 人格字段（IAM 授权字段归 Ring-0）、**流动民主模型路由权重**（各领域胜率加权） | `ayinosd` 版本化目录 / Git 隔离分支 | 确定性基线回归（格式/脱敏/冒烟用例）+ 正交轻审 | **自动灰度生效** + 必交人类可审计日志 | 版本指针原子回切（秒级） |
| **Ring-1 受控代码外环** | Harness/频道/采集 Adapter、编排 Strategy 参数与模板、记忆检索/索引策略、开源生态 L1 包装 | **投递给物理独立的带外 `ayin-forge`** 在独立 Worktree 施工 | 最高法院确定性全量回归（含 50 题记忆黄金核）+ 目标正交独立审计（异构模型） | **自动灰度发布** + 观察窗 SLO 自主核验 + 必交人类可审计日志 | 带外 `Ops Surface` 保留上一已验二进制/配置快照，护栏击穿秒级自动回滚 |
| **Ring-0 不可变核** | `AyinLink`（`ring0/ayin-link`）、**`registry/providers/egress-policy.yaml`**（[ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) 硬锁）、`ayin-axis` 核心状态机与权限矩阵、最高法院验证器与评测核、`ayin-forge` 自身 | 带外 `ayin-forge` 独立 Worktree 仅产出候选 SHA | 全量确定性门禁 + 正交独立审计 + 完整 `candidate_sha` 绑定 | **严禁自动生效**；由只读看板/飞书深链打开 **Forge 独立认证审批页**（Q11，绝不轻信 `ayinosd` 代理转发） | 双快照 + 独立应急通路人工/定时回滚 |

### 5.2 `lens` 双向反馈闭环（打破“只记账不反哺”的开环）

`lens` 不只是只写日志的黑匣子，而是向 `axis` 与 RSI 闭环提供一手运行证据的**双速反馈传感器**：

```text
  axis / vessel ──(OTLP / 结构化运行事件)──→ lens.db (唯一一手证据源)
        ▲                                          │
        │  [快环 · 秒级] 连续失败/429/超时/越权      ├─→ 实时限流 / 模型路由熔断降权 / 告警防抖
        └──────────────────────────────────────────┤
        ▲  [慢环 · 小时/日/周级] SLO 实测 + 返工信号  └─→ Bandit 权重重算 / SLOEvaluator 终裁 /
        └────────────────────────────────────────────── 每日进化日报 / Astra 周期性事故复盘
```

- **快环（秒级实时保护）**：`lens` 聚合单模型连续失败、上游限流、沙箱 OOM 与脱敏拦截；当 5 分钟窗口内某模型/路由错误率超阈值时，直接向 `axis` 下发**临时熔断降权信号**（TTL 自动恢复探测），防止整个 DAG 集体撞墙；
- **慢环（小时/日/周级进化闭环）**：将客观门禁指标与人类接管/覆盖记录以**未坍缩的原始信号元组**持久化落盘 `lens.db`（`proxy_signals_json`、`rework_delay_sec`、`rework_kind`、`context_bucket`、`experiment_id`、`treatment_arm`、`seed`、`epoch_idx`），驱动下方可插拔 `RouterPolicy`、5 步 RSI 进化与 `gpt-6.2-astra` 周期性复盘。
- **零内核二进制膨胀的离线分析导出**：**严禁**向 Go `ayinosd` 二进制引入 Parquet 写入依赖（保护 `< 80–150 MiB` RSS）；离线统计与顶会论文制图由外部按需 DuckDB 直接挂载 SQLite WAL 导出（`ATTACH 'lens.db' (TYPE SQLITE)` → `COPY TO parquet`）。基准评测在独立 `ayinosd --data-dir` 实例内运行，绝不改写生产 Bandit 权重或 `evolution_lessons`。

### 5.3 可插拔流动民主模型路由：`RouterPolicy` 接口与 Contextual Bandit（Ring-2 自动调权）

路由算法抽象为 `packages/axis` 的 **`RouterPolicy`** 接口（生产默认采用下方 Contextual Bandit；前沿研究臂可插拔替换为 **Two-Timescale Delayed-Override Debiased Safe Bandit**，直接消费 `lens.db` 的解耦代理信号与延迟返工信号）：

针对不同上下文桶 **`context_bucket = (task_class, repo_lang, complexity_tier)`**（例如 `(go_coding, go, medium)`、`(architecture_audit, docs, high)`、`(log_triage, ops, low)`），`lens` 维护各候选模型/Adapter 的后验表现，替代拍脑袋静态写死模型（所有候选过滤必须先过 `DestClearance >= run.taint_egress_rank` 污点门禁）：

1. **客观奖励函数（杜绝主观自评）**：每个已完结 `Step/Run` 按纯确定性指标计算标量得分 $R \in [0, 1]$：
   - **正项**：确定性门禁一次通过率（权重 `0.55`）+ 延迟与 Token 成本相对基线效率（权重 `0.25`）；
   - **关键隐式负反馈（人类真实满意度）**：若该任务完结后 24 小时内触发了 **`human_override` / `ayinos attach` 人工返工**或用户在飞书点了 👎 纠错，直接扣减返工惩罚（权重 `0.20`），迫使路由向“真省心”而非“仅糊弄过单测”的模型收敛；
   - **安全一票否决**：凡出现脱敏失败、越权或崩溃，该样本奖励强制归 `0` 并触发熔断计数。
2. **探索与利用平衡（防过早锁死）**：
   - 默认 **85% 利用（按当前桶内滑动加权得分路由）+ 15% 受控探索**（对同桶内合规备选模型做低比例灰度试跑，使新发布强模型能自然浮出水面）；
   - 权重每 24 小时或同桶累计 `≥ 20` 条有效样本重算一次（指数滑动平均 `α = 0.2`）；
   - **防抖动硬护栏**：单次调权幅度硬限 **`±15%`**，单桶最多启用 10 个模型，任一已启用主力模型保底探索权重 **`≥ 0.10`**，所有调权快照写入 `/srv/data/ayinos/evolution-logs/` 可随时一键回退。

### 5.4 五步受控 RSI 闭环工程流程与 `lessons-learned` 经验库

闭环自进化不是“放任模型随便改自己代码”，而是严格走 **5 步确定性状态机**（以 `domain = 'system.evolution'` 的标准 `Matter` 落盘）：

1. **Step 1 · 证据归因（Evidence Mining）**：`lens` 定时扫描最近 7 天 Trace，按错误签名、重试热点、超时分布与 `human_override` 返工率聚类出 Top-N 高痛点候选题（必须附具体 `trace_id` 证据链）；
2. **Step 2 · 经验查重与单真源生命周期（Lessons-Learned Gate）**：先检索持久化经验表 **`lens.db: evolution_lessons`**（记录历史上所有被回滚/驳回的假设、根因与冷却期），**同一已证伪假设在冷却期内（默认 14 天，按 `DomainClock` 计时）严禁重复提案**，彻底堵死“改了回滚→明天又提同样改法”的死循环。为消除双真源漂移，`registry/skills/*.md` 的 YAML Frontmatter 保持极简（仅 `lifecycle: draft | active | deprecated`），灰度、隔离与冷却状态的**唯一权威真源**严格留在 `EvolutionContract` 与 `lens.db: evolution_lessons`；
3. **Step 3 · 冻结考卷（Freeze `EvolutionContract`）**：由主核/评测核在施工前冻结不可变 `EvolutionContract`（写入 `matters.evolution_json`，含基线指标、目标 SLO、零容忍护栏与回滚目标版本）；施工方对此只读；
4. **Step 4 · 分环施工与正交审计（Scoped Build & Orthogonal Audit）**：
   - **Ring-2**（Skill / Envoy 人格字段（IAM 授权字段归 Ring-0） / Bandit 路由参数）：在 `ayinosd` 版本化分支产出变更，过确定性冒烟 + 异构轻审；
   - **Ring-1 / Ring-0**（Adapter / 策略代码 / 内核）：单向投递给独立带外 **`ayin-forge`** 在隔离 Worktree 施工，过最高法院全量测试 + 异构 `gpt-6.2-astra` 正交找茬（Ring-0 停在人工一键批准门禁）；
5. **Step 5 · 灰度观察与无 LLM 终裁（Canary & Deterministic Verdict）**：按 `canary_ratio` 切流 → 观察窗内 `SLOEvaluator` 实时巡检护栏（击穿即秒级回滚）→ 窗满终判 `PROMOTED` / `ROLLED_BACK` / `INCONCLUSIVE` → 结果双向回写 **`evolution_lessons`** 与每日进化日报。

### 5.5 不可篡改的前置 SLO 自主核验协议（解决 Q10 硬约束）

为了确保**自进化效果可量化核验、系统能自主判断本轮进化是否达到目标、且彻底堵死 Reward Hacking**，任何 `domain = 'system.evolution'` 的 `Matter` 在进入施工前，必须由主核/评测核冻结不可变结构体 `EvolutionContract`（写入 `matters.evolution_json`，**执行工蜂与优化模型对其只读、无权修改**）：

```json
{
  "evolution_id": "EVO-20261208-001",
  "ring": "ring2_declarative",
  "trigger_evidence": ["trace://lens/TR-xxx", "radar://paper-2026-xxx"],
  "hypothesis": "为 Codex 注入 Go 离线缓存排障 Skill 可降低依赖门禁失败率",
  "baseline_window": "last_7d_or_20_runs",
  "baseline_metrics": {
    "first_pass_rate": 0.72,
    "median_latency_ms": 48000,
    "avg_token_cost": 18500
  },
  "target_slo": {
    "metric": "first_pass_rate",
    "op": ">=",
    "threshold": 0.85,
    "min_sample_size": 10
  },
  "guardrail_slos": [
    { "metric": "security_or_redaction_failures", "op": "==", "threshold": 0 },
    { "metric": "avg_token_cost_ratio_vs_baseline", "op": "<=", "threshold": 1.25 },
    { "metric": "crash_or_timeout_rate", "op": "<=", "threshold": 0.05 }
  ],
  "observation_window_hours": 48,
  "canary_ratio": 0.25,
  "rollback_target_rev": "git:e393b3d"
}
```

**无 LLM 确定性裁决器接口（`SLOEvaluator`，消费 `DomainClock`）三态终判逻辑**：
1. **观察窗内实时熔断（每 5 分钟 / 每次故障事件巡检）**：只要任一条 `guardrail_slos` 被击穿（例如出现任何 1 次安全/脱敏失败，或崩溃率超 5%），**无需等待观察窗结束，立即触发自动回滚保险丝**，裁决为 `ROLLED_BACK`；
2. **观察窗结束终审**：
   - `sample_size >= min_sample_size` 且 `target_slo` 达标 且全部 `guardrail_slos` 通过 → 裁决 **`PROMOTED`**（全量切 100% 流量并固化为新基线）；
   - `target_slo` 未达标或护栏失败 → 裁决 **`ROLLED_BACK`**（自动还原至 `rollback_target_rev`，写入失败教训防同类提案死循环重试）；
   - `sample_size < min_sample_size` → 裁决 **`INCONCLUSIVE`**（按保守策略自动回退，记录“样本不足，留待后续合并复测”）。

### 5.6 强制人类可审计日志（Evolution Audit Log · 已按批注锁定策略）

**铁律**：每一次自进化（无论 Ring-2/1/0，无论最终 `PROMOTED` / `ROLLED_BACK` / `INCONCLUSIVE`），除写入 `lens.db` 结构化遥测外，**必须自动生成一份人类可读的 Markdown 审计记录**，按已确认规则落盘与推送：
- **存盘策略**：详细日志统一落盘至独立运行目录 `/srv/data/ayinos/evolution-logs/EVO-*.md`（不污染代码仓 Git 历史）；仅重大 Ring-0 / 架构级 RFC 归档进本仓 `docs/rfc/`；
- **推送策略（静默防打扰）**：仅**失败回滚（`ROLLED_BACK`）**与 **Ring-0 人工审批**实时推送飞书/Web 提醒卡片；**成功生效项（`PROMOTED`）汇总成每空间一份《进化审计日报》**（按空间投递；Ring-0 仅供摘要和独立 Forge 深链）。
- **固定 6 区块结构**：① 触发痛点与 `trace_id` 证据；② 环级、精确文件 Diff 与版本号；③ 确定性门禁回执与正交审计结论；④ 考前基线 vs 灰度实测 vs 目标 SLO 量化对照表；⑤ 系统自主裁决结论与判定依据；⑥ 一键回滚或一键批准/驳回入口。

---

## 6. 主核 `ayinosd` ↔ 带外 `ayin-forge` 投递、救援与周期性事故复盘

### 6.1 单向投递与带外救援
- **物理边界**：`ayin-forge` 维持独立进程与独立 `forge.db`（未来 `/srv/data/ayinos-oob/forge.db`），绝不与 `ayinosd` 共用进程内存与 `axis.db`；
- **单向投递**：主核提交目标包（goal、作用域、门禁、回退版本），Forge 回传候选 SHA、门禁回执与日志句柄。IDE 与飞书仅展示可披露摘要和深链，Ring-0 一键确认在 Authelia 后由 Forge 独立验一次性挑战，或走带外本地 CLI。共享 MCP 拒绝批准；受保护字段、最终树与基线的核验见 ADR-0008 §2.2、RFC-0005 §4。
- **带外 L1 救援**：主核 `ayinosd` 崩溃或健康探针连续失败时，独立 L1 Watchdog 秒级回滚主核至上一个已验版本，并将崩溃 `trace_id` 直接投递给独立存活的 `ayin-forge` 发起诊断修复。

### 6.2 周期性系统级事故复盘（Systemic Postmortem by Astra · 批注新增）

为防止 L1 止血与 `ayin-forge` 单点修补只治标不治本（演变为不断叠创可贴、重蹈旧 `hermes-agent` 229 个脏补丁覆辙），在三速自愈之上设立**系统级高阶事故复盘循环**：
- **触发条件（满足任一即由 `ayin-chronos` 创建 `system.evolution` 高阶复盘 `Matter`）**：
  1. **周期节律**：每周或每两周固定触发一次全盘复盘；
  2. **反复止血告警**：同一模块或同类错误在 7 天内发生 `≥ 3` 次 L1 回滚或 `ayin-forge` 单点补丁；
  3. **自进化连续受挫**：累计出现 `≥ 5` 次 `ROLLED_BACK` 自进化失败。
- **执行机制**：Astra 仅收到按空间分组、通过实际模型目的地和当前授权检查的 Trace、回滚、Diff 与人工介入记录投影。海外模型清关不足时省略正文，由具备清关能力的本地流程处理。全局复盘也受跨空间持久化限制，需发布的综合结论走显式人工发布流程。
- **交付产物**：**禁止产出新的局部创可贴补丁**，必须抽象出高阶根因（例如接口契约缺陷、状态机死角、上游耦合漂移、资源建模不足），产出结构化**《阶段性事故复盘与架构重构 RFC》**直接进入你的批注队列，推动系统性治本重构。

---

## 7. 四阶段里程碑落位（对齐全仓冻结路线）

| 能力项 | `v0.2`（Core MVP 硬 DoD） | `v0.2.x`（4C 与 Eval 就绪） | `v0.25 / S1`（Strata 切流） | `v0.3+`（规模扩容） |
|---|---|---|---|---|
| 6 原语内核 + `Strategy` / `ContextPackAssembler` / `HandoffPackBuilder` / `RouterPolicy` / `SLOEvaluator` 接口 | **必建** | 接入研究臂实验 | 巩固 | 持续保持内核不可变 |
| 内置编排策略 | **严格 2 个**：`single_agent` + `supervisor_dag` | 按需补齐 `reflection_debate` 演示 | 稳态运行 | 补齐 `envoy_group`（飞书智囊团）、`event_actor` |
| `blackboard_entries`（含 `space_id` / `egress_rank` / 可空 `producer_run_id`）+ 0-LLM Context Pack + `blackboard.read` MCP | **必建** | 可插拔 Causal Slicing 评测 | 巩固 | 多模态媒体句柄与冷归档透明读取 |
| 闭环自进化（`EvolutionContract` + `SLOEvaluator` + `lens.db` 解耦原始信号 + 进化日报） | **必建 Ring-2 闭环**（至少跑通 1 条真实 Skill / 路由权重自进化与 SLO 演练） | 接入 `AyinEval` 虚拟时钟跨纪元复现 | 50 题记忆黄金核 | 接通 Ring-1 自动灰度投递 `ayin-forge` + 前沿研究雷达 |

---

## 8. Phase 1.5 收敛状态

- **已确认锁定**：① 黑板补齐 `space_id` + 单调 `egress_rank` 且 `producer_run_id` 可空（原生支持 Matter 级 `human_override`）；② `registry/providers/egress-policy.yaml` 纳入 Ring-0 不可变资产，且 `ayin-forge` 独立直连核验 Ring-0 人类批准；③ `ContextPackAssembler`/`HandoffPackBuilder`/`RouterPolicy`/`SLOEvaluator` 下沉为 `packages/axis` 零依赖接口；④ `lens.db` 持久化未坍缩代理信号与延迟返工元组，离线 Parquet 由外部 DuckDB 导出（零 Go 二进制膨胀），Skill YAML 保持极简单真源；⑤ v0.2 硬 DoD 严格锁定 2 策略（`single_agent` + `supervisor_dag`）。
- **下一步**：全部 6 篇 RFC 与 `ADR-0008 / 0009` 终审通过后直接进入 `v0.2` Sprint 1 施工。
