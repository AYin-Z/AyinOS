# Changelog

本项目变更记录遵循语义化与可追溯原则。重大架构决策同步登记在 [docs/adr/](docs/adr/README.md)。

## [Unreleased]

### Added
- **2026-12-07**：正式立项 `AyinOS`，建立唯一开发工作区 `/home/ayin/Current_Works/AyinOS`（独立本地 Git 仓 `main` 分支）。
- 建立项目施工纪律（`AGENTS.md`）、立项章程（`docs/project/charter.md`）、唯一进度交接表（`docs/project/status.md`）与脱敏硬件/现役环境基线（`docs/project/environment-baseline.md`）。
- 沉淀截至 2026-12-07 的架构总纲（`docs/architecture/overview.md`）、现役资产收敛矩阵（`docs/architecture/consolidation-map.md`）与 2026 竞品调研（`docs/architecture/market-research-2026.md`）。
- 确立首批架构决策记录：`ADR-0001`（项目范围与仓库边界）、`ADR-0002`（架构核心原则与不可违背底线）。
- 预置 `docs/specs/`、`docs/rfc/`、`registry/`、`packages/`、`adapters/`、`ops/`、`tests/` 目录骨架与职责边界说明。
- **2026-12-07（首轮战略拍板）**：采纳 `ADR-0003`（控制面定制重构自研 + Hermes 先解耦再审视去留）与 `ADR-0004`（本地 GPU 按需拉起 + V1 主从拓扑 + 个人资产图纳入议程）；确立 Phase 0.5 三大前置只读盘点与评估主线（`Audit-1` 控制面与 Hermes 解耦、`Audit-2` 记忆迁移成本与多模态兼容性、`Audit-3` 全域资产盘点与资产图）。
- **2026-12-07（Phase 0.5 实证审计归档）**：完成并归档全部三份只读脱敏审计报告（`docs/audits/audit-1` ~ `audit-3`），形成面向 `ADR-0005`（记忆底座 Option C 混合绞杀 + Langfuse 退役）与 `ADR-0006`（Personal Asset Graph Schema）的完整实证输入。
- **2026-12-07（首轮文档审阅修订与前沿调研）**：按用户批注重写 `README.md`（补全 Ayin 名称由来与初心故事），升级 `AGENTS.md`（融入 Day-1 Ideal、七项工程属性、Deletion Test 与闭环降熵规范），同步核销 Audit-3/环境基线/ADR-0004 中的资产归属与无长期本地 LLM 依赖口径并补充硬盘分区白话解读，重构 Audit-2 客观优劣权衡表并新增 `docs/architecture/memory-and-observability-frontier-2026.md`。
