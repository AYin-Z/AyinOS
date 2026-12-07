# 施工域划分、高自动施工脚手架与文档保鲜机制

> 本文档定义 AyinOS 进入正式施工后的**并行治理边界、检查点间高自动开发脚手架，以及防文件堆爆 / 防文档过期的工程机制**。

---

## 1. 六大正交施工域（Work Domains）

为支持多 Agent（如 `codex exec`、`dsh`、`Antigravity`）长期并行推进而不互相踩脚，按“单向依赖 + 明确文件写权 + 独立验收命令”将 AyinOS 划分为 **6 个正交施工域**：

| 施工域 | 名称 | 核心写权边界（目录 / 关联仓） | 依赖上游契约 | 独立验证基线 |
|---|---|---|---|---|
| **`D0`** | **Ring-0 网络与跨机传输** | 独立仓 `/home/ayin/Current_Works/AyinLink` + 本仓 `docs/specs/node-capability-manifest.md` 边界 | 无（绝对零向上依赖） | `AyinLink` 单测 + `mihomo -t` + 出口实测 + 回滚保险丝演练 |
| **`D1`** | **存量收敛与带外 Ops Surface** | `ops/`、`registry/assets/`、Wave 0/1 迁移单与散落组件归拢脚本 | `D0` 网络原语、`/srv/ops` 规范 | 只读白名单测试、Schema/脱敏 Linter、`filesystem-check.py` |
| **`D2`** | **不可变微内核与时间流** | `packages/ayin-gate`、`packages/ayin-axis`、`packages/ayin-chronos` | `docs/specs/` 冻结状态机与账本契约 | 事务/幂等单测、崩溃恢复模拟测试（借鉴 `ayin-autoloop/sim`） |
| **`D3`** | **统一环境底座、Harness 适配与跨机能力** | `packages/ayin-vessel`、`adapters/harnesses/`、`registry/harnesses/`、`ayin-node` | `D0` 组网、`D2` 规范会话契约 | `tests/conformance/` 协议一致性黑盒测试套、Sentinel 凭据边界测试 |
| **`D4`** | **通用感知事件源、多模态记忆与溯源状态面** | `packages/ayin-strata`、`packages/ayin-lens`、`adapters/collectors/` | `D2` 事件信封与隐私分级规范 | 0 幽灵向量对账测试、黄金查询评测集（LoCoMo/个人集）、OTel 埋点测试 |
| **`D5`** | **参谋交互层与多端入口** | `Envoy Council` 配置/引擎、`adapters/channels/`（飞书等）、统一 Web 工作台 & 多维透视驾驶舱 | `D2`–`D4` 公开 API/SSE 契约 | 端到端卡片/交互冒烟测试、作用域隔离越权测试、UI 构建与类型检查 |

**并行开发铁律**：
- 跨施工域协作一律通过 `docs/specs/` 冻结契约解耦；单条施工意图（Intent）原则上只写**一个施工域**，禁止跨两个以上施工域做无边界混合改动。
- 任一施工域并行任务均落位在独立 Git Worktree（`/home/ayin/Worktrees/AyinOS/<domain>-<slug>`）。

---

## 2. 借鉴 ARTEX 的统一编排基座：`ayin-forge`（开发脚手架 = 带外蜂群基座）

> **Canonical Implementation 收敛裁决**：**“开发期的检查点自治施工脚手架”与“运行期的带外维护蜂群 Agent（Worker Bee Swarm）”本质上是同一个工程问题**（输入分别是 `Version Checkpoint` 与 `演进分诊台 RFC`，执行过程完全一致：按依赖拆原子 Intent → 独立 Worktree 并发执行 → 跨 Worker Trace 互查 → 真实测试门禁 → 写回 Verified Fact → 灰度/合入）。因此两者统一复用同一套极简编排引擎 **`ayin-forge`**（归口 `ops/`，物理隔离于主运行面），绝不造两套平行编排器。

### 2.1 对 ARTEX 意图链编排的源码借鉴与取舍（借架构，不 Fork 整仓）

