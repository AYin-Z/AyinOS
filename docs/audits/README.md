# Phase 0.5 只读实证审计归档（Audits）

本目录归档 `AyinOS` 进入 V3 架构冻结与核心协议编写前的三项严格只读、全脱敏实证审计报告（采样日期：`2026-12-07`）：

| 编号 | 报告文件 | 承接决策 | 核心结论摘要 |
|---|---|---|---|
| **Audit-1** | [audit-1-hermes-and-control-planes.md](audit-1-hermes-and-control-planes.md) | `ADR-0003` | 查明 `basalt`（22.76 GiB）误落 `hermes-gateway` cgroup 且 `cleanup.conf` 会全局误杀 `acp-bridge`；盘清 36 个 systemd 单元对 `~/.hermes` 的硬耦合；定位 ~1.81 GiB 可立即回收的僵尸控制面内存，以及 12 个无模型 Hermes cron 与 `ayin-control-core`/`ayin-autoloop`/`ayin-paseo`/`dsh-bridge` 高价值可复用模块。 |
| **Audit-2** | [audit-2-memory-multimodal-and-observability.md](audit-2-memory-multimodal-and-observability.md) | `OD-02 → ADR-0005` | 查明 MemOS 栈占 **10.46 GiB RAM+Swap**（Neo4j 100% 单标签、91.5% 为内部 `MERGED_TO`、49.1% 墓碑、无 `id`/`status` 索引、`file_ids=0`，与 Qdrant 漂移 +6,616 幽灵向量），且存在 `memreranker-proxy` 云端外发与 Claude MCP 硬编码凭据高危漏洞；Langfuse 已停机仍占 36.1 GB NVMe；**强烈推荐 Option C（混合绞杀演进：保留 Qdrant + 建 `ayin-strata` 多模态事件湖与双时态图谱 + 本地按需 GPU 提炼）+ 退役 Langfuse**。 |
| **Audit-3** | [audit-3-asset-inventory-and-graph.md](audit-3-asset-inventory-and-graph.md) | `ADR-0004 → ADR-0006` | 盘清 108 个项目、128 个服务登记与漂移、EasyTier 3 在线节点 + `ayin-win2`（ONEXPLAYER X1 i）+ 独立海外 VPS + `tokyo-*`/`autodl`/外部项目节点与盲区清单；提出“三源分治 + 7 类实体 × 8 类有向边 + 确定性编译投影”的 **Personal Asset Graph** 声明式 Schema。 |
