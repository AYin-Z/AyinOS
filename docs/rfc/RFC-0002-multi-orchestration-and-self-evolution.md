# RFC-0002：多编排并存内核、黑板数据面与闭环自进化架构

- **状态**：`Draft`（Phase 1.5 详细架构设计冻结 · 待系统主人批注）
- **日期**：2026-12-08
- **关联共识**：`Q5`（6 原语 + 5 策略并存嵌套 + `ayin-forge` 物理独立）、`Q6`（精炼摘要 + 不可变句柄黑板）、`Q10`（Ring-2/1 高自治灰度 + SLO 自主核验 + 人类可审计日志）、`Q11`（L0–L2/Ring-0 权限心流）、`Q13`（v0.2 极瘦切片）
- **前置依赖**：[RFC-0001：宏观控制面、调度层与执行唤起协议](RFC-0001-control-plane-scheduler-and-dispatch.md)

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

> **为什么必须是纯状态转移函数？** 因为 `ayin-axis` 在单次 SQLite 事务中原子写入 `(runs.state_blob = nextState, runs.checkpoint_seq += 1)` 并持久化落盘全部 `cmds`（转入 `steps` / `runs` / `scheduler_events`）。进程在任意微秒掉电重启，都不会出现“状态推进了但指令没发”或“指令发了两遍”的撕裂。

### 2.2 内核暴露的 6 个极简原语（`Command`）

| # | 原语（`Command`） | 参数与语义 | 内核强制守卫（不可绕过） |
|---|---|---|---|
| **1** | **`SpawnRun`** | 指定 `strategy`、`goal`、`scopes`、`budget_subcap`、`governance_mode`、`context_refs` 派生子 `Run` | 单调防降级校验：`child.Policy >= parent.PolicyFloor`、`child.Scopes ⊆ allowed`、从父 `Matter` 余额冻结子预算、最大嵌套深度 `≤ 4` |
| **2** | **`DispatchStep`** | 构造 `DispatchEnvelope` 派发给 `in_process` / `codex` / `dsh` / `claude` / `a2a` / `deterministic_gate` | 检查资源租约（`worktree` / `gpu` / `quota`）、签发短期 `ScopedToken`、写入 `leases` |
| **3** | **`JoinRuns`** | 声明等待一组子 `Run`（`mode: all | any | quorum(k)` + `timeout_sec`） | 将当前 `Run` 置 `waiting_children` 休眠（0 CPU），任一条件满足或超时即发 `join.resolved` 事件唤醒 |
| **4** | **`WriteBlackboard`** | 向所属 `Matter` 黑板写入结构化摘要（`≤ 800` 字符）+ 不可变内容句柄与 `TrustZone` | 强制执行字数硬上限与敏感词脱敏扫描；写后不可覆写，仅可追加新版本并标记 `supersedes_ref` |
| **5** | **`RouteMessage`** | 向关联 `Thread`（人类可见卡片）、指定 `Envoy` 身份或同 `Matter` 兄弟 `Run` 发送强类型消息 | 经过飞书月配额账本与节流合并器；外部群严禁泄露 `owner` 域句柄 |
| **6** | **`RequestGate` / `RequestHandoff`** | ① 唤起确定性验证器或人类 L2/Ring-0 一键审批；② 触发检查点级 `axis.Handoff` 切换执行器 | 门禁未决前挂起 `Run`（`waiting_gate`）；热切时先吊销旧 `ScopedToken` 并递增 `writer_epoch` |

---

## 3. 五种编排范式的统一落盘与防病灶护栏

