# AyinOS 项目进度与唯一交接状态

> 本文档是 `AyinOS` 的**唯一进度、待拍板清单与跨会话交接真相源**。所有状态更新直接维护本文件，禁止另建平行状态报告。

- **最后更新**：2026-12-07（Asia/Shanghai）
- **当前阶段**：`Phase 0.5 草案收口 → 等待用户批注拍板 ADR-0005/0006/0007 与 Checkpoint v0.1 施工计划，经 GPTAstra 复审后进入 Phase 1`
- **开发入口**：`/home/ayin/Current_Works/AyinOS`（`main` 分支）
- **生产部署**：`null`（无新增常驻服务，未改动任何现役生产服务）

---

## 1. 已完成里程碑

- [x] **M0.1 概念架构基线（V2.1）**：完成五平面分层、双形态节点、可维护操作面与工蜂解耦、民主集中制代表大会、时间流引擎、上游注册表与 Feature Card 概念设计。
- [x] **M0.2 Ring-0 边界审视**：确立 `AyinLink` 作为零向上依赖底座的定位及四个待预留接口边界。
- [x] **M0.3 2026 社区与商业竞品调研**：完成六大赛道全景扫描与四条直接架构反哺。
- [x] **M0.4 真实环境盘点与现实校准**：完成 `ayin-server` 硬件/内存/显存水位、设备网与现役服务资产初盘。
- [x] **M0.5 正式立项与唯一工作区落盘**：建立 `/home/ayin/Current_Works/AyinOS` 独立 Git 仓、`AGENTS.md`、初始 ADR（`0001`、`0002`）与 `/srv/ops` 登记。
- [x] **M0.6 首轮战略拍板（OD-01 / OD-03 / OD-04）**：固化 [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md) 与 [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)。
- [x] **M0.7 Phase 0.5 三项只读实证审计全部完成并归档**：
  - [Audit-1：Hermes 与存量控制面解耦审计](../audits/audit-1-hermes-and-control-planes.md)
  - [Audit-2：记忆底座迁移成本、多模态兼容性与可观测性审计](../audits/audit-2-memory-multimodal-and-observability.md)
  - [Audit-3：全域个人资产盘点与 Personal Asset Graph 提案](../audits/audit-3-asset-inventory-and-graph.md)
- [x] **M0.8 V3 架构与工程基线收敛 + 全仓“项目之宪”一致性清理**：完成 V3 三图总纲、施工域与统一 `ayin-forge` 编排设计、远期战略边界落盘、2026 前沿记忆/可观测调研、[飞书开放平台深度调研](../architecture/feishu-platform-capabilities-2026.md)，并完成全仓 30 份文档 0 死链 0 口径漂移统一清理。

---

## 2. 核心架构决策台账

| 编号 | 决策主题 | 当前结论 / 审计建议 | 状态 / 落盘 |
|---|---|---|---|
| **OD-01** | 现役四套控制面收口与单入口路线 | 复用可用部件，大刀阔斧定制二开/自研 AyinOS 统一控制面与单入口；Audit-1 已完成 Hermes 解耦盘点与复用模块清单。 | `已拍板` → [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md)（待补交互模型与微内核语言栈拍板） |
| **OD-02** | 记忆层（`MemOS` vs 新底座）与 `Langfuse` / `ayin-lens` 取舍 | **Audit-2（修订版）+ 2026 前沿调研已收敛为 Proposed 草案**：采纳 **Option C（混合绞杀演进）**（先收数据主权层，保留 Qdrant，C2 起步 + 预留 C1 插槽 + 黄金评测硬门禁），主链路自建极轻 OTel `ayin-lens`，Wave 0 退役未投产 Langfuse。 | `Proposed 草案待批注` → [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md) |
| **OD-03** | 本地模型与 16 GB VRAM 策略 | **已核销现状**：当前无任何长期服务依赖本地 LLM，`Qwen4-35B-A3B` 仅为 12-07 上午临时实验品；未来本地推理/多模态统一走**按需拉起 + 显存独占租约**。 | `已拍板` → [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) |
| **OD-04** | V1 节点拓扑与 Personal Asset Graph | V1 主从拓扑已定；Audit-3 已按用户批注核销 4 项归属，三源分治零双写、7 实体 × 8 有向边 Schema 与脱敏门禁已成文。 | `Proposed 草案待批注` → [ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md) |
| **OD-05** | 自研微内核技术栈、飞书落地与演进分诊台 | 建议 **Go 单二进制微内核/`ayin-node`/`ayin-forge` + TS/React 可视化与 AGY MCP App + Python 外环 + SQLite WAL**；飞书走长连接 + 话题群 + CardKit v1 + 混合多身份 + `[Ayin 拟定]` 辅助日历；L2 将“代表大会”重构为「演进分诊台 / RFC Arbiter」。 | `Proposed 草案待批注` → [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) |

