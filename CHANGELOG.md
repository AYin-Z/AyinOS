# Changelog

本项目变更记录遵循语义化、可追溯原则；**所有时间条目强制精确到秒级（`YYYY-MM-DD HH:MM:SS +08:00`）**，与 Git 提交时间严格对齐。重大架构决策同步登记在 [docs/adr/](docs/adr/README.md)。

## [Unreleased]

### 2026-12-07

- **`2026-12-07 12:27:18 +08:00`**（`b652c62`）：正式立项 `AyinOS`，建立唯一开发工作区 `/home/ayin/Current_Works/AyinOS`（独立本地 Git 仓 `main` 分支）；落地 `README.md`、`AGENTS.md`、立项章程、唯一进度表、脱敏环境基线、V2.1 架构总纲、现役资产收敛矩阵、2026 竞品调研、首批 `ADR-0001`/`ADR-0002` 与目录骨架。
- **`2026-12-07 12:33:17 +08:00`**（`dd7423b`）：完成首轮战略拍板，采纳 `ADR-0003`（控制面定制重构自研 + Hermes 先解耦再审视去留）与 `ADR-0004`（本地 GPU 按需拉起 + V1 主从拓扑 + 个人资产图纳入议程），确立 Phase 0.5 三大前置只读审计主线。
- **`2026-12-07 12:50:23 +08:00`**（`3a8bdc6`）：完成并归档 Phase 0.5 全部三份只读脱敏实证审计报告（`docs/audits/audit-1` ~ `audit-3`），形成面向 `ADR-0005` 与 `ADR-0006` 的定量事实基线。
- **`2026-12-07 13:32:56 +08:00`**（`4336178`）：吸收首轮审阅批注，首次重写 `README.md` 与 `AGENTS.md`，核销 `Audit-3`/环境基线/`ADR-0004` 中的资产归属与无长期本地 LLM 依赖口径并补充硬盘分区白话解读，重构 `Audit-2` 客观优劣权衡表并新增 `docs/architecture/memory-and-observability-frontier-2026.md`。
- **`2026-12-07 14:13:14 +08:00`**（`a3b9955`）：基于 12 个同类项目愿景调研重写 `README.md`（人话版 Ayin 故事 + 差异化反套话愿景 + 演化时间线）并同步 `charter.md`；将 `AGENTS.md` 贴合项目实际重写并加入开工前归拢散落组件门禁；升级 `overview.md` 至 V3（三张清晰拓扑图 + 全局状态面回流自维护）；拉高 `Audit-2`“感知用户的感知”通用事件源抽象层。
- **`2026-12-07 14:30:40 +08:00`**（`cb93451`）：将 `CHANGELOG.md` 升级为秒级时间戳规范；新增 `docs/engineering/work-domains-and-scaffolding.md`（六大施工域 + 借鉴 ARTEX 意图链的检查点自治脚手架 + 反堆爆与文档防过期门禁）与 `docs/architecture/strategic-horizons.md`（双层注册思考、OS 三阶下沉狂想、家人/朋友/团队多圈层设想与个人微信远期研究）；在 `overview.md` 补齐**前沿研究定期吸收赋能 RSI**与**多维图谱/多层透视图可视化演进策略**，并在 `Audit-3` 与 `status.md` 登记个人微信远期专题。
- **`2026-12-07 14:48:16 +08:00`**（`070a3f7`）：确立借鉴 ARTEX 的统一极简编排引擎 `ayin-forge`（同时服务开发期检查点脚手架与运行期带外蜂群基座，归口 `ops/`）；新增 `docs/architecture/feishu-platform-capabilities-2026.md`（飞书 Card JSON 2.0 / CardKit 流式卡 / 话题群 / 多身份智囊团 / 飞书日历 v4 / 多维表格与云文档 / 个人免费企业配额与五大硬坑实证调研）；完成全仓 30 份文档的“项目之宪”一致性体检与 12 处口径归一（0 死链、0 旧数/旧词漂移）。
- **`2026-12-07 14:58:36 +08:00`**（`ecbeafe`）：将剩余全部待拍板事项落盘为可逐条批注的 `Proposed` 草案——新增 [ADR-0005](docs/adr/0005-memory-strangler-and-lightweight-lens.md)（记忆混合绞杀 + `ayin-lens` 轻量溯源）、[ADR-0006](docs/adr/0006-personal-asset-graph-and-topology-governance.md)（全域个人资产图与三源分治）、[ADR-0007](docs/adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)（Go/TS/Python/SQLite WAL 微内核栈、飞书落地与取消“代表大会”重构为「演进分诊台 / RFC Arbiter」+ `ayin-forge`）及 [Checkpoint v0.1 施工计划](docs/engineering/checkpoint-v0.1-plan.md)，同步更新 `docs/adr/README.md`、`README.md` 与 `docs/project/status.md`。
- **`2026-12-07 15:10:09 +08:00`**（`c99eb40`）：经用户 ELI5 拍板正式采纳 `ADR-0005`、`ADR-0006`、`ADR-0007` 核心方向——确立记忆混合绞杀 + 50 题黄金评测门禁、退役未投产 Langfuse + 内置 `ayin-lens`、飞书混合多身份智囊团、L2 **「演进分诊台 + 重大变更精简双角色对抗复审」**混合治理模式；同步在 `AGENTS.md` / `README.md` 确立 **Human View（`docs/guide/README.md` ELI5 对齐层）vs Agent View（完整底层工程层）** 双视图文档拓扑，全仓统一 L2 措辞，准备提交 **GPTAstra** 执行对抗式底层工程复审。
- **`2026-12-07 15:18:27 +08:00`**（`d347b5d`）：完成 **GPTAstra（`gpt-6.2-astra`）** 全仓只读对抗式架构复审并归档至 [docs/audits/astra-design-review-v0.1.md](docs/audits/astra-design-review-v0.1.md)，定位 7 项 P0 红线级隐患、8 项 P1 契约盲区及 `Checkpoint v0.1` 瘦身重排建议，同步更新 `docs/audits/README.md` 与 `docs/project/status.md`。
- **`2026-12-07 15:33:57 +08:00`**（`124f113`）：完成 **GPTAstra** 两路专项加审并归档——[物理密钥 × 现役 Authelia（`4.39.28-touch3`）三档零打扰心流鉴权](docs/audits/astra-hwkey-flow-review-v0.1.md) 与 [面向 10–30 年超大规模个人数据的记忆与存储演进](docs/audits/astra-hyperscale-memory-review-v0.1.md)（裁决 `D 起步 → A 演进` + 8 条不可逆不变量）；将全部三轮 Astra 红队修补与用户拍板的 **方案 B** 完整吸收进 `ADR-0005/0006/0007`、`checkpoint-v0.1-plan.md`、`overview.md`、`consolidation-map.md`、`docs/guide/README.md` 与 `status.md`（清零 3 处旧文档口径漂移），正式冻结 `Phase 0.5` 基线，就绪启动 `v0.1 / M1`。
- **`2026-12-07 15:39:26 +08:00`**（本次提交）：按用户纠偏校准 V1 权限模型——去掉面向单人个人 OS 过于繁琐的企业级逐项硬件签章，收口为**现役 Authelia（物理密钥登录）+ 本人手机飞书正常审批验收 + 统一现有成熟多级自动审批（`auto_review` 风格）+ 物理密钥仅管核按钮**，把重型逐项硬件签章退为远期多服务对象/团队协作的可选策略插件（契约仅留扩展位），同步更新 `ADR-0007`、`checkpoint-v0.1-plan.md`、`overview.md`、`docs/guide/README.md`、`status.md` 与 `astra-hwkey-flow-review-v0.1.md`。
