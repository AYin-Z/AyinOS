# 演进分诊台与重大变更对抗复审提案（RFC）

本目录按民主集中制治理流程归档 AyinOS 的变更提案与唯一执行决议：

1. **民主提案**：各节点痛点账本或用户主动发起的议题沉淀为结构化提案（优先按人类注意力损耗排序）。
2. **集中议决**：归并冲突并裁决出每轮限额 Top-N 的唯一 RFC，重大架构或边界变更须人类显式批准。
3. **统一执行**：获批 RFC 交由带外工蜂通过 `ops/` 可维护操作面在独立 Git Worktree 实现、评测并发布。

命名建议：`RFC-NNNN-<short-slug>.md`（状态：`Draft` / `Converged` / `Approved` / `Implemented` / `Rejected` / `Superseded`）。

---

## 核心总览与 Phase 1.5 架构决议（先读这四份）

- **一页产品与架构总蓝图**：[master-blueprint.md](../architecture/master-blueprint.md)（六部署边界的四块日常视图、4 前沿创新支柱、八项待验独立导出目标、反转分层 DAG、4 规范里程碑、防膨胀裁剪表与懒采集外部记忆）
- **统一命名字典与全景图**：[canonical-glossary-and-map.md](../architecture/canonical-glossary-and-map.md)（`Converged (v3)` · 全仓唯一命名准绳）
- **核心新增 ADR**：
  - [ADR-0008：Tier-0 二维隐私拆分与权威 SpaceACL](../adr/0008-tier0-egress-split-and-space-acl.md)（修订 `ADR-0005`：`T0_LOCAL_ONLY` / `T0_TRUSTED_API` [DeepSeek & 阿里云百炼官方直连] / `T1_OWNER_CLOUD` / `T2_SHAREABLE`，`egress-policy.yaml` 锁死 Ring-0，`axis.db` 权威 IAM）
  - [ADR-0009：模块化 Monorepo 与产品抽离规范](../adr/0009-modular-monorepo-and-product-extraction.md)（修订 `ADR-0001`：`go.work`、纯 Go `modernc.org/sqlite`、8 大可抽离模块 `github.com/ayin-os/ayin-*`、反转 Tier 0–3 DAG 与 `AyinLink` 四阶段 SOP 归并）

---

## Phase 1.5 详细架构设计冻结清册

以下六篇均已纳入 `d28d701` 审计后的文档基线。实施状态见[项目交接](../project/status.md)，各版本放行依据见[总蓝图 §4.1](../architecture/master-blueprint.md)。

| 编号 | 文档 | 状态 | 核心覆盖范围 |
|---|---|---|---|
| **RFC-0001** | [RFC-0001-control-plane-scheduler-and-dispatch.md](RFC-0001-control-plane-scheduler-and-dispatch.md) | `Converged (v3)` | 宏观控制面 `ayinosd`、五级对象与权威 IAM DDL（`axis.db`）、`DomainClock` vs `RuntimeMonotonicClock`、双轨入口与双向接管、开库前 profile 隔离、旧库迁移、boot_id/cgroup 恢复 与 `DispatchEnvelope/ScopedToken` |
| **RFC-0002** | [RFC-0002-multi-orchestration-and-self-evolution.md](RFC-0002-multi-orchestration-and-self-evolution.md) | `Converged (v4)` | 6 原语执行内核与 `v0.2` 2 种硬交付策略（`single_agent` + `supervisor_dag`）、单空间派生、数值污点与可空 `producer_run_id`、`ContextPackAssembler`/`RouterPolicy`/`SLOEvaluator` 接口、`lens` 原始去偏信号与 Ring-0 `egress-policy.yaml` 保护 |
| **RFC-0003** | [RFC-0003-five-layer-decoupling-handoff-and-onboarding.md](RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) | `Converged (v5)` | 五层正交解耦、五档分层沙箱（`S1` 私有挂载继承最高秩、禁通用 egress.sock + `S2`/`S2-VM`）、无密钥 `external_prod` 代理、服务端绑定 `ScopedToken`、污点安全热切换、`Persona × SurfaceCap × SpaceACL` 与生产禁用态 Middleware |
| **RFC-0004** | [RFC-0004-ayinlink-ring0-and-cross-node.md](RFC-0004-ayinlink-ring0-and-cross-node.md) | `Converged (v3)` | `AyinLink`（Ring-0）全机智能代理/多隧道聚合、向上 5 确定性原语（含 `advertised_subnets[]` 与 `standalone` 降级）、锁死 `ayin-win2 → ayin-win1` 异步推行顺序、遗留 `:9090` 生产放行前置与 `ADR-0009` 归并路径 |
| **RFC-0005** | [RFC-0005-surfaces-cockpit-and-permission-flow.md](RFC-0005-surfaces-cockpit-and-permission-flow.md) | `Converged (v2)` | 嵌入式 Thin SPA `#1`（`//go:embed` `:8780` + 独立预览源 `:8781` + CSWSH 防御）、飞书 CardKit 2.0（规范会话键）+ IDE/飞书只读深链至 Forge 独立认证页，逐 Run 预览与生产动词表、`--demo-mode`、`WS /api/v1/stream` 与 v0.2.x 只读 Trace/溯源抽屉 |
| **RFC-0006** | [RFC-0006-strata-pipeline-and-data-plane.md](RFC-0006-strata-pipeline-and-data-plane.md) | `Converged (v2)` | `AyinStrata` 全链路（[ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) 二维隐私、`strata-{user,system}.db`、四层记忆湖演进、`MemoryBackend` + `CRR/MRR`）、MemOS 6 阶段洗涤（原件本机隔离、全件先定级、逐版本双向差集）、`/srv/vol1` 拓扑（含 `/srv/vol1/eval/`）与上线后懒采集外部 Agent 记忆（`authority_rank = 40`） |
