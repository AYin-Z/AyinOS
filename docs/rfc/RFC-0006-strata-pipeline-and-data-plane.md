# RFC-0006：`ayin-strata` 全链路详细设计、MemOS 洗涤切流与数据面规范

- **状态**：`Converged (v2)`（Phase 1.5 冻结基线 · 已收口全部红队 P0/P1 修复与已拍板决策）
- **日期**：2026-12-08
- **关联共识**：
  - [ADR-0005（Option C 混合绞杀与 8 条超大规模不变量）](../adr/0005-memory-strangler-and-lightweight-lens.md)
  - [ADR-0008（Tier-0 二维隐私拆分与权威 SpaceACL）](../adr/0008-tier0-egress-split-and-space-acl.md)
  - [ADR-0009（模块化 Monorepo、`modernc.org/sqlite` 与产品抽离）](../adr/0009-modular-monorepo-and-product-extraction.md)
  - [AyinOS 总蓝图](../architecture/master-blueprint.md) · [统一命名字典 v3](../architecture/canonical-glossary-and-map.md) · [Wave 0–W5 实名维护决策单](../guide/wave0-confirmations.md)
- **已有代码底座**：[packages/strata/strata.go](../../packages/strata/strata.go) · [packages/strata/replica.go](../../packages/strata/replica.go)（Tier 1 零内部依赖纯 Go 叶包，统一使用 `modernc.org/sqlite`）

---

## 1. 核心数据面三轨硬切割：个人十年记忆仓 vs 业务 ETL 暂存区 vs 评测/演示隔离仓

本 RFC 将数据面彻底切为三条**物理与生命周期完全隔离**的轨道，彻底杜绝「临时 GB 级脏包撑爆 `/` 仅余 62 GiB 余量」或「评测/演示脚本触碰私人 `Tier-0` 记忆」两类灾难：

| 数据面轨道 | 物理落位 | 生命周期与真相语义 | 典型数据与硬隔离规则 |
|---|---|---|---|
| **轨道 A：`AyinStrata` 个人与系统十年记忆仓** | 热库：`/srv/data/ayinos/strata/{strata-user.db,strata-system.db}` + `core-blocks/`<br>温/冷层与大容量 CAS：`/srv/vol1/strata/{cas,lake,revocations}/`（待 `U06` 签字启用） | **十年长期不可变真相源**；严格物理分离 `env.user.*`（`strata-user.db`）与 `env.system.*`（`strata-system.db`）；严守 [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md) 8 条超大规模不变量 | 微信聊天与媒体台账、`ayin-magic` 录音/笔记、`ayinosd` 对话与决策、MemOS 洗涤后的 ~20,975 条独有事实、上线后懒采集的外部 Agent 记忆、未来 AI 眼镜多模态流 |
| **轨道 B：`Business Staging` 业务 ETL 暂存区** | `v0.2` 过渡期 `/srv/data/ayinos/staging/<matter_id>/`（`/` 达 `83%` 硬拒绝）；`U06` 后迁至 `/srv/vol1/staging/<matter_id>/`（配额 `70 GiB`） | **任务级临时工作数据面（默认 72h TTL，Restic 排除）**；严禁写入 `strata-*.db`，验收后仅归档清洗代码与核验回执 | 校内平台微信 GB 级原始包、Excel/CSV 导出表、清洗死信队列（DLQ）、幂等导入检查点 |
| **轨道 C：`Eval / Demo` 临时物理隔离仓** | `/srv/vol1/eval/`（配额 `90 GiB`，Restic 排除）或临时 `--data-dir <ephemeral>` | **独立 `ayinosd --data-dir` 进程实例独占**；仅 eval profile 使用 `eval:*`，Demo 使用独立合成空间；零权限读取生产 `strata-user.db` 或 `/srv/data/ayinos/secrets/` | SWE-bench/τ-bench/AgentDojo/LoCoMo 评测数据、Cassette 录制集、4C 2027 `--demo-mode` 剧本数据；**离线 Trace Synthesizer 默认硬阻断一切 `Tier-0`（`T0_*`）记录**，除非经人工显式脱敏放行 |

---

## 2. 二维正交访问模型与四层认知记忆湖（`EgressClass ⊥ SpaceACL`）

### 2.1 二维正交访问控制（依据 [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md)）

彻底修正 v1 将「数据可去往哪类算力」与「哪个群/项目能看」混成一维 `Tier-0/1/2` 的结构缺陷，拆为两个完全正交的维度：

