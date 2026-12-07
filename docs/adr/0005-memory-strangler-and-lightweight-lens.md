# ADR 0005: 记忆底座混合绞杀演进与 `ayin-lens` 轻量溯源方案

- **状态**：`Accepted`（核心方向与验收底线已拍板；底层工程细则进入 GPTAstra 对抗复审）
- **决策日期**：2026-12-07
- **关联决策与依据**：收口 `OD-02`；依据 [Audit-2](../audits/audit-2-memory-multimodal-and-observability.md) 与 [2026 前沿记忆与轻量可观测性调研](../architecture/memory-and-observability-frontier-2026.md)

## 1. 背景与问题

1. **MemOS 现实错配**：现役 MemOS 四容器占 `10.46 GiB` RAM+Swap（Neo4j 100% 单标签 `:Memory`、91.5% 内部 `MERGED_TO`、无 `id`/`status` 索引、`file_ids=0`，与 Qdrant 漂移 `+6,616` 幽灵向量），且因本地 27+ 补丁陷入 L3 分叉并导致微信同步中断 13 天、`memreranker-proxy` 外发云端。与此同时，直接手写简陋记忆库存在召回质量逊于成熟开源方案的真实风险。
2. **Langfuse 资源失衡**：Langfuse 六容器已核销从未真正投产，优雅停机前占 ~8.3 GiB RAM，停机后仍占 `36.1 GB` NVMe（ClickHouse 单卷 27.05 GB）；但**可解释性与可溯源性**是 AyinOS 的核心刚需。

## 2. 决策内容（已拍板）

1. **记忆底座采纳 Option C（混合绞杀演进）——先收数据主权层，再以评测门禁替换语义层**：
   - **不可变数据主权层（AyinOS 自持）**：建立模态无关的 **Universal Sensory Envelope（“感知用户的感知”）** 不可变事件湖（`env.user.*` 与 `env.system.*` 物理分域）、多模态资产与时空索引（`media_assets` / `media_spans`，原生兼容图文、长录音时间戳与未来智能眼镜连续关键帧）、版本绑定用户纠错账本（物理优先于模型摘要）以及 `privacy_tier` 硬边界。
   - **保留高性价比向量底座**：继续 L1 黑盒复用现有 `qdrant-docker`（开启 `int8`/binary 量化、`on_disk` HNSW 与 Named Vectors `text`/`visual`/`audio_summary`，以 `tx_outbox` 保证 0 幽灵向量）。
   - **语义检索与图演进子路线（推荐 C2 起步 + 预留 C1 插槽）**：
     - 抽象统一 `MemoryBackend` 接口；
     - 一期以 **C2** 落地（Qdrant Named Vectors + SQLite/PG 双时态实体-事件图 + FTS5 + 轻量 PPR 多跳 + RRF 融合，零 Neo4j JVM 内存债），同时保留随时以 L1 黑盒横向对比接入 **C1**（如 Graphiti / Hindsight / EverMemOS / 纯净版 MemOS）的能力；
     - **硬切流门禁**：必须通过公开基准子集（LoCoMo / LongMemEval）+ **50–100 条 Ayin 个人黄金查询集**评测且综合表现不低于现役 MemOS 基线，方允许最终下线 `neo4j-docker`、`memos-api-docker`、`redis-docker` 与 `memreranker-proxy`。
   - **隐私与向量化边界**：Tier-0 严禁出境数据（微信原文、未脱敏私密录音）仅允许确定性 SQL/FTS 或经 `ADR-0004` 按需拉起的本地模型/本地 Embedding 处理，彻底斩断第三方云端重排外泄路径。

2. **`ayin-lens` 可解释与可溯源方案（退役未投产 Langfuse）**：
   - **主链路自建极轻 `ayin-lens`**：嵌入 AyinOS 核心守护进程，暴露标准 **OTLP/HTTP** 接收端点，将全链路 `trace_id`（意图 → Envoy → Harness/Model → 跨机工具调用 → 精确引用记忆 ID/原件 → 费用 → 审批回执）以及全局系统状态/报错流（`env.system.*`）写入本地 SQLite WAL（常驻 `<100 MiB`，磁盘 `<1 GB` 轮转），并在运维驾驶舱内嵌可解释溯源视图；
   - **退役未投产 Langfuse**：在 Wave 0 获批后正式移除已停机的 6 个 Langfuse 容器与 `36.1 GB` 卷/镜像，并更新宿主机巡检白名单；
   - **按需离线评测外挂**：因底层采用标准 OTel，未来专项做复杂 Prompt/RAG 离线对比实验时，可随时按需拉起单容器 **Arize Phoenix（SQLite 模式，~512 MiB）**，用完即关。

## 3. 备选方案与取舍理由

- **未选 Option A（原位保留加固 MemOS）**：无法摆脱单标签 `:Memory` 与 4–5 GiB 常驻开销，难以原生承载未来多模态视频/时空流；
- **未选 Option B（一次性 Big-Bang 重写）**：14 个上游读写方同时切换风险过高，缺少影子对比与评测兜底；
- **未选常驻 Langfuse / OpenObserve**：Langfuse 8–16 GiB RAM 代价与 45 GiB 宿主机冲突；OpenObserve 虽轻（1–2 GiB）但缺少 AyinOS 业务血缘原生绑定。

## 4. 影响与后续动作

- 拍板后立即冻结 `docs/specs/universal-sensory-envelope.md`，并在施工域 `D4` 启动 `ayin-strata` + `ayin-lens` V0.1 与个人黄金评测集构建；
- Wave 0 安全止血（封堵 `memreranker-proxy`、`0.0.0.0:9119`、清理 Claude MCP 硬编码 Neo4j 凭据及 Langfuse 36.1 GB 磁盘）单独生成确认单，待用户逐项批准后执行。
