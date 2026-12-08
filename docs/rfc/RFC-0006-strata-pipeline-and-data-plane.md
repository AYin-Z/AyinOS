# RFC-0006：`ayin-strata` 全链路详细设计与 GB 级业务 ETL 数据面规范

- **状态**：`Draft`（Phase 1.5 详细架构设计冻结 · 待系统主人批注）
- **日期**：2026-12-08
- **关联共识**：[ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md)（Option C 混合绞杀 + `D → A` 超大规模演进 + 8 条不可逆不变量）、[Wave 0–W5 实名维护决策单](../guide/wave0-confirmations.md)（MemOS 实盘 20,975 独有事实 / 微信 38 万条媒体缺口 / `/` 62 GiB 余量）、校内平台实战压测（GB 级微信业务数据采集清洗与导入）
- **已有代码底座**：[packages/strata/strata.go](../../packages/strata/strata.go) · [packages/strata/replica.go](../../packages/strata/replica.go)（v0.1 已实现不可变 `Envelope` 写入、重放键幂等、`corrects_version` 目标校验、4 档媒体回执与独立故障域副本校验）

---

## 1. 核心数据面硬切割：个人十年记忆仓（`strata`） vs 业务大文件暂存区（`Business Staging`）

本 RFC 严格把数据面切为两条**物理与生命周期完全隔离**的管道，彻底避免“把临时业务大包灌进个人记忆库撑爆 `/` 仅余 62 GiB 余量”或“把 GB 级脏表直接塞进 LLM 上下文”的灾难：

| 数据面 | 物理落位 | 生命周期与真相语义 | 典型数据 |
|---|---|---|---|
| **轨道 A：`strata` 个人感知与十年记忆仓** | `/srv/data/ayinos/strata/{user,system}.db` + CAS 对象仓 + 远期冷存 Parquet | **十年长期不可变真相源**；严格区分 `env.user.*` 与 `env.system.*` 物理分库；遵循 8 条超大规模不变量 | 微信聊天与媒体台账、`ayin-magic` 录音/笔记、`ayinosd` 对话与决策、MemOS 20,975 独有沉淀、未来可穿戴/AI 眼镜多模态流 |
| **轨道 B：`Business Staging` 业务 ETL 暂存区** | `/srv/data/ayinos/staging/<matter_id>/`（或外挂大容量盘/目标机本地暂存） | **任务级临时工作数据面（带写前磁盘配额门禁 + TTL 自动清理）**；严禁写入 `strata.db`，验收完仅留清洗规则代码与核验回执 | 微信传来的 GB 级业务原始包、Excel/CSV 导出表、待清洗日志与死信队列、待导入外部生产库的规范分块包 |

---

## 2. `strata` 五段式端到端全链路（采集 → 处理 → 入库 → 消费 → 纠错与遗忘）

```text
  [Stage 1 · 多源采集]          [Stage 2 · 处理与定级]       [Stage 3 · 分层入库]
  • ayin-wechat (聊天/媒体)  ─┐  • 确定性去重与切块          • 热层: SQLite WAL + FTS5 + CAS
  • ayin-magic  (录音/日程)  ─┼→ • 隐私定级 (Tier-0/1/2)  ─→ • 冷层: Parquet 段 + DuckDB 清单
  • ayinosd     (对话/决策)  ─┤  • 多分辨率金字塔与谱系       • 影子: Qdrant 热窗向量 (可重建)
  • 未来穿戴/眼镜(音视频流)  ─┘                                       │
                                                                      ▼
  [Stage 5 · 纠错/遗忘/灾备]  ←──(单调撤销水位 + 4阶段遗忘)── [Stage 4 · 受控消费]
  • corrects_version 纠错链                                   • 唯一入口: MCP Gateway (strata.*)
  • 独立故障域副本校验                                        • 终点防泄漏复核 (Tier-0 禁出境)
  • 空目录恢复 + 防复活水位                                   • 读取零幽灵 (回查权威库与墓碑)
```

### 2.1 Stage 1 · 多源采集（Universal Sensory Envelope）

所有个人数据源均通过轻量无状态采集 Adapter 归一化为 v0.1 已冻结的 **Universal Sensory Envelope**（`packages/strata/strata.go`）：
- **身份与幂等不变量**：全局主键 `(space_id, event_id UUIDv7)` + 来源重放键 `(source_instance, reset_epoch, source_key, source_version)` + 三时序分离（`occurred_at` 真实发生时间 / `received_at` 收到时间 / `committed_at` 落盘时间）；同一源重复投递幂等吞并，内容冲突即抛 `ErrConflict` 阻断静默覆盖；
- **4 档诚实媒体回执（直击微信 38 万条媒体缺口）**：
  - 当前实盘 `ayin-wechat` 的 `media_links = 380,728` 条中，`371,546` 条为 `pending_original`、`9,179` 条为 `reference_missing`，服务器 `objects/` 仅有 1 个实物文件（原件全在 `ayin-win1` 单盘）。
  - `strata` 强制将媒体状态诚实落账为 4 档：`reference_received`（仅收引用与哈希）→ `bytes_verified`（验过字节未持久）→ `local_durable`（本地 CAS `fsync` 落盘）→ `independent_replica_verified`（通过 `RegisterStorageTarget` + `VerifyReplica` 证实在独立故障域有第二份完整副本）。**绝不伪造“已备份”状态**；后续按需经 `AyinLink` R10 断点续传从 `ayin-win1` 择优回填高价值原件（或扩容外挂盘/NAS 后全量回填）；