1. **维度一 · `EgressClass`（数据敏感度与允许出境的算力终点，严格全序格）**：
   $$\text{T2\_SHAREABLE}\;(0) \;<\; \text{T1\_OWNER\_CLOUD}\;(1) \;<\; \text{T0\_TRUSTED\_API}\;(2) \;<\; \text{T0\_LOCAL\_ONLY}\;(3)$$
   - **`T0_LOCAL_ONLY`（严格本地零出网）**：带 `#local-only` 标记的个人日记、敏感医疗/财务记录等（注意：真实 API Key / SSH 密钥绝不进入 `strata`，仅存 `/srv/data/ayinos/secrets/`）。**仅允许本机 SQL/FTS5、本机 CPU/ONNX 与本机 GPU（`127.0.0.1` + ADR-0004 GPU 租约）**；本机 GPU 忙或停机时，严格退回本地确定性 FTS5 并标记 `local_llm_unavailable=true`，**绝不静默降级至任何云端 API**。
   - **`T0_TRUSTED_API`（修正后的默认 `Tier-0`）**：微信原文、`ayin-magic` 私密录音转写、私人 `ayinosd` 对话、私人好友群记录。允许所有 `T0_LOCAL_ONLY` 目标 **加上** `registry/providers/egress-policy.yaml` 中显式认证的 **合规官方直连 API（`trust_class = official_compliant_direct`：DeepSeek Official `api.deepseek.com`、阿里云百炼 Official `dashscope.aliyuncs.com`）**；**硬禁一切第三方中转站/聚合代理（OneAPI/NewAPI/relay）与遗留 `memos.memtensor.cn`（`memreranker-proxy`）**。
   - **`T1_OWNER_CLOUD`（主人域海外官方云）**：工程讨论、架构 RFC、去敏科研/课程笔记。额外允许主人配置的海外官方直连（OpenAI / Anthropic / Gemini Official，经 `AyinLink` `sg_strict`）。
   - **`T2_SHAREABLE`（已脱敏可共享）**：公开文档、开源规范、已脱敏对外摘要或受权外部协作群/好友群回复。
   - **单调传染与显式降密**：一切派生物（切片、摘要、实体、事实、向量、报错）强制继承上游输入的 `max(input.egress_rank)`；降密绝不原地修改，必须通过带审计回执（`T0_* → T2_SHAREABLE` 须人类 L2 批准）的签名 **`DeclassificationEnvelope`** 在目标空间发布新脱敏事件。
   - **Ring-0 策略锁死**：`registry/providers/egress-policy.yaml` 显式归类 **Ring-0 不可变资产**（严禁 Ring-2 自进化修改），由 `Sentinel` 按主机名 + TLS SNI + `AyinLink` 路由强制校验。

2. **维度二 · `SpaceACL`（知识空间隔离与 ReBAC-Lite 授权，唯一真源在 `axis.db`）**：
   - 规范空间前缀：`owner:personal`、`owner:inbox`、`social:friend:<slug>`（多好友群天然互斥，新增群仅插 1 行）、`project:<slug>`、`research:<slug>`、`external:<slug>`（硬上限 `T2_SHAREABLE`，绝不可存 `T0_*`）、`system:<slug>`（物理隔离于 `strata-system.db`）、`eval:<slug>`（物理隔离实例）。
   - **单一 IAM 真源**：`spaces`、`space_edges`、`space_grants` 三张权威表统一由 **`axis.db`** 维护（使用独立 Ring-0 IAM 声明初始化），确保 `strata-user.db` 离线重建时 `axis` Stage 0 `PolicyFloor` 依然完整可用；删除旧草案多余的 `allow_cross_egress` 字段（降密仅走 `DeclassificationEnvelope`）；明确 `space_edges` 的 `subspace_of` 严格**仅向下继承**（父空间授权覆盖子空间，绝不允许子 Worker 反向穿透父空间）。

3. **服务端绑定联合裁决（零信任客户端 Header）**：
   - 严禁 `MCP Gateway` 相信任何客户端传入的 `DestClearance` Header；`DestClearance` 与 `SpaceCeilings` 必须在 `DispatchStep` 时由控制面根据 `Sentinel` 解析出的目标路由**服务端签入 `ScopedToken`（`jti`）**。
   - 每次 get/search/timeline/open_blob 先在 Strata 快照取候选版本并缓冲。交付由装配层在 ADR-0008 的共享围栏内执行：Axis 校验最新 grant_epoch 与实际 grant，Strata 复核版本仍为活动头且无墓碑，重新核对接收方清关，先提交 Run 数值污点后才释放字节。任一步失败即丢弃；流按块执行。单个 SQLite 快照仅覆盖一个库。v0.2 拒绝跨空间持久化派生物，除非人类显式签发脱敏发布；未来混合派生须逐一核验 source_spaces[] 的全部授权。
     $$\text{Permit}(P, D, R) \iff \text{HasActiveGrant}(P, R.\text{space\_id}, \text{op}) \;\land\; R.\text{egress\_rank} \le \min\big(\text{GrantCap}, \text{DestClearance}(D), \text{SurfaceCap}(P)\big) \;\land\; \neg\text{Revoked}(R) \;\land\; \text{IsActiveHead}(R)$$

