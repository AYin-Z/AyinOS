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
| [ADR-0005](0005-memory-strangler-and-lightweight-lens.md) | 记忆底座混合绞杀演进与 `ayin-lens` 轻量溯源方案 | Proposed | 待拍板 |
| [ADR-0006](0006-personal-asset-graph-and-topology-governance.md) | 全域个人资产图（Personal Asset Graph）与三源分治治理 | Proposed | 待拍板 |
| [ADR-0007](0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) | 自研微内核技术栈、参谋交互层飞书落地与演进分诊台确立 | Proposed | 待拍板 |

> 注：`ADR-0005`、`ADR-0006`、`ADR-0007` 当前均为 `Proposed` 草案，供用户在原文内逐条批注拍板；确认修订并通过 GPTAstra 对抗式复审后升级为 `Accepted`。