- **v0.2/v0.3 采集接入顺序**：v0.2 优先原生落盘 `ayinosd` 对话/黑板沉淀事件，并建好只读同步桥对接 `ayin-magic` 与 `ayin-wechat`（同时根据你的批注决定是否顺手修复停摆 13 天的 `ayin-wechat` `privacy_source_changed`）；未来接入 AI 眼镜/穿戴设备时直接落 `modality = audio|video|frame` + `span(start, end)`，零 schema 破坏。

### 2.2 Stage 2 · 标准化处理、隐私定级与多分辨率金字塔

1. **无 LLM 确定性前置处理**：编码归一、无效控制符清理、**硬切块上限**（单条可检索文本块上限 `≤ 8,000` 字符，超长附件进 CAS 对象仓并以分块指针关联——彻底根除旧 Neo4j 中 550 条 `>=50k`、最大 222 万字符巨型节点吃掉 90.1% 正文的历史病灶）；
2. **隐私分级与终点防泄漏（P0-1）**：
   - **`Tier-0`（严禁出境）**：微信原文、私密语音/转写、个人隐私备忘与财务/身份信息——**仅允许本机确定性检索或本机 GPU 模型处理，严禁发往任何第三方云端 Reranker/LLM 或外部群**；
   - **`Tier-1`（主人域受控）**：普通工作对话、工程笔记、去敏日程——允许主人 `owner` 域内受权模型消费；
   - **`Tier-2`（可共享资料）**：公开文档、技术资料、已显式脱敏对外摘要；
   - **单调传染铁律**：任何派生产物（摘要、实体名、关键帧、向量、报错日志）自动继承其全部上游输入中最严格的 `privacy_tier`；
3. **多分辨率五层金字塔与谱系**：`L0 原始字节(CAS)` → `L1 有界切片` → `L2 转写/关键帧` → `L3 情景摘要` → `L4 语义事实`；所有 L2–L4 派生物强制记录 `(input_event_id, input_version, model_recipe)` 谱系，上游纠错或换模型时可精确按段增量重算。

### 2.3 Stage 3 · 分层入库与十年演进（`D 起步 → A 演进`）

- **热层（v0.2 必建，0 新增常驻数据库服务）**：
  - `strata-user.db` 与 `strata-system.db` 物理分库（SQLite WAL 单写协程 + FTS5 全文索引），与 `axis.db` / `lens.db` 隔离，任何检索压力或满盘绝不拖垮控制面调度与审批；
  - 本地 CAS 对象仓（`sha256` 命名，原子写 + `fsync` 目录）；
- **温/冷层（按数据体量自然开启，10 年换盘不重导）**：
  - 当热库接近阈值或按年度封存时，由单发布者按 `(space_id, 接收时间窗)` 将已验明历史段封存为开放标准 **Parquet** 不可变段，更新版本化权威清单（`manifest.json`）并把对应历史去重键转冷；冷查询按需由嵌入式 **DuckDB** 读取，零常驻进程内存占用；
- **语义投影影子层（可重建、永非真相源）**：
  - 复用现有 `qdrant-docker` 建立独立 `strata_hot_v1` 集合做热窗语义向量召回，严格按 `(space_id, privacy_tier, model_recipe)` 分区过滤，**严禁不同 Embedding 模型的向量裸距离混排**；
  - 任何向量引擎离线或重建期间，`strata` 自动无缝退回 SQLite FTS5 确定性检索，**零影响主核可用性**。

### 2.4 Stage 4 · 多场景受控消费与“读取零幽灵”机制