### 2.2 五段式全链路与四层认知记忆湖（`v0.2` 极瘦起步 → `v0.25/S1` 深化 → `v0.3+` 十年冷湖）

```text
  [Stage 1 · 多源采集]                 [Stage 2 · 洁净与定级]            [Stage 3 · 分层存储 (D → A)]
  • ayinosd 对话/黑板 (v0.2)       ─┐  • 完整原件先扫描、脱敏定级     • L0/L1 热层 (v0.2):
  • ayin-magic / wechat 只读桥     ─┼→ • 硬切块上限 <= 8,000 字符          strata-{user,system}.db (WAL+FTS5)
  • MemOS 洗涤迁徙 (v0.25/S1)      ─┤  • 2D 定级 (EgressClass⊥SpaceACL)    + CAS + core-blocks/*.md (<100 MiB)
  • 外部 Agent 懒采集 (v0.25+/v0.3)─┤  • 反投毒标记 (external=rank 40)   • L1/L2 语义图谱 (v0.25/S1):
  • 未来穿戴/眼镜多模态流 (v0.3+)  ─┘                                       Qdrant strata_hot_v2 (int8) + SQLite
                                                                            双时态 KG (Go CSR PPR) + episodes
                                                                         • 冷湖 (v0.3+): Parquet + DuckDB
                                                                                        │
  [Stage 5 · 纠错/遗忘/防复活]  ◄───────(跨故障域单调撤销水位线)────────── [Stage 4 · 受控消费 (零幽灵)]
  • corrects_version 权威纠错 (rank=100)                                 • 唯一入口: MCP Gateway + ScopedToken
  • 4 阶段诚实遗忘 (read_blocked→online_copies_cleared→keys_or_media_disposed→backups_expired)                     • 4 通道 RRF (FTS5/Qdrant/PPR/Core)
  • 空目录恢复强制先重放撤销水位 (MRR = 0%)                               • 交付前复核授权、当前版本与墓碑
```

1. **信封版本分支**：当前机器 Schema 仅接受 `schema_version="1.0"`，必填 privacy_tier 且拒绝额外字段。v0.2 实现以 `oneOf` 按常量版本分流：1.0 保持原验证器；2.0 独立闭合字段集，沿用事件 ID、source/version、时间与原空间，再要求整数 egress_rank、memory_layer（raw_event、episode、semantic_fact、procedural、declassification）、authority_rank（100 人类纠错、80 用户直说、50 已核验、40 外来历史、30 模型派生），派生物必填 evidence_ids 与 recipe_id。读取 v1 时保留原件，默认映射为 raw_event、低权威、rank 3；仅可信的明确分类可按 ADR-0008 发布新版本。空间无法核实则隔离、无 grant；未知版本/混搭字段拒绝。双版本正反样例和历史记录幂等回放通过后才启用 v2 写入。
2. **热层硬门禁（`v0.2` 必建，`< 100 MiB` RAM）**：
   - `Store.Put` 与 SQLite `CHECK(length(text) <= 8000)` 双重拦截超长文本；通过全件预检与定级的洁净大文本/日志/录音落 CAS（`PutOriginal`），仅以有界 `chunks`（默认 `≤ 4,000` 字、200 字重叠）挂 `parent_blob_id` 入 FTS5。
   - **修复 v0.1 `Store.Search` 缺口**：查询在单事务快照内强制过滤 `revocations`（`read_blocked` 起）与被 `corrects_version` 取代的旧版本，实现**读取侧零可见幽灵**。
   - **Scoped Core Blocks**：用 `/srv/data/ayinos/strata/core-blocks/<space_slug>/*.md`（Git 可审计）替代触顶的 4,400 字单一 `MEMORY.md`，按活跃空间按需加载。
   - **4 档诚实媒体回执**：继续严格维持 `reference_received → bytes_verified → local_durable → independent_replica_verified`，绝不伪造备份状态。