| 编排策略 | 对应范式 | 内部状态机（`state_blob`） | 防失控 / 防病灶硬护栏 | 典型适用场景 |
|---|---|---|---|---|
| **`single_agent`** | 单 Agent 自治 | `{turn, max_turns, model_route}` | 轻循环最多 `6` 轮工具 / `60s`；重 Runner 受 `budget_subcap` 约束；只读前台无写权，必须靠 `SpawnRun` 升格 | 日常问答、日程/记忆查询、简单单文件修改 |
| **`supervisor_dag`** | 层级监督 + 有向循环图 | `{nodes: map[id]NodeState, deps, max_retries, active_parallel}` | 强制 DAG 无环检测（重用 `forge` 校验思路）；单节点最大重试 `2` 次（第 2 次自动升格模型）；子 Worker 严格上下文隔离只看显式 `context_refs`；每个写节点必过 `deterministic_gate` | 跨文件工程施工、多路并行调研汇总 |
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

- **取消与预算级联铁律**：父 `Run` 被人类取消或 `Matter` 预算耗尽时，内核沿 `parent_run_id` 树**自顶向下递归取消所有子 `Run`、毫秒级吊销全部子 `ScopedToken` 并向全部活跃子进程组发终止信号**。

---

## 4. 数据面黑板协议（Q6）

### 4.1 `blackboard_entries` 数据结构

```sql
CREATE TABLE blackboard_entries (
    ref_id          TEXT PRIMARY KEY,              -- e.g. 'BB-<UUIDv7>'
    matter_id       TEXT NOT NULL REFERENCES matters(id),
    producer_run_id TEXT NOT NULL REFERENCES runs(id),
    producer_step   TEXT NOT NULL DEFAULT '',
    kind            TEXT NOT NULL,                 -- 'summary' | 'artifact' | 'diff' | 'gate_receipt' | 'audit_finding' | 'evolution_log'
    summary         TEXT NOT NULL,                 -- 硬约束 <= 800 字符（UTF-8 rune），写入前过脱敏扫描
    content_uri     TEXT NOT NULL DEFAULT '',      -- 'strata://...' | 'cas://sha256/...' | 'git://<repo>@<sha>' | 'file://...'
    content_sha256  TEXT NOT NULL DEFAULT '',
    trust_zone      TEXT NOT NULL,
    supersedes_ref  TEXT NOT NULL DEFAULT '',      -- 版本演进链，不覆写旧条目
    created_at      TEXT NOT NULL
);
CREATE INDEX idx_bb_matter ON blackboard_entries(matter_id, created_at);
```

### 4.2 0-LLM 确定性 Context Pack 组装算法

调度层构造 `DispatchEnvelope.ContextPack` 时，严格按 **4 档优先级与 Token 硬上限**确定性拼装（零 LLM 摘要调用）：
1. **Tier 1（必含，不可截断）**：本次 `Step` 的精确目标、作用域白名单 `scopes`、硬验收标准与不可违背红线；
2. **Tier 2（必含，高优先）**：直接上游依赖 `Step/Run` 产出的 `summary`（每条 `≤ 800` 字）及最新失败门禁的精简报错尾部；
3. **Tier 3（句柄索引）**：本 `Matter` 下其余可用黑板条目的紧凑索引表（仅含 `ref_id | kind | 1 行标题 | content_sha256`）；
4. **Tier 4（按需拉原文）**：下游子 Agent 如需查阅某份完整报告、大文件或日志，通过统一本机 MCP Gateway 调用只读工具 `blackboard.read(ref_id, offset, limit)`；Gateway 强制核验 `Token.MatterID == entry.matter_id` 与 `Token.TrustZone` 边界。

---

## 5. 受控闭环自进化架构（RSI · Q10 & Q11）

### 5.1 三环可变边界与放行矩阵

