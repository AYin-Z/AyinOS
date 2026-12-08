# 演进分诊台与重大变更对抗复审提案（RFC）

本目录按民主集中制治理流程归档 AyinOS 的变更提案与唯一执行决议：

1. **民主提案**：各节点痛点账本或用户主动发起的议题沉淀为结构化提案（优先按人类注意力损耗排序）。
2. **集中议决**：归并冲突并裁决出每轮限额 Top-N 的唯一 RFC，重大架构或边界变更须人类显式批准。
3. **统一执行**：获批 RFC 交由带外工蜂通过 `ops/` 可维护操作面在独立 Git Worktree 实现、评测并发布。

命名建议：`RFC-NNNN-<short-slug>.md`（状态：`Draft` / `Approved` / `Implemented` / `Rejected` / `Superseded`）。

## Phase 1.5 详细架构设计冻结清册（基于 Q1–Q13 总共识）

| 编号 | 文档 | 状态 | 核心覆盖范围 |
|---|---|---|---|
| **RFC-0001** | [RFC-0001-control-plane-scheduler-and-dispatch.md](RFC-0001-control-plane-scheduler-and-dispatch.md) | `Revised Draft (v2)` | 宏观控制面 `ayinosd`、五层对象 DDL、双轨入口（多常驻 Envoy 层 + 重工作直操 + 上行回流感知）、活性超时与 `DispatchEnvelope/Lease` 协议 |
| **RFC-0002** | [RFC-0002-multi-orchestration-and-self-evolution.md](RFC-0002-multi-orchestration-and-self-evolution.md) | `Revised Draft (v2)` | 6 原语执行内核、5 种可插拔策略共存嵌套、黑板定位与 Tier-1 人类覆盖、Ring-0/1/2 闭环自进化（SLO 裁决 + 进化日报）与 Astra 周期性事故复盘 |
| **RFC-0003** | [RFC-0003-five-layer-decoupling-handoff-and-onboarding.md](RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) | `Draft` | 五层正交解耦（Sentinel / 统一本机 MCP Gateway / 单源声明式 Skill & Envoy / Plugin 硬切割 / 薄 Adapter）、双轨热切状态机与外部 Agent（如 ARTEX）双向桥接及纳新二开管线 |
| **RFC-0004** | *(待起草)* | `Planned` | `AyinLink`（Ring-0）向上确定性契约（`status --json` / 抗 1180 MTU 的 R10）、双 Windows 施工顺序与 `Hermesrelay → ayin-node` 演进边界 |
| **RFC-0005** | *(待起草)* | `Planned` | 飞书长连接/CardKit + Authelia 极简 Web 控制台、四档权限心流协议（含恢复 `ayin-forge` 侧边栏一键批准）与 v0.2 验收标准 |