3. **语义与双时态图谱深化（`v0.25 / S1`，零 Neo4j / 零 JVM）**：
   - 新增 `episodes`、`entities`、`facts`（双时态 `valid_from/valid_to/observed_at/superseded_by` + `evidence_json` 非空约束 + `quarantine_flag` + SQL 层禁止夜间巩固覆写 `authority_rank = 100` 的人类纠错）与 `media_spans`。
   - 内存 Go CSR 2-hop Personalized PageRank（暖缓存 p95 `< 5ms`，见总蓝图 §5、`< 50 MiB` RAM）+ Qdrant `strata_hot_v2`（`int8` 量化、`on_disk` HNSW、`MemLimit=1G`，本地 RTX 5060 Ti 嵌入，按 `(space_id, egress_rank, model_recipe)` 隔离，换模型仅做 **rank-only RRF** 严禁裸距离混排）。
   - 夜间巩固严格按 `(space_id, egress_rank)` 分批（`T0_LOCAL_ONLY` 仅走本地 GPU 租约），整批校验通过后才推进游标（根治旧 MemOS `402` 跳过游标故障）。
4. **冷湖与长周期跨引擎迁移（`v0.3+`）**：
   - 当热库超过 `4 GiB` / `2M` 事件或年度封存时，单发布者导出不可变 **Apache Parquet** 段 + Bloom 过滤器 + 冷去重键索引，经独立 DuckDB 双读校验后原子翻页 `manifest.v1.json`；多模态视频关键帧按需挂接嵌入式 LanceDB（`v1.0+`）。
   - Axis 拥有消费方 `MemoryBackend` 接口。Strata 以本域类型提供 Ingest/Search/Correct/Revoke/VerifyProvenance/Export/Restore，Tier 2 或装配层转换类型并投递授权事件；Strata/Lens 均不导入 Axis 命名类型。
5. **遗忘回执**沿用机器契约 `read_blocked → online_copies_cleared → keys_or_media_disposed → backups_expired`。先登记撤销并阻断所有读取，再按来源版本清点热库、CAS、FTS、向量、KG、core-blocks（含版本历史）、黑板摘要、上下文/交接包、Trace、缓存、冷段与仍可读旧快照；隔离区中仍含该版本的原件列入受限保留/处置清单。每一在线副本清除并验真后才进入第二态；第三态需密钥/介质处置回执，最后等待所有备份保留窗到期并核销，缺证据停在上一态。
   - 空目录恢复先关闭受影响空间，从独立于旧快照的权威撤销发布者取得**可验证的最新水位**（校验发布者身份、单调序号、链头与新鲜性）。完整重放至该水位并重建/验查派生索引才开放。独立源离线、过期、分叉或低于已知水位一律保持关闭；一条自洽旧哈希链不能证明最新。

### 2.3 现代湖仓与大数据演进阶梯（Zero-JVM Open Lakehouse：`Scale Tier 0 → 3`）

Zero-JVM 限于本机常驻运行面。外部 Spark/Trino 集群自备 JVM、容量与算力，并服从数据出境许可。Tier 1 超出本机 300 GiB 配额及 Tier 2/3 均以独立容量就绪为前提。每个 (space_id, coverage_window) 只有一个已发布的权威 manifest/generation，指向确定引擎的快照；Iceberg 元数据和 Lance 索引不独立推进覆盖窗。跨引擎先固定来源水位、导出与补齐增量，双读核对 ID/版本/行数/摘要、墓碑及查询，再 CAS 切换清单。保留旧代只读至回退窗口结束，回退前补齐切换后的增量与最新撤销水位，验证后 CAS 回旧引擎。