- **唯一访问入口**：所有常驻 Envoy、编码 Worker、外部 Agent（ARTEX）与驾驶舱搜索**只能经统一本机 MCP Gateway 调用 `strata.search` / `strata.get` / `strata.timeline`**，严禁直连底层 SQLite/Qdrant/Neo4j；
- **终点双重校验**：MCP Gateway 根据 `ScopedToken` 的 `TrustZone`、调用目标模型是否出境（`egress_destination`）硬过滤 `privacy_tier`（云端模型与 `external_group` 绝对拿不到 `Tier-0`；本地能力不足时排队或降为本地确定性检索，**绝不静默降级至云端**）；
- **读取侧零可见幽灵 + 收敛侧零差集**：
  1. 向量或 FTS 召回的候选 `event_id` 列表，**在返回给调用方前必须回查 `strata` 权威 SQLite 核验当前是否已被 `corrects_version` 取代、是否命中墓碑或权限撤销**（彻底杜绝旧 MemOS `+6,616` 幽灵向量复活已删内容）；
  2. 后台异步对账器定期核验热窗权威库与 Qdrant 集合的 ID/版本差集，确保队列排空后收敛差集为 `0`。

### 2.5 Stage 5 · 版本绑定纠错、四阶段遗忘与防复活水位线

1. **版本绑定纠错**：你在飞书对某条记忆点 👎 或在驾驶舱修改事实时，`strata` 追加一条携带 `corrects_version = <old_version>` 的不可变新事件（v0.1 已实现目标版本唯一性事务校验），旧记录永不被悄悄覆写（保留完整审计链），但所有默认查询只返回最新权威版本；
2. **四阶段诚实遗忘**：删除请求不再假装“一行 DELETE 即彻底消失”，而是诚实追踪 4 个状态：
   - `blocked_read`（毫秒级写入撤销表，全系统所有读者立刻不可见）；
   - `online_purged`（清出 FTS5、热 SQLite 正文与 Qdrant 向量）；
   - `key_or_media_disposed`（销毁对应加密密钥或物理清除本地 CAS 原件及已知副本）；
   - `backup_expired`（等待既有 Restic 历史快照按保留周期自然滚出）；
3. **独立于历史快照的单调撤销水位线（Revocation Watermark）**：
   - 将所有删除/撤销指令的单调水位清单独立保存在历史数据快照之外；当从旧 Restic 备份做空目录灾备恢复时，恢复流程**强制先加载并重放最新撤销水位线**，保证“已删除的隐私记忆绝不会因为恢复旧备份而死灰复燃”。

---

## 3. MemOS 无损绞杀与 20,975 独有资产迁徙协议（Option C：S0 → S3）

严守 [Wave 0–W5 实名维护决策单（单 ③）](../guide/wave0-confirmations.md) 锁定红线：**MemOS 现役 4 容器占 `10.46 GiB` RAM+Swap，但在未考赢且未获你单独签字前，绝不交接写权、绝不删任何数据**：

| 阶段 | 核心动作 | 硬门禁 / 退出判据 |
|---|---|---|
| **S0 · 不可删资产保全** | 单列导出 Neo4j `hermes` 中 **~20,975 条纯对话/手工沉淀 + 3,234 DreamDiary + 167 InsightMemory** 为标准不可变 JSONL 归档（含 SHA-256 清单），以独立 `source_instance = memos_legacy_export` 写入 `strata`；同时将 380,728 条微信媒体按真实状态登记为 `reference_received` | 全量导出条目数与源库核对 100% 吻合；无一条遗漏或截断 |
| **S1 · 14 天单向影子并跑** | 新增记忆/采集单向投影至 `strata`（**单写者铁律：新侧绝不回写旧 MemOS，也不派生任何用户动作**）；同步追查旧 Qdrant 比 Neo4j 多出的 `+6,616` 幽灵向量成因 | 连续 14 天所声明覆盖窗内权威库与索引差集 `== 0`；无任何崩溃或数据倒灌 |
| **S2 · 50 题私有黄金集盲评** | 封存你提供的 **50 条真实回忆问题**（调参另用独立题集），在新旧两套系统同输入、同隐私边界下做配对盲评 | **`strata` 主召回质量明确胜出（考赢）现役 MemOS**；**任何跨域越权、已删复活、纠错失效均实行一票否决** |
| **S3 · 灾备演练与授权下线** | 完成空目录独立副本恢复 + 撤销水位防复活演练；逐一核销 **15 个旧 Fan-In**（含 `hermes-gateway.service.d/memos-health.conf`、`dsh-memos-plugin`、`portal-api`、Restic 导出钩子与 `memreranker-proxy`） | 获得你单独签发的写权交接与退役确认单后，下线 MemOS 4 容器并回收 `~10.46 GiB` RAM+Swap |

---

## 4. GB 级业务数据采集与自动清洗归一数据面规则（实战压测闭环）

直接承接“校内平台有 GB 级原始数据散落在微信里，需要采集、自动清洗归一并导入线上业务库”的高体量工程场景，固化为 5 条数据面硬规则：

