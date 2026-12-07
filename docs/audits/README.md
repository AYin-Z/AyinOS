# Phase 0.5 只读实证审计归档（Audits）

本目录归档 `AyinOS` 进入 V3 架构冻结与核心协议编写前的三项严格只读、全脱敏实证审计报告（采样日期：`2026-12-07`，并已按用户两轮审阅核销完成事实校准）：

| 编号 | 报告文件 | 承接决策 | 核心结论摘要 |
|---|---|---|---|
| **Audit-1** | [audit-1-hermes-and-control-planes.md](audit-1-hermes-and-control-planes.md) | `ADR-0003` | 查明临时实验进程 `basalt`（22.76 GiB）误落 `hermes-gateway` cgroup 且 `cleanup.conf` 会全局误杀 `acp-bridge`；盘清 36 个 systemd 单元对 `~/.hermes` 的硬耦合；定位 ~1.81 GiB 可立即回收的僵尸控制面内存，以及 12 个无模型 Hermes cron 与 `ayin-control-core` / `ayin-autoloop` / `ayin-paseo` / `/srv/dsh-bridge` 高价值可复用模块。 |
| **Audit-2** | [audit-2-memory-multimodal-and-observability.md](audit-2-memory-multimodal-and-observability.md) | `OD-02 → ADR-0005` | 查明 MemOS 栈占 **10.46 GiB RAM+Swap**（Neo4j 100% 单标签、91.5% 内部 `MERGED_TO`、49.1% 墓碑、无 `id`/`status` 索引、`file_ids=0`，与 Qdrant 漂移 +6,616 幽灵向量），且存在 `memreranker-proxy` 云端外发与 Claude MCP 硬编码凭据隐患；`Langfuse` 已核销从未投产且优雅停机仍占 36.1 GB 盘空间；客观权衡后收敛为 **Option C 混合绞杀路线（先立“感知用户的感知”统一事件湖与多模态索引，在黄金评测集门禁下于 C1 可插拔前沿引擎与 C2 全自研间择优）+ 轻量 `ayin-lens` 溯源方案**。 |
| **Audit-3** | [audit-3-asset-inventory-and-graph.md](audit-3-asset-inventory-and-graph.md) | `ADR-0004 → ADR-0006` | 盘清 108 个项目、128 个服务登记与漂移、EasyTier 3 在线节点与 `ayin-win2`（ONEXPLAYER X1 i）；已按用户批注核销 5 项事实（A80 手表=科研项目资产、东京双机=Hermes 社区资产、额外 Win Relay=代维第三方、`vps-socks-relay`=主人无印象待溯源、无长期本地 LLM 主力），登记个人微信双向接入为远期专题；提出“三源分治 + 7 实体 × 8 有向边 + 确定性编译投影”的 **Personal Asset Graph** Schema。 |
| **Astra-Review-v0.1** | [astra-design-review-v0.1.md](astra-design-review-v0.1.md) | `ADR-0001 ~ 0007` & `v0.1 Plan` | **GPTAstra（`gpt-6.2-astra`）对抗式架构红队复审**：指出开工前必须先修补 **7 项 P0 红线**（Tier-0 管到最后接收方与外派资源级隔离、外部副作用权威回执早于重试、热切交接协议、Win1 真实桌面防间接注入与 Sentinel 诚实分级、SQLite 分 4 库+满盘与跨代恢复、新旧记忆单写者边界、自维护防风暴与 OS 权限级分权）、**8 项 P1 契约盲区**（含飞书 1 万次/月流式算术暴击、50 题评测一票否决与 Restic 前置依赖）及 **P2 `v0.1` 瘦身重排建议**（先交付可断电恢复的单条垂直核心闭环，再按实测收益在 `v0.2` 引入 Forge/AGY 插件与多维驾驶舱）。 |