| 演进档位 | 数据量级与窗口 | 权威存储与开放表格式 | 计算 / 流控 / 检索引擎 | 常驻开销与演进触发条件 |
|---|---|---|---|---|
| **`Scale Tier 0`** (`v0.2`) | `< 50M` 行 / `< 100 GiB` | `strata-{user,system}.db`（SQLite WAL + FTS5）+ CAS | `ayinosd` 纯 Go 单写者；Day-1 冻结湖仓不变量：`UUIDv7`、`(space_id, ingest_date)` 分区键、不可变追加 + `revocations` 水位、`SegmentArchiver` / `MemoryBackend` 端口 | **`0` 新增常驻大数据进程**（热核 `< 100 MiB`） |
| **`Scale Tier 1`** (`v0.3`) | `50M–1B` 行 / `100 GiB–2 TB` | `/srv/vol1/strata/lake` 开放 **Apache Iceberg / 版本化 Parquet (Zstd)** + **Lance**（多模态/向量列存） | 按需拉起 **DuckDB / DataFusion / Polars** 执行 SIMD 向量化压缩（compaction）、Z-order/分区裁剪与离线重算 | **`0 MiB` 空闲常驻内存**；热库 `> 4 GiB` / `> 2M` 事件或年度封存触发 |
| **`Scale Tier 2`**（多模态/眼镜规模） | `1B–10B+` 行 / `2–50 TB` | S3 兼容对象存储（本地 NAS / **RustFS** / MinIO / 加密云冷层）承载同一 Iceberg + Parquet + Lance 湖 | 轻量零 JVM 流式背压队列（**NATS JetStream** 或 Redpanda）承接异步 ASR/关键帧流水线 + **LanceDB**（盘原生多模态向量）或盘量化 Qdrant 分片 | 按需启用对象存储与流控；不改 `Envelope v2.0` 与上层 MCP 契约 |
| **`Scale Tier 3`**（科研/集群规模） | `10B+` 行 / 集群批实验 | 存算完全分离：将同一套 **Iceberg + Parquet + Lance** 开放数据湖直接挂载至外部算力集群 | **Ray Data / Daft / Spark / Trino** 直读开放湖执行全历史重嵌入、多模态特征提取或校内 GPU 集群大规模实验 | 按覆盖窗显式迁移与验证；实验产出经标准化 `recipe_id` 回流 |

- **不可变列存文件上的隐私物理擦除（防复活 + 物理清除双保险）**：
  1. 删除请求先发布撤销水位，热、冷与恢复读取均执行阻读。
  2. P4 按分区重写，剔除已撤销行，核验后 CAS 切换 manifest；依 §2.2 清点并清除旧段及全部在线派生副本后才能签发 `online_copies_cleared`。

---

## 3. MemOS 六阶段腐化洗涤与 Option C 无损绞杀协议（`v0.25 / S1 → v0.3+ S3`）

在 U06 批准和挂载身份核验后，才启动只读取证和洗涤。原始取证与普通业务 staging、CAS 和备份集分开；现役 MemOS 的切流、退役仍须经过影子比对、盲评和主人独立签字。

### 3.1 Pre-S0 / S0 六阶段洁净洗涤管线（根治历史腐化）

1. **Stage 0 · 固定取证截止点**。对图、向量及载荷取得同一逻辑 cutoff 的只读一致快照，记录各源快照 ID、水位、时间、计数和摘要，无法证明同一截止点则停止。盘点基线为 67,219 节点、102,382 边、71,431 点。完整原件含 8,227 个内联数组保留可重建字节；哈希后剥离向量的视图标记为有损。原件只进入 `/srv/vol1/strata-quarantine/`（计入 strata 配额），以独立本机密钥加密，仅主人及专用离线清洗身份可读。生产服务无挂载；排除常规 Restic、异地镜像、索引和日志。保留至 S3 与回退窗结束（取两者较晚者），经主人签核销毁隔离密钥/副本并留回执；未签核则继续本机封存。
2. **Stage 1 · 全件预检及互斥分桶**。先在隔离区扫描完整原文/元数据，跨字段和切片边界识别凭据、PII 与本机标记；生成脱敏版本并复核空间、等级、来源版本，未定级或未通过继续本机隔离。扫描未命中不构成云许可。随后对固定快照中的每个物理节点按首个命中规则记唯一桶（保留物理行键，重复逻辑 ID 仍分行）。依次为 B1 非活跃或测试空间（deleted 另出撤销清单）、B2 上游 Magic/微信映射、B3 cron 来源、B5 DreamDiary、B6 InsightMemory、B4 明确独有对话/手工事实、B7 未分类。B2 与上游版本核对，B3 留隔离，B5/B6 降权核验来源，B7 禁止入常规管道。报告各桶实数及明细，断言无交集、无漏行、总数恰为 **67,219**，同一快照重跑结果一致。基线数不符须重新核定截止点，禁止补差。
3. **Stage 2 · 重号与近重**。按来源和空间裁决重复 ID，任一副本 deleted 即先阻读整组；盘点中的 13 组/39 个节点需逐组核对。内容相同可合并，冲突保留版本交人工复核。用 SHA-256、MinHash（J ≥ 0.90）与 30 天窗向量近重（cos ≥ 0.96）做去重，保留证据映射，不覆盖原件。
4. **Stage 3 · 洁净输出切片**。仅对 Stage 1 已完整扫描、脱敏且正向定级的版本分块；盘点中的 550 个巨型节点（最大 2.22M 字）也须先处理整件。普通 CAS 仅存洁净版本，FTS 仅收有界洁净块（默认 4,000 字、重叠 200、硬限 8,000）。各块继承整件最高秩与空间。常规 CAS、FTS、云 API 和异地备份均拒绝原始或未定级字节；洁净仍须满足对应目的地策略。
5. **Stage 4 · 受控语义标注**。按 Stage 1 定级与 ADR-0008 做最终路由：rank 3 仅本机；rank 2 仅获准的官方直连或本机；rank 0/1 同样按实际目的地校验。标注替代链、Dream 来源与隔离状态，InsightMemory 由人工核验。
6. **Stage 5 · 双向逐键对账与重嵌**。以 `(source_instance, space, ID, version, status)` 输出图→向量、向量→图的差集表；先按原始行计重，再按逻辑键匹配。绑定冻结的跨库来源映射（同一逻辑源的两份投影共用 source_instance，另列实际存储引擎）；无法映射的键单列待归因。分别列重复、缺失、多余、陈旧版本及状态不符，逐条映射处置及证据。全量差 4,212、活跃数差 6,616、SkillMemory 类型差 1,781 仅作总量校核。只在新集合本地重嵌洁净切片，双向核对预期点位键与版本均无差异。3–5 分钟为总蓝图 §5 的待测目标。