1. **物理隔离 + 写前磁盘配额硬门禁（保护 `/` 62 GiB 余量）**：
   - GB 级业务原始包**严禁写入个人 `strata.db` 或 CAS**；统一落入任务级暂存区 `/srv/data/ayinos/staging/<matter_id>/`（若体量超过阈值或宿主机 `/` 预计写入后将触及 **`83%` 水位红线**，`axis` 准入层直接拒绝本地落盘，自动引导改挂大容量外接盘或在有余量的目标节点本地就近处理）；
   - 原始文件在 `ayin-win1` 微信本地缓存时，通过 **`AyinLink` R10 抗 1180 MTU 断点续传**（`ayinlink transfer`）安全拉取至 Staging 并做双端 SHA-256 校验，严禁靠不稳定中继或聊天 API 反复传大包；
2. **数据重力铁律：样本驱动代码，绝不喂全量进 LLM**：
   - 无 LLM 确定性探针先扫描文件编码（GBK/UTF-8/BOM）、文件体积、行数、表头 Schema、空值率、类型分布，并仅抽取 **前 100 行脱敏样本** 写入黑板；
   - 一线 `Worker`（在 `S1` 沙箱）基于样本与业务规则，编写**纯确定性清洗归一管道脚本**（Python / Go / DuckDB，支持流式分块读取防 OOM）与配套单元测试，**由确定性代码处理 GB 级全量数据，LLM 只负责写规则与修死信异常**；
3. **全量干跑与死信队列（Dry-Run + DLQ）**：
   - 在 Staging 对全量原始数据跑确定性清洗：合规行输出为规范化 Parquet/CSV（附行数与主键唯一性校验），异常脏行自动分流至 `dead_letter.jsonl` 并按错误类型聚类统计；
   - 仅把聚类后的 Top 错误样例喂给 `Worker` 迭代完善清洗脚本，直到死信率降至可接受阈值或获你确认处置策略；
4. **L2 闸门与幂等分块导入**：
   - 向外部受托生产库导入前，强制命中 `RFC-0005 §5` 的 **`external_prod_write` L2 审批卡**（展示清洗总行数、死信数、目标表/库名、导入前备份核验与回滚 SQL/快照策略）；
   - 获批后按固定批次（如 5,000 行/批）+ `upsert`/唯一业务键幂等导入并写本地 `import_checkpoint.json`——即使校园内网跳板闪断，重跑也能精确断点续导、零重复脏数据；
5. **验收后 TTL 自动回收**：
   - 导入核验（源/目标行数与关键聚合指标一致）通过后，将清洗管道代码归档至项目仓、将核验回执（SHA-256 + 对账摘要）落黑板，Staging 目录的 GB 级原始临时文件按 TTL（默认 72 小时或你手动点「确认清理」）自动回收，立刻归还宿主机 NVMe 余量。

---

## 5. v0.2 必建边界 vs v0.3+ 演进位

| 能力项 | v0.2（单机极瘦开机可用） | v0.3+（按实证扩容） |
|---|---|---|
| `strata` 热层（`strata-user.db` / `strata-system.db` WAL + FTS5 + CAS） | **必建**（复用并接线 v0.1 `packages/strata`） | 历史窗 Parquet + DuckDB 冷封存 |
| `strata.*` 统一 MCP Gateway 工具 + `Tier-0` 终点防泄漏 + 读取零幽灵 | **必建** | Qdrant 热窗向量影子集合 + 温层多模态评估（LanceDB） |
| 版本绑定纠错 + 撤销水位线（4 阶段状态追踪） | **必建** | 空目录灾备恢复自动化演练 |
| MemOS 切流（S0–S3） | **S0 资产保全导出脚本 + 启动 50 题黄金集收集** | S1 14 天影子并跑 → S2 50 题盲评考赢 → S3 授权退役 MemOS |
| `Business Staging` 写前配额门禁 + 样本驱动清洗 ETL 模板 Skill | **必建基础配额检查与 Staging 目录规范** | 结合 `AyinLink` R10 实测多 GB 断点续传与全自动死信迭代 |

---

## 6. 待你批注确认的 3 个细节点

1. **`ayin-wechat` 停摆与 `MEMORY.md` 触顶的当下处置**（联动 [Wave 0 决策单 ③](../guide/wave0-confirmations.md)）：你是希望近期先修好旧 `ayin-wechat` 的 `privacy_source_changed` 同步桥继续喂旧 MemOS，还是让旧桥保持冻结、等 v0.2 `strata` 就绪后直接接入新管道？
2. **微信 38 万条历史媒体的存储策略**：宿主机 `/` 有效余量仅 `62 GiB` 装不下 `ayin-win1` 的全量历史微信原件；在扩容独立盘/NAS 前，是否认可「v0.2 先全量登记 `reference_received` 台账 + 仅按需回填高价值原件，绝不撑爆系统盘」的策略？
3. **50 题私有黄金评测集的冷启动方式**：是否由你在日常使用中随手丢给系统 50 个真实回忆查询（覆盖微信、Magic、过往决策、已纠错与已删除项），作为未来 S2 考赢 MemOS 的唯一不可变考卷？
