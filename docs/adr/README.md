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

> 注：待拍板的 `OD-02`（记忆与可观测性）、`OD-04` 后续（Personal Asset Graph Schema）及 `OD-05`（微内核语言栈与飞书多身份落地形态）将在确认后依次固化为 `ADR-0005`、`ADR-0006`、`ADR-0007`。