### 3.2 Option C 绞杀四阶段门禁（含正式抗腐化评测指标）

| 阶段 | 排期 | 核心动作与量化退出判据 |
|---|---|---|
| **S0 · 洗涤入湖** | `v0.25 / S1` | 执行 §3.1 六阶段管线；退出须同时满足：7 桶守恒 `== 67,219`、`16,290` 撤销已入表、`0` 条 `>8k` 切片、双向逐键差集报告 `ghost-reconciliation-report.json` 100% 归因、现役 MemOS 零改动证明。 |
| **S1 · 14 天影子并跑** | `v0.25 / S1` | 单向投影新事件（绝不回写旧 MemOS、绝不派生用户动作）；连续 14 天热窗 SQLite vs Qdrant 差集 `== 0`。 |
| **S2 · 50 题黄金盲评** | `v0.25 / S1` | 以不可变 `private-bench` profile 的独立只读进程挂载同一截止点的冻结私有快照与只读 **50 题黄金集**，两臂仅在获准空间内做配对盲评。生产库、Forge、Ops 零写入，零外部动作。逐题合并题目与实际输入的最高 `egress_rank`，推理仅可走本机 GPU 或 ADR-0008 签审的合规直连 API（rank 3 限本机 GPU），参见 [RFC-0001 §2.1](RFC-0001-control-plane-scheduler-and-dispatch.md)。两臂同时报告**`CRR`（纠错留存率）**、**`MRR`（已删复活率，另按总蓝图 §5 的 100 个删除样本验证正常读和旧快照恢复均为 0/100）**、**`WPR`（临时绕过固化率）** 与 $\Delta_{\text{rot}}$。`strata` 主召回胜出且任何越权/复活/纠错失效实行**一票否决**。 |
| **S3 · 灾备演练与退役** | `v0.3+` | 完成空目录恢复 + 撤销水位防复活演练；逐一核销 **15 个旧 Fan-In**（含 `hermes-gateway`、`dsh-memos-plugin`、`portal-api`、Restic 钩子与 `memreranker-proxy`）；获你签字后下线 MemOS 4 容器并回收 **`~10.46 GiB`** RAM+Swap。 |

---

## 4. `/srv/vol1`（885.4 GiB）存储拓扑（待 `U06` 确认）与 GB 级业务 ETL 规范

### 4.1 物理故障域红线与分区规划（当前仅落文档，绝不擅自格式化）

> **[!CAUTION] 与 `/` 共享同一块物理 NVMe 故障域**
> 宿主机 `/`（`961 GiB`，`/dev/nvme0n1p4`）与未挂载的 `885.4 GiB` Windows NTFS 分区位于**同一块物理 1.8 TB NVMe SSD（`/dev/nvme0n1`）**。
> 1. 回收 `/srv/vol1` 解决的是 **容量枯竭**（`/` 距 85% 红线仅余 `62 GiB`），**不提供硬件容灾冗余**；
> 2. `packages/strata/replica.go` 中 `/` 与 `/srv/vol1` **必须注册完全相同的故障域标识 `nvme0n1-ayin-server`**，两盘互拷**绝不满足** `independent_replica_verified`；
> 3. 当前真实独立故障域仅为 **`win1-disk-e`**（`ayin-win1` `E:\AyinData`）、**`quark-offsite-restic`**（每日 06:00 加密异地镜像）及未来外接 NAS/冷盘；
> 4. **Pre-Reclaim 门禁（`U06`）**：在用户明确完成只读核查并签发 L2 格式化批准前，严禁触碰该 NTFS 分区。