| 环级 | 纳管资产范围 | 施工位置 | 必须通过的裁决门禁 | 放行方式 | 回滚保险丝 |
|---|---|---|---|---|---|
| **Ring-2 声明式快环** | `registry/skills/*.md`、Envoy 模板、**流动民主模型路由权重**（各领域胜率加权） | `ayinosd` 版本化目录 / Git 隔离分支 | 确定性基线回归（格式/脱敏/冒烟用例）+ 正交轻审 | **自动灰度生效** + 必交人类可审计日志 | 版本指针原子回切（秒级） |
| **Ring-1 受控代码外环** | Harness/频道/采集 Adapter、编排 Strategy 参数与模板、记忆检索/索引策略、开源生态 L1 包装 | **投递给物理独立的带外 `ayin-forge`** 在独立 Worktree 施工 | 最高法院确定性全量回归（含 50 题记忆黄金核）+ 目标正交独立审计（异构模型） | **自动灰度发布** + 观察窗 SLO 自主核验 + 必交人类可审计日志 | 带外 `Ops Surface` 保留上一已验二进制/配置快照，护栏击穿秒级自动回滚 |
| **Ring-0 不可变核** | `AyinLink`、`ayin-axis` 核心状态机与权限矩阵、最高法院验证器与评测核、`ayin-forge` 自身 | 带外 `ayin-forge` 独立 Worktree 仅产出候选 SHA | 全量确定性门禁 + 正交独立审计 + 完整 `candidate_sha` 绑定 | **严禁自动生效**；你在**侧边栏 MCP App / 飞书卡片一键批准**（Q11）后才可发布 | 双快照 + 独立应急通路人工/定时回滚 |

### 5.2 流动民主模型路由权重（Ring-2 自动调权防抖动规则）

针对不同任务领域（如 `go_coding` / `architecture_audit` / `zh_writing` / `log_triage`），`ayin-lens` 持续统计各模型在**确定性门禁一次通过率、重试次数、延迟与成本**上的历史表现：
- 权重每 24 小时或每累计 ≥20 条样本重算一次（指数滑动平均，衰减系数 `α = 0.2`）；
- **防抖动硬护栏**：单次调权幅度不超过 `±15%`，任何已启用主力模型保留最低探索权重 `≥ 0.10`，连续失败自动触发熔断降权并记入进化审计日志。

### 5.3 不可篡改的前置 SLO 自主核验协议（解决 Q10 硬约束）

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

**无 LLM 确定性裁决器（`SLOEvaluator`）三态终判逻辑**：
1. **观察窗内实时熔断（每 5 分钟 / 每次故障事件巡检）**：只要任一条 `guardrail_slos` 被击穿（例如出现任何 1 次安全/脱敏失败，或崩溃率超 5%），**无需等待观察窗结束，立即触发自动回滚保险丝**，裁决为 `ROLLED_BACK`；
2. **观察窗结束终审**：
   - `sample_size >= min_sample_size` 且 `target_slo` 达标 且全部 `guardrail_slos` 通过 → 裁决 **`PROMOTED`**（全量切 100% 流量并固化为新基线）；
   - `target_slo` 未达标或护栏失败 → 裁决 **`ROLLED_BACK`**（自动还原至 `rollback_target_rev`，写入失败教训防同类提案死循环重试）；
   - `sample_size < min_sample_size` → 裁决 **`INCONCLUSIVE`**（按保守策略自动回退，记录“样本不足，留待后续合并复测”）。

### 5.4 强制人类可审计日志（Evolution Audit Log）

**铁律**：每一次自进化（无论 Ring-2/1/0，无论最终 `PROMOTED` / `ROLLED_BACK` / `INCONCLUSIVE`），除写入 `lens.db` 结构化遥测外，**必须自动生成一份人类可读的 Markdown 审计记录**（落盘 `docs/rfc/evolution-log/EVO-*.md` 或本地归档 + 通过飞书/Web 推送精简卡片），固定包含 6 个区块：
1. **触发溯源**：是哪批 `trace_id` 报错、人工救火记录或研究雷达简报触发了本次进化；
2. **改动清单**：环级、涉及文件/Skill/路由权重的精确版本 Diff 与候选 SHA；
3. **正交审计与确定性门禁回执**：最高法院门禁命令退出码 + 正交审计角色发现与处置；
4. **量化对照表**：`考前基线 vs 灰度实测 vs 目标 SLO` 精确数字；
5. **系统自主裁决结论**：`PROMOTED / ROLLED_BACK / INCONCLUSIVE` 及确定性判定依据；
6. **一键覆盖操作**：给人类保留的**一键回滚（针对已自动生效项）**或**一键批准/驳回（针对 Ring-0 候选）**按钮与精确版本号。

