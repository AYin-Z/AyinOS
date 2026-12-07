# AyinOS 项目进度与唯一交接状态

> 本文档是 `AyinOS` 的**唯一进度、待拍板清单与跨会话交接真相源**。所有状态更新直接维护本文件，禁止另建平行状态报告。

- **最后更新**：2026-12-07（Asia/Shanghai）
- **当前阶段**：`Phase 0.5 · 核心路线已拍板，进入三大前置盘点与评估`（尚未进入内核编码与现役服务切流）
- **开发入口**：`/home/ayin/Current_Works/AyinOS`（`main` 分支）
- **生产部署**：`null`（无新增常驻服务，未改动任何现役生产服务）

---

## 1. 已完成里程碑

- [x] **M0.1 概念架构基线（V2.1）**：完成五平面分层、双形态节点、可维护操作面与工蜂解耦、民主集中制代表大会、时间流引擎、上游注册表与 Feature Card 概念设计。
- [x] **M0.2 Ring-0 边界审视**：确立 `AyinLink` 作为零向上依赖底座的定位及四个待预留接口边界。
- [x] **M0.3 2026 社区与商业竞品调研**：完成六大赛道全景扫描与四条直接架构反哺。
- [x] **M0.4 真实环境盘点与现实校准**：完成 `ayin-server` 硬件/内存/显存水位、设备网与现役服务资产初盘。
- [x] **M0.5 正式立项与唯一工作区落盘**：建立 `/home/ayin/Current_Works/AyinOS` 独立 Git 仓、`AGENTS.md`、初始 ADR（`0001`、`0002`）与 `/srv/ops` 登记。
- [x] **M0.6 首轮战略拍板（OD-01 / OD-03 / OD-04）**：固化 [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md)（重构自研统一控制面 + Hermes 先解耦再审视）与 [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)（本地 GPU 按需拉起 + V1 主从拓扑 + 资产图纳入议程）。

---

## 2. 核心架构决策台账

| 编号 | 决策主题 | 当前结论 | 状态 / 落盘 |
|---|---|---|---|
| **OD-01** | 现役四套控制面收口与单入口路线 | 复用可用组件，大刀阔斧定制二开/自研 AyinOS 统一控制面与单入口；**先对 Hermes 及附着功能做彻底解耦盘点**，再独立裁决去留/降级/拆组件重构。 | `已拍板` → [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md) |
| **OD-02** | 记忆层（`MemOS` vs 轻量架构）与 `Langfuse` 取舍 | 不盲目迁移或保留；**先定量评估记忆迁移工作量**，并重点对比两者对**未来超级 AI 多模态记忆及长期演进**的兼容性。 | `评估前置` → 见 **Audit-2** |
| **OD-03** | 本地 `Qwen4-35B-A3B` 与 16 GB VRAM 策略 | **按需拉起（On-Demand）** + 显存租约/批处理调度，不作 24h 常驻进程。 | `已拍板` → [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) |
| **OD-04** | V1 节点拓扑与资产盘点 | V1 先做**主从拓扑**；同步将**全域资产盘点与资产图（Asset Graph）设计**纳入正式议程。 | `已拍板（拓扑）` → [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)；资产图见 **Audit-3** |

---

## 3. 当前主线：三大前置只读盘点与评估（Phase 0.5）

在动手画 V3 实施架构图与冻结 `docs/specs/` 之前，按证据优先原则依次推进三项只读评估（每项产出结构化报告落盘于 `docs/architecture/` 或 `docs/project/`）：

1. **Audit-1 · Hermes 与存量控制面解耦盘点**（承接 `ADR-0003`）
   - 彻底清点 `Hermes` 本体与附着其上的全部业务、8 个 Profile、飞书/微信/TG/Napcat 通道、cron/Magic/备份任务、MCP 与 Langfuse 钩子；
   - 同步拆解 `ayin-paseo`、`ayin-control-core / ayin-autoloop`、`wemux`、`dsh-web` 中**值得复用的模块/代码**与**可剥离的历史包袱**；
   - 产出逐项《解耦与处置决策表》（保留适配 / 拆组件复用 / 降级 / 退役）。
2. **Audit-2 · 记忆底座迁移成本与多模态兼容性评估**（承接 `OD-02`）
   - 实测本机 `MemOS`（Neo4j 节点/边规模、Qdrant 向量规模、Redis、Dream checkpoint、全部上下游读写方）的真实资产量与迁移工作量；
   - 从**多模态记忆（文本/图片/录音/未来智能眼镜视频帧/实体-时间图谱）**、资源占用、防投毒/纠错契约、可维护性四个维度，对比“保留并加固 MemOS”与“新一代轻量多模态分层记忆底座”（及混合演进路线）；
   - 顺带评估 `Langfuse` 的资源成本与替代/按需运行策略，最终支撑 `ADR-0005` 拍板。
3. **Audit-3 · 全域个人资产盘点与“资产图（Asset Graph）”方案设计**（承接 `ADR-0004`）
   - 盘清系统拓扑内的全部节点（物理机、云 ECS/VPS、移动/穿戴端、容器宿主机、专网出口、网盘/备份仓、外部账号与数据源）；
   - 设计可版本化、脱敏声明式的 **Personal Asset Graph** 模型（打通 `/srv/ops/inventory/`、`AyinLink` 与 `AyinOS` 调度/驾驶舱视图）。

---

## 4. 后续路线（Phase 1）

完成 Audit-1 ~ Audit-3 并拍板 `ADR-0005`（记忆与观测）及 `ADR-0006`（资产图与节点模型）后：
1. 冻结 **AyinOS V3 现实落地架构图** 与 **分阶段旧服务解耦/退役路线图**；
2. 编写 `docs/specs/` 核心契约（Harness Adapter / Node & Asset Graph / Ingestion Event / Ops Surface / Upstream Registry / Chronos Ledger）；
3. 启动 Phase 1 最小闭环施工（优先带外 `Ops Surface` + 资源减熵 + 自研统一控制面骨架）。

---

## 5. 风险与现场阻断提示

- **高优先级现场隐患**：`ayin-server` 当前内存 33 GiB / 45 GiB、**Swap 15 GiB / 15 GiB（仅剩 742 MiB）**。已拍板本地 `basalt` 未来改为按需拉起（`ADR-0004`），但在用户显式下达运维操作指令前，本阶段全部保持只读审计，不擅自停启任何现役服务。
- **跨项目并行提醒**：`AyinLink` 停在 P1 Step 3C（`ayin-win1` 模式 A 准备），继续在其独立仓库推进。
