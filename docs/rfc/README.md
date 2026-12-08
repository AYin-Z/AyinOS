# 演进分诊台与重大变更对抗复审提案（RFC）

本目录按民主集中制治理流程归档 AyinOS 的变更提案与唯一执行决议：

1. **民主提案**：各节点痛点账本或用户主动发起的议题沉淀为结构化提案（优先按人类注意力损耗排序）。
2. **集中议决**：归并冲突并裁决出每轮限额 Top-N 的唯一 RFC，重大架构或边界变更须人类显式批准。
3. **统一执行**：获批 RFC 交由带外工蜂通过 `ops/` 可维护操作面在独立 Git Worktree 实现、评测并发布。

命名建议：`RFC-NNNN-<short-slug>.md`（状态：`Draft` / `Approved` / `Implemented` / `Rejected` / `Superseded`）。

## Phase 1.5 详细架构设计冻结清册（基于 Q1–Q13 总共识）

| 编号 | 文档 | 状态 | 核心覆盖范围 |
|---|---|---|---|
| **RFC-0001** | [RFC-0001-control-plane-scheduler-and-dispatch.md](RFC-0001-control-plane-scheduler-and-dispatch.md) | `Draft` | 宏观控制面 `ayinosd`、五层对象 DDL（`Thread/Matter/Run/Step/Action`）、入口分发器、4 类资源租约与 `DispatchEnvelope/Lease` 唤起协议 |
| **RFC-0002** | [RFC-0002-multi-orchestration-and-self-evolution.md](RFC-0002-multi-orchestration-and-self-evolution.md) | `Draft` | 6 原语执行内核、5 种可插拔编排策略共存与嵌套、黑板数据面、Ring-0/1/2 闭环自进化（SLO 自主核验 + 人类可审计日志）与带外 `ayin-forge` 契约 |
| **RFC-0003** | *(待起草)* | `Planned` | 五层正交解耦（Sentinel / 统一本机 MCP Gateway / 单源声明式 Skill / Plugin 边界）、双轨热切状态机与横向 A2A 契约 |
| **RFC-0004** | *(待起草)* | `Planned` | `AyinLink`（Ring-0）向上确定性契约（`status --json` / 抗 1180 MTU 的 R10）、双 Windows 施工顺序与 `Hermesrelay → ayin-node` 演进边界 |
| **RFC-0005** | *(待起草)* | `Planned` | 飞书长连接/CardKit + Authelia 极简 Web 控制台、四档权限心流协议（含恢复 `ayin-forge` 侧边栏一键批准）与 v0.2 验收标准 |
