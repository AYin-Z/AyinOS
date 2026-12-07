# 架构决策记录（ADR）索引

所有经用户拍板的不可轻易推翻或需显式替代的架构边界、技术选型与旧服务处置结论，均按编号沉淀于本目录。

## 编写规范

- 使用 [0000-template.md](0000-template.md) 模板，文件名格式 `NNNN-kebab-case-title.md`。
- 状态仅允许：`Proposed` / `Accepted` / `Superseded by ADR-NNNN` / `Deprecated`。
- **禁止静默覆盖已采纳 ADR**；若后续推翻或修正，新增编号 ADR 并在旧文档头部标注替代关系。

## 已登记列表

| 编号 | 标题 | 状态 | 决策日期 |
|---|---|---|---|
| [ADR-0001](0001-project-charter-and-repo-boundary.md) | 项目立项范围、唯一开发入口与跨仓边界 | Accepted | 2026-12-07 |
| [ADR-0002](0002-architectural-principles-and-invariants.md) | 核心架构分层原则与不可违背工程底线 | Accepted | 2026-12-07 |
| [ADR-0003](0003-control-plane-consolidation-and-hermes-decoupling.md) | 控制面重构自研路线与 Hermes 功能解耦前置 | Accepted | 2026-12-07 |
| [ADR-0004](0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) | 本地 GPU 按需调度策略与 V1 主从节点拓扑 | Accepted | 2026-12-07 |
| [ADR-0005](0005-memory-strangler-and-lightweight-lens.md) | 记忆底座混合绞杀演进与 `ayin-lens` 轻量溯源方案（含超大规模 `D→A` 演进与 8 条不变量） | Accepted | 2026-12-07 |
| [ADR-0006](0006-personal-asset-graph-and-topology-governance.md) | 全域个人资产图（Personal Asset Graph）与三源分治治理（登记 ≠ 授权） | Accepted | 2026-12-07 |
| [ADR-0007](0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) | 微内核栈、物理密钥 × Authelia 心流鉴权、飞书混合多身份与 L2 混合治理 | Accepted | 2026-12-07 |

> 注：`ADR-0001 ~ 0007` 已经全部用户拍板并完整吸收 **GPTAstra 三轮红队复审**（首轮总审 + 物理密钥心流校准 + 10–30 年超大规模记忆研讨）的全部工程修补，正式冻结为 `v0.1` 施工基线。
