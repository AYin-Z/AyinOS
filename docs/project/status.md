# AyinOS 项目进度与唯一交接状态

> 本文档是 `AyinOS` 的**唯一进度、待拍板清单与跨会话交接真相源**。所有状态更新直接维护本文件，禁止另建平行状态报告。

- **最后更新**：2026-12-07（Asia/Shanghai）
- **当前阶段**：`GPTAstra 对抗式工程复审完成（7 P0 / 8 P1 / v0.1 瘦身重排建议）→ 等待用户对 v0.1 瘦身范围一键确认后吸收补丁并开工 M1`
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
- [x] **M0.9 用户 ELI5 核心拍板 + GPTAstra 对抗式红队复审完成**：用户正式拍板 `ADR-0005/0006/0007` 核心方向并确立 `Human View`（[docs/guide/README.md](../guide/README.md)）vs `Agent View` 双视图拓扑；`gpt-6.2-astra` 完成全仓只读对抗复审并归档至 [astra-design-review-v0.1.md](../audits/astra-design-review-v0.1.md)（命中 7 项 P0 红线、8 项 P1 契约盲区与 `v0.1` 瘦身重排方案）。

---

## 2. 核心架构决策台账

| 编号 | 决策主题 | 当前结论 / 审计建议 | 状态 / 落盘 |
|---|---|---|---|
| **OD-01** | 现役四套控制面收口与单入口路线 | 复用可用部件，大刀阔斧定制二开/自研 AyinOS 统一控制面与单入口；Audit-1 已完成 Hermes 解耦盘点与复用模块清单。 | `已拍板` → [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md)（待补交互模型与微内核语言栈拍板） |
| **OD-02** | 记忆层（`MemOS` vs 新底座）与 `Langfuse` / `ayin-lens` 取舍 | **已拍板**：新建轻量原始记录仓并跑，用 50 条真实黄金题考赢现役 MemOS 才下线旧的（保留随时外插开源记忆引擎口子）；清理未投产 Langfuse（释放 36.1 GB NVMe），内置极轻 OTel `ayin-lens`。 | `已拍板` → [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md)（工程细则送 Astra 审） |
| **OD-03** | 本地模型与 16 GB VRAM 策略 | **已核销现状**：当前无任何长期服务依赖本地 LLM，`Qwen4-35B-A3B` 仅为 12-07 上午临时实验品；未来本地推理/多模态统一走**按需拉起 + 显存独占租约**。 | `已拍板` → [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) |
| **OD-04** | V1 节点拓扑与 Personal Asset Graph | **已拍板**：个人 5 节点核心与非个人/代维资产边界已核销；三源分治零双写、7 实体 × 8 有向边 Schema 与脱敏门禁细节交 GPTAstra 复审。 | `已拍板` → [ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md)（工程细则送 Astra 审） |
| **OD-05** | 自研微内核栈、飞书落地与 L2 混合治理 | **已拍板**：飞书采用混合式多身份（3–4 核心独立 App + 外派独立最小权限 App + 其余卡片头衔）；L2 采用**「演进分诊台 + 重大变更精简双角色对抗复审」**混合模式；并确立 **Human View（`docs/guide/`）vs Agent View** 双视图文档拓扑；Go/TS/Python/SQLite WAL 与 `ayin-forge` 底层栈交 GPTAstra 复审。 | `已拍板` → [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)（工程细则送 Astra 审） |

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

1. **待用户 10 秒确认**：确认是否采纳 [GPTAstra 复审](../audits/astra-design-review-v0.1.md) 的 `Checkpoint v0.1` 瘦身重排建议（先做“归拢基线 → 冻结最小跨域契约 → 跑通一条断电可恢复垂直核心闭环 → 故障演练验收”，将 `ayin-forge` 侧边栏插件与多维驾驶舱按实测收益后移至 `v0.2`）；
2. 吸收全部 7 项 P0 与 8 项 P1 工程硬修复（含 SQLite 分 4 库、Tier-0 终点拦截、热切交接契约、Win1 沙箱/独立确认、飞书月配额账本、自维护 OS 权限分权与文档承诺一致性校核）至对应 ADR / `docs/guide/` / 施工计划；
3. 正式进入 `v0.1 / M1`（散落组件归拢台账 + 抽取旧 `ayin-control-core` 257 项行为基线样例）→ `M2`（冻结 4 组最小跨域契约）→ `M3~M5`（单条可恢复闭环与故障演练）。

## 5. 远期专题候选（明确不纳入 Phase 1）

以下构想已完整记录于 [strategic-horizons.md](../architecture/strategic-horizons.md)，一期仅保留极轻接口/字段预留，不拉入首期施工范围：
- 个人微信双向/主动接入专项研究（一期保持 `ayin-wechat` 只读归档不动）；
- 服务与项目双层注册自动投影；
- 从用户态向不可变定制 Linux 镜像 / AI-Native OS 的三阶下沉演进；
- 家人/朋友共享生活域、受托代维域与跨 AyinOS 实例联邦协作；
- 基于单一数据源的多维图谱 / 多层透视图交互式架构可视化看板；
- 前沿领域研究定期吸收雷达（Frontier Research Radar → L2 演进分诊台/对抗复审 → RSI）。