- **文件系统与挂载参数**：`mkfs.ext4 -L ayin-vol1 -m 1 -O dir_index,metadata_csum <part>`；`/etc/fstab` 使用 `defaults,noatime,nofail,x-systemd.device-timeout=10s`（防止挂载抖动阻塞开机）。
- **`/` vs `/srv/vol1` 空间配额分配**（`/` 仅留 OS、控制面、`axis.db`/`lens.db`/`strata-{user,system}.db` 热 WAL、`core-blocks/` 与 `secrets/`）：

| `/srv/vol1/` 子目录 | 配额 | 用途 | 每日 Restic / 夸克异地 | 独立故障域副本证明 |
|---|---:|---|---|---|
| `/srv/vol1/strata/` | **`300 GiB`** | `cas/`（含 `v0.3+` 微信 38 万 R10 回填）、`lake/`（洁净 Parquet + manifest）、`revocations/` | 仅已定级洁净且允许异地的数据筛选入备份集；rank 3 和取证区排除；`revocations/` 独立跨多域同步 | `win1-disk-e` + `quark-offsite-restic` |
| `/srv/vol1/models/` | **`150 GiB`** | `public/`（Qwen4/Embedding/Reranker/Whisper 等可重下权重）与 `unique/`（自训不可替代权重） | `public/` **排除**（仅备清单+SHA-256）；`unique/` **必备** | `unique/` 走夸克；`public/` 走上游源 |
| `/srv/vol1/eval/` | **`90 GiB`** | **`AyinEval` 专用**：rootless Podman `graphroot`（保 `/` 不被 SWE-bench 镜像打爆）、Cassette 录制集、临时 `--data-dir` 实例 | **排除**（临时/可复现） | 源码+种子复现 |
| `/srv/vol1/staging/` | **`70 GiB`** | 轨道 B `Business Staging`（默认 72h TTL）及仅含洁净派生数据的洗涤工作区 | **排除**（临时文件） | 上游源可重拉 |
| `/srv/vol1/scratch-heavy/` | **`40 GiB`** | DuckDB 溢写、Qdrant 重建暂存、`S2-VM` 临时叠加盘 | **排除** | 临时 |
| *配额合计* | *650 GiB* | 整卷 885.4 GiB，80% 上限按 708 GiB 计，配额外至告警线尚有 58 GiB | — | — |

`nofail` 允许系统在缺盘时启动。重型作业每批先核对挂载点、预登记文件系统 UUID 和打开目标目录的设备号，缺挂、换盘或退回根盘则拒写。按峰值预留 CAS、WAL、镜像解包、压缩双份及溢写空间；根盘另保留控制账本 WAL 与恢复事务的专用余量。

- **微信 380,728 条媒体回填协议（`v0.3+`，待 `/srv/vol1` 就绪）**：先将 `380,728` 条台账以 `reference_received`（`9,179` 缺失标明不可用）诚实入库；随后按「语音/星标 → 近 12 月文档/图片 → 历史归档」优先级经 **`AyinLink` R10** 断点续传拉至 `/srv/vol1/strata/cas/`，单批次写前检查 `statfs("/srv/vol1") < 78%`；校验 `win1-disk-e` SHA-256 一致即真实晋升 `independent_replica_verified`。

### 4.2 GB 级业务数据采集与自动清洗归一（`Business Staging` 5 条硬规则）

1. **物理隔离 + 写前配额门禁**：严禁进 `strata-*.db`；`/` 预计触及 **`83%`**（或 `/srv/vol1` 触及 `78%`）即硬拒绝落盘；从 `ayin-win1` 拉大包统一走 `AyinLink` R10 + 双端 SHA-256 校验。
2. **数据重力铁律（样本驱动代码）**：无 LLM 探针先扫编码/行数/表头，仅抽 **前 100 行脱敏样本** 进黑板；`S1` `Worker` 写流式确定性清洗脚本（Python/Go/DuckDB）+ 单测，由确定性代码跑全量 GB 数据。
3. **Dry-Run + 死信队列（DLQ）**：合规行输出规范化 Parquet/CSV，异常行分流 `dead_letter.jsonl` 并按错因聚类，仅把聚类 Top 样例回喂 `Worker` 迭代脚本。
4. **无密钥 L2 闸门与幂等分块导入**：导入外部生产库前强制走 `RFC-0005 §5` 的 **`external_prod_write` L2 四要素审批卡**，获批后由**无 LLM `vessel` 代理**（原始生产凭据绝不入 `S1` 沙箱）按批 `upsert` + `import_checkpoint.json` 断点续导。
5. **验收后 TTL 回收**：核验通过后归档清洗代码与对账回执，原始临时大包默认 **72 小时** 自动回收。