---

## 3. 审计暴露的高优现实隐患（仅记录，未经授权绝不擅动）

1. **P0 安全与隐私隐患（Audit-2）**：
   - `memreranker-proxy` 监听 `0.0.0.0:8001` 并将 MemOS 检索查询与候选文档外发至第三方云端 `memos.memtensor.cn`；
   - `~/.hermes/mcp-servers/memos-mcp/server.py`（供 Claude Code 使用）存在硬编码明文 Neo4j 凭据直连 `:7474`；
   - `hermes-dashboard` 以 `0.0.0.0:9119 --insecure` 裸奔且重复拉起 5 个 stdio MCP。
2. **P0 稳定性与误杀隐患（Audit-1）**：
   - `basalt`（22.76 GiB）落在 `hermes-gateway.service` cgroup 内，`KillMode=mixed` 会导致重启网关时 `SIGKILL` 杀掉本地模型；
   - `hermes-gateway.service.d/cleanup.conf` 会在停服时全局 `pkill node.*_npx`，误杀 `acp-bridge`；
   - 36 个 systemd 单元依赖 `~/.hermes/hermes-agent/venv` 或 `~/.hermes/scripts/`，迁移前严禁删动 `~/.hermes`。
3. **P1 内存与磁盘减熵空间（Audit-1 / 2 / 3 合计）**：
   - 经授权按 Wave 0 清理僵尸控制面（~1.81 GiB）+ 将 `basalt` 独立按需化（22.76 GiB）+ 退役 Langfuse（~36.1 GB NVMe）+ 后续下线 Neo4j/MemOS API/Redis（~10.1 GiB RAM+Swap），可彻底根除 15 GiB Swap 满载并释放 **50+ GB NVMe**。
   - 另发现 `/srv/apps/freevideo`（49 GiB 含 15 GiB 模型）落在每日备份域内、`ayin-wechat` 同步因 `simple_struct.py` 哈希漂移已中断 13 天、`MEMORY.md`/`USER.md` 再次逼近 4,400/2,750 字符硬上限。

---

## 4. 下一阶段路线（Phase 1）

1. 用户逐一批注并拍板 [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md)、[ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md)、[ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) 与 [Checkpoint v0.1 施工计划](../engineering/checkpoint-v0.1-plan.md)；
2. 修订定稿后由 **GPTAstra** 对全套设计执行一轮对抗式架构复审，排查前期遗漏会导致后期灾难的隐性缺陷并吸收修正；
3. 按 [Checkpoint v0.1 施工计划](../engineering/checkpoint-v0.1-plan.md) 进入 `M1`（搭通 `ayin-forge` + Antigravity MCP App 双图可视化插件）→ `M2`（履行 `AGENTS.md 1.1` 散落组件归拢台账 + 冻结 `docs/specs/` + 自动化门禁）→ `M3~M5`（`D1~D5` 隔离 Worktree 并行自治施工与人类交付包生成）。

## 5. 远期专题候选（明确不纳入 Phase 1）

以下构想已完整记录于 [strategic-horizons.md](../architecture/strategic-horizons.md)，一期仅保留极轻接口/字段预留，不拉入首期施工范围：
- 个人微信双向/主动接入专项研究（一期保持 `ayin-wechat` 只读归档不动）；
- 服务与项目双层注册自动投影；
- 从用户态向不可变定制 Linux 镜像 / AI-Native OS 的三阶下沉演进；
- 家人/朋友共享生活域、受托代维域与跨 AyinOS 实例联邦协作；
- 基于单一数据源的多维图谱 / 多层透视图交互式架构可视化看板；
- 前沿领域研究定期吸收雷达（Frontier Research Radar → L2 代表大会 → RSI）。