---

## 6. 主核 `ayinosd` ↔ 物理独立带外 `ayin-forge` 的投递与救援契约

- **物理边界**：`ayin-forge` 维持独立 Python/Go 运行进程与独立 `.local-state/forge.db`（或未来 `/srv/data/ayinos-oob/forge.db`），绝不与 `ayinosd` 共用进程内存与 `axis.db`；
- **单向投递协议**：当 `ayinosd` 决定启动一次 Ring-1 / Ring-0 代码自进化 `Matter` 时，仅通过受限单向接口向 `ayin-forge` 提交一份标准目标包（`goal_id`, `evolution_contract`, `scopes`, `gate_id`, `rollback_target_rev`）；
- **状态回流**：`ayin-forge` 在隔离 Worktree 完成施工、正交审计、确定性门禁与灰度发布后，将 `candidate_sha`、`gate_receipt` 与人类审计日志句柄回传给 `ayinosd` 的 `scheduler_events` 推进 `Matter` 进入观察窗；
- **带外救援**：当 `ayinosd` 因自身缺陷崩溃或连续健康探针失败时，独立守护的 L1 Watchdog 直接回滚 `ayinosd` 至上一个已验版本，并将崩溃 `trace_id` 直接投递给独立存活的 `ayin-forge` 发起诊断修复，不依赖主核在线。

---

## 7. v0.2 必建范围 vs v0.3+ 预留位

| 能力项 | v0.2（单机极瘦开机可用） | v0.3+（按实证扩容） |
|---|---|---|
| 6 原语内核 + `Strategy.OnEvent` 接口 | **必建** | 持续保持内核不可变 |
| 内置编排策略 | **先建 2 个**：`single_agent` + `supervisor_dag` | 补齐 `envoy_group`（飞书智囊团）、`event_actor`、`reflection_debate` |
| `blackboard_entries` + 0-LLM Context Pack + `blackboard.read` MCP | **必建** | 多模态媒体句柄与冷归档透明读取 |
| 闭环自进化（`EvolutionContract` + `SLOEvaluator` + 人类可审计日志） | **必建 Ring-2 闭环**（至少跑通 1 条真实 Skill / 路由权重自进化与 SLO 核验演练） | 接通 Ring-1 自动灰度投递 `ayin-forge` + 前沿研究雷达 + 50 题记忆黄金核 |

---

## 8. 待你批注确认的 4 个细节点

1. **黑板结构化摘要硬上限**：初定每条黑板条目内联摘要上限 `800` 字符（原文全部放数据面靠 `blackboard.read` 按需拉取），这个颗粒度是否合适？
2. **嵌套深度与防死循环硬顶**：初定 `SpawnRun` 最大嵌套深度 `4` 层、`reflection_debate` 最多 `3` 轮、`envoy_group` 默认最多 `6` 轮；是否有调整偏好？
3. **人类可审计日志的推送频率**：Ring-2/Ring-1 自动灰度生效时，你是希望**每次进化实时发一条极简飞书/Web 卡片（带一键撤销）**，还是**仅失败回滚/Ring-0 审批实时推送，成功项按每日一份进化日报汇总**？
4. **进化审计日志存盘位置**：详细人类审计日志存独立运行数据目录（如 `/srv/data/ayinos/evolution-logs/`，不污染代码仓 Git 提交历史），仅重大 Ring-0/架构级 RFC 归档进本仓 `docs/rfc/`，你是否认可？