基于本地 [ARTEX](file:///home/ayin/Current_Works/ARTEX/README.md) 架构实读，其最值得 `ayin-forge` 吸收的 **4 项精髓**是：
1. **双图分离（静态真值图 × 动态推进图）**：ARTEX 用共享“资产图”记事实、独立“探索图”记 `goal → intent → fact → finding` 推进链；映射到 `ayin-forge`，即 **“施工域/资产契约图（静态真值）” × “任务意图推进图（`Checkpoint/RFC → Intent → Verified Fact`）”**；
2. **事件驱动 + 无状态 Planner + 共享依赖 Todolist**：Planner 每次唤醒都是全新短上下文会话（彻底杜绝长对话失忆与上下文腐化），只读当前依赖 DAG 与最新已验证 Fact，只把**前置条件已被测试/构建真实满足**的下一步 `Intent` 放进 Frontier 队列；
3. **Worker 单意图即领即走**：每个施工/维护工蜂只领 1 条有严格边界的 `Intent`，在隔离 Worktree 内实现、跑真实测试、写回结构化证据（commit SHA、diff 摘要、验证输出、新发现阻塞）即退出；
4. **跨 Worker 过程级检索（`search_all_worker_traces`）**：当工蜂 B 碰到某个环境坑或接口细节时，可直接检索同任务内其他工蜂的过程 Trace，不必人工充当传声筒或重复踩坑。

**为什么只吸收其架构模式，而不直接拿 ARTEX 整仓做带外蜂群底座？**
- **避免 L3 重型渗透测试包袱**：ARTEX 为 AGPL-3.0 协议且深度绑定渗透测试领域（Kali / MITM 代理 / CA 证书 / 漏洞实体 Schema / `norma SDK`），直接二开违背 `ADR-0002` 的“严控 L3 Fork”原则；
- **严守带外层极简铁律（“谁来修工蜂？”）**：带外维护引擎必须比主运行面更简单、更低熵、更迟钝——用极简自研 `ayin-forge` 提炼上述 5 个核心原语，并直接挂接无 LLM `Ops Surface`（`guard/intercept` 权限门禁），远比维护一个魔改渗透框架稳健得多；
- **绝不走“满地过程 Markdown”的老路**：历史原型 `ayin-control-core` 根目录散落了 40+ 份过程报告，严重污染仓库可读性。

### 2.2 落地形态：薄 Git 声明 + 本地 SQLite 过程账本

```text
人工拍板 Version Checkpoint (目标 + 验收硬门槛 + 预算上限)
        │
        ▼
[无状态 Planner 唤醒] 读最新 main 契约 + 本地 forge.db 依赖 DAG
        │  仅对前置 Fact 已满足的节点派发原子 Intent (锚定唯一施工域 D0–D5)
        ▼
[Worker (codex / dsh) 在独立 Worktree 领取单条 Intent]
        │  1. 自动注入最新 main 该域 Spec + 关联 ADR（防读旧文档）
        │  2. 可只读检索同检查点其他 Worker 的 activity trace
        │  3. 编码 → 跑该域真实单测/类型检查/Lint → 产出原子 Commit
        ▼
[确定性门禁 + 独立复审]
        │  类型/测试/脱敏/文档新鲜度全绿 → 合入 checkpoint 分支 → 写回 Verified Fact
        │  └─ 若触发产品决策 / 跨契约变更 / 连续失败超预算 → 挂起该分支并继续其他独立 Intent
        ▼
到达 Version Checkpoint → 产出 1 份极简验收摘要 → 人类审阅拍板合入 main
```

- **入 Git 的文件极度克制（控复杂度、防堆爆）**：
  - 全仓只维护一份施工域配置 + 每个版本检查点最多 **1 份**紧凑的检查点规范（完成后归档摘要进 `status.md` 与 `CHANGELOG.md`，不保留碎片过程报告）；
- **不入 Git 的过程账本（`.local-state/forge.db`，SQLite WAL）**：
  - 记录所有 `Intent` 状态、依赖 DAG、每个 Worker 的每步 `activity` Trace（支持跨 Worker 检索）、测试日志索引与成本计数；零污染 Git 历史，随时可查可恢复。
- **高自动与高可用边界**：
  - **检查点之间无需人工干预**：依赖满足自动流转、单次瞬时失败有限重试、单条阻塞不影响其他并行施工域；
  - **强护栏防失控**：任何修改未批准契约、触碰现役生产服务、破坏脱敏门禁或超出预算上限的 Intent 均自动挂起，等待检查点人类裁决。

---

## 3. 文档防堆爆与防过期机制（Doc Freshness Guard）

多 Agent 并行开发最大的隐性杀手之一，是 **Worker 读到落后于代码的过期文档**。落地三条硬机制根治该问题：

1. **SSOT 减面原则**：凡是能直接从代码类型、JSON Schema、`registry/` 或 `/srv/ops/inventory/` 自动生成或读取的事实，**绝不在 Markdown 里手写第二份副本**，把需要人工同步的文档面压到最小。
2. **契约文档新鲜度门禁（机器强制）**：
   - `docs/specs/` 下的核心契约与施工域边界文档统一声明元数据（`domain`、`covers_paths`、`last_verified_commit`）；
   - 在合并门禁（CI / pre-commit / 独立复审脚本）中自动检测：**如果某次提交修改了公开接口、Schema、目录归属或已拍板架构边界，却未同步更新对应 `docs/specs/`、`docs/project/status.md` 或 `CHANGELOG.md`，门禁直接阻断合并**。
3. **Worker 启动自动上下文锚定**：
   - 脚手架启动任何 Worker 前，强制从最新 `main` HEAD（而非过时分支）提取该 `Intent` 关联的施工域 Spec、相关 ADR 与依赖域接口摘要，并校验 `status != superseded`，从源头杜绝多 Agent 读取陈旧文档。
4. **文档总量与生命周期巡检**：
   - 任何设计文档被新版本替代后必须显式标注 `Superseded by ...` 或合入正文删除旧段，禁止长期保留相互矛盾的 V1/V2/V3 平行文档。