---

## 5. 上线后外部 Agent 历史记忆懒采集协议（Lazy Harvesting，`v0.25+ / v0.3+`）

对于散落在 Codex、Claude Code、Hermes、Cursor 等外部 Agent 中的历史会话与笔记，**明确不作为 `v0.2` 上线前置迁移**，统一采用「上线后零常驻懒采集」架构：

1. **零常驻后台守护进程**：每个外部来源实现为一个轻量声明式 **Harvester Skill**（`registry/skills/harvest-<agent>/SKILL.md` + 确定性解析脚本），通过 `v0.2` 已就绪的 `strata.ingest` MCP 工具与幂等 `Envelope v2.0` 入湖，**零内核代码侵入**。
2. **双模式触发**：
   - **按需即拉（On-Demand）**：用户向参谋提及某外部 Agent 的历史上下文时即时触发该源/时间窗采集；
   - **低优夜间清扫（P4 Idle Sweep）**：宿主机空闲时按源增量拉取，遇高内存/满盘/前台重任务自动退让。
3. **强制洁净门禁与权威等级锁定**：
   - 完整原件先在本机执行 §3.1 Stage 1 预检与定级，再切片。未分类历史文本始终本地隔离，只有经复核的洁净输出才进入常规 CAS/FTS 或获准目的地；
   - 锁定 **`authority_rank = 40`**（严格低于 AyinOS 核验入库 `50` 与人类纠错 `100`），避免陈旧外部假设污染或覆写最新人类决策。

---

## 6. 四阶段交付边界与已锁定 Phase 1.5 决议

| 能力项 | `v0.2`（核心 MVP） | `v0.2.x`（4C 与评测） | `v0.25 / S1`（记忆深化与切流） | `v0.3+`（规模与生态） |
|---|---|---|---|---|
| **热层与二维隐私** | **必建**：`strata-{user,system}.db`（`modernc.org/sqlite`）、`chunks ≤ 8k`、FTS5、CAS、`revocations` 零幽灵读、`core-blocks/`、`ADR-0008` 服务端绑定 `ScopedToken`、`MemoryBackend` 接口 | 只读溯源端点 `GET /api/v1/strata/provenance/{id}` + `--demo-mode` 独立仓 | 深化双时态与向量层 | — |
| **语义、图谱与 MemOS 切流** | 现役 MemOS 只读不动；日常收集 50 题黄金评测集 | U06 前仅用有界微型离线夹具跑 `CRR/MRR` 基线 | **必建**：`/srv/vol1` 挂载（`U06` 后）、Pre-S0 6 阶段洗涤、Qdrant `strata_hot_v2`（本地嵌入）、SQLite 双时态 KG + Go CSR PPR、`episodes`、夜间巩固、14d 影子 → S2 50 题盲评 | MemOS **S3 授权退役**（回收 `~10.46 GiB`） |
| **外部记忆与冷湖** | 明确延后（不阻塞 `v0.2`） | — | 启用首批 **懒采集 Harvester Skills**（`authority_rank = 40`） | Parquet + DuckDB 冷湖（`D→A`）、微信 38 万 R10 回填、LanceDB 温层多模态 |
| **业务 ETL 与旧桥** | 基础配额门禁（`/` `83%`）与 Staging 规范；**旧 `ayin-wechat` 同步桥保持冻结** | — | 迁移 Staging 至 `/srv/vol1/staging/`（`70 GiB`） | `AyinLink` R10 多 GB 续传与无 LLM `external_prod` 闭环 |

### 已拍板收口项（无需再追问）
1. **旧 `ayin-wechat` 同步桥**：**保持冻结**，不花精力补修喂旧 MemOS，待 `v0.2` `strata` 就绪后直接接入洁净新管道。
2. **`885.4 GiB` 未挂载分区（`U06`）**：当前仅锁定 `/srv/vol1` 文档拓扑与同故障域红线，待用户显式完成只读核查与签字后再执行 `ext4` 格式化。
3. **50 题私有黄金集**：由系统主人在 `v0.2` 日常使用中自然积累封存（覆盖微信、Magic、决策、已纠错与已删除项），作为 `v0.25` S2 考赢 MemOS 的唯一不可变考卷。
