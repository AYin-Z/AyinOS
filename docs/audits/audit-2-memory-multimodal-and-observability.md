# Audit-2: AyinOS 记忆底座迁移成本、多模态兼容性与可观测性实测审计报告（承接 OD-02 → ADR-0005）

> **审计时间**：2026-12-07 12:37–12:45（Asia/Shanghai）
> **审计主机**：`ayin-server`（Linux `7.0.0-42-generic`，45 GiB RAM / 15 GiB Swap / RTX 5060 Ti 16 GB VRAM / `/` NVMe 961 GiB 已用 78%、剩 207 GiB）
> **审计性质**：**严格只读、严格脱敏**（零文件修改、零服务启停、零私密正文/录音转写/密钥/账号 ID 输出；所有实测数据均附路径与命令口径，推断与观测盲区已显式标注）
> **目标决策**：为 `AyinOS` **OD-02** 与后续 **ADR-0005**（记忆底座路线与 Langfuse / `ayin-lens` 取舍）提供定量证据与架构对比。

---

## 执行摘要（Executive Summary）

1. **宿主机内存压力的真实真相**：现场 `MemAvailable = 11 GiB`、`Swap = 15 GiB / 15 GiB`（仅剩 748 MiB），并非仅由本地 `basalt`（21.14 GiB RSS + 15.07 GiB VRAM，今日 11:10 启动）造成——**MemOS 四容器栈当前已占用 `2.92 GiB` 常驻 RAM + `7.54 GiB` Swap = `10.46 GiB` 总提交内存**（占满宿主机一半 Swap！且四容器全部未设置 `MemLimit`）；而 **Langfuse 六容器栈在今日 08:44 停止前推断额外占用约 `8.29 GiB` RAM**，且目前虽已停机，仍占据 **`36.1 GB` 磁盘空间**（卷 30.91 GB + 镜像 5.17 GB）。
2. **MemOS 现役资产的“高运维债、低图谱利用率、高同步漂移”现实**：
   - **Neo4j**（`6.39 GB` 卷 / `4.97 GiB` RAM+Swap）：全库 `67,219` 节点 **100% 为单一 `:Memory` 标签**（零实体/事件/时间/媒体图谱建模），`102,382` 条关系中 **`91.5%`（93,721）仅为 MemOS 内部 `MERGED_TO` 归并血缘**；活跃节点仅占 `50.9%`（`34,213`），近半（`49.1%`）为软删/归档/墓碑；`99.79%` 节点挤在单一 `hermes` 空间；**缺失 `id` 与 `status` 索引**；仅 `550` 个超长节点（`>=50k` 字符，最大 **222 万字符**）就占据了全库活跃正文的 **`90.1%`**（1.375 亿字符）；**`file_ids = 0`**、**`history = 0`**。
   - **Qdrant vs Neo4j 严重漂移**：Qdrant `neo4j_vec_db_2048` 含 `71,431` 点（`40,829` 标为 `activated`），比 Neo4j 实际 `34,213` 活跃节点多出 **`6,616` 个幽灵/漂移活跃向量**；另有 `9,793` 点遗留 1024 维 `neo4j_vec_db` 彻底废弃、`memos_clip` 为 `0` 点空集合。
   - **Redis (`redis-docker`)**：`MEMSCHEDULER_USE_REDIS_QUEUE=false`，**Keyspace 为 0 键、磁盘 264 B**，纯空转。
   - **L3 Fork 维护债与隐私红线击穿**：
     - `memos-api-docker` 当前挂载 `20261029-dream-source-handle` 并叠加 2026-10 至 2026-11 的多批热修补丁（含 2026-11-23 硬编码 `DreamBudget` 本地 patch）；
     - 为防止私密微信泄漏，`ayin-wechat` 被迫在 MemOS 核心源码内叠加补丁并用 SHA-256 锁定了 **21 个 MemOS 源文件**；2026-11-24 18:23 `simple_struct.py` 发生哈希变更后，`integration--ayin-wechat-memos.service` 触发 `privacy_source_changed` **已连续 13 天每 2 分钟失败一次（Fail-Closed 阻断同步）**；
     - **Tier-0 隐私高危发现**：现役 `memos-api-docker` 配置了云端 DeepSeek（LLM）、云端 `qwen3-vl-embedding`（Embedder，本地 `llama-embedding.service` 已停用），以及 `MOS_RERANKER_URL=http://host.docker.internal:8001` → `memreranker-proxy`（绑定 `0.0.0.0:8001`！）将检索 `query` 与候选 `documents` **经代理外发至第三方云端 `memos.memtensor.cn`**；另发现 Claude Code 用的旧 MCP 脚本存在**硬编码明文 Neo4j 凭据及 `:7474` 直连绕过**。
     - **Hermes 内置常驻 Markdown 再次锁死**：`MEMORY.md` 达 `4,389 / 4,400` 字符（仅余 **11 字符**），`USER.md` 达 `2,740 / 2,750` 字符（仅余 **10 字符**），R6 写入锁死缺陷复发。
3. **Langfuse 现状与结论**：6 个容器已于今日 `08:44 CST` 优雅停止（`OOM=false`, `Restart=no`），覆盖率极低（仅 Hermes 主网关 + DSH Web 合成/局部验证，PC1/PC2/Codex/Paseo/Control 均未覆盖），却长期消耗 ~8.3 GiB RAM 与 **36.1 GB NVMe**（ClickHouse 单卷 **27.05 GB**），建议 **ADR-0005 裁决退役/冷归档 Langfuse，以轻量本地 OTLP + SQLite/PG 账本构建 `ayin-lens`**。
4. **记忆底座推荐路线（ADR-0005）**：**强烈推荐 Option C（混合绞杀演进 / Hybrid Strangler Evolution）**——保留低内存高性价比的 **`qdrant-docker`（290 MiB RAM）** 作为多向量 ANN 引擎，以 `ayin-wechat` 与 `ayin-magic` 已经验证成功的“**不可变事件湖 + 版本绑定纠错账本**”为原型升级为 `ayin-strata` 统一网关与多模态资产索引，用轻量 **PostgreSQL/SQLite 双时态实体-事件-媒体图谱（<150 MiB RAM）** 逐步替换 `neo4j-docker`（4.97 GiB RAM+Swap）与脆弱的云端 Dream 循环（改为符合 ADR-0004 的**本地 `Qwen4-35B-A3B` / VLM 显存租约批处理**），最终释放 **~10.1 GiB RAM+Swap** 并原生兼容图像、长录音时间戳及未来智能眼镜连续视频关键帧。

---

## 1. 记忆栈定量资产清点（Quantitative Memory Stack Inventory）

### 1.1 运行态内存（RAM + Swap）与磁盘占用全景表

> **采集口径**：容器内存与 Swap 直接读取 Linux cgroup v2 `memory.current` / `memory.peak` / `memory.swap.current`（比 `docker stats` 更完整，揭示了被换出到 Swap 的真实压力）；用户 systemd 服务读取 `systemctl --user show`；磁盘结合 `docker system df -v`、`docker exec du -sh` 与宿主机 `du -sh`。

| 组件 | 形态与状态（2026-12-07 12:40） | 常驻 RAM (`MemCur`) | 峰值 RAM (`MemPeak`) | 当前 Swap (`SwapCur`) | **总提交内存 (RAM+Swap)** | 内存上限 | 磁盘占用（数据卷 / 目录 / 镜像） | 关键发现 |
|---|---|---:|---:|---:|---:|---:|---|---|
| **`memos-api-docker`** | Docker `running` (Up 12d, `unless-stopped`) | `772.6 MiB` | `3.83 GiB` | **`4.34 GiB`** | **`5.11 GiB`** | 无 (`0`) | 镜像 `1.89 GB`（+回滚镜像 `1.88 GB`）；绑定 `/srv/apps/memos` (`20 MiB`)、`/srv/data/memos` (`9.4 MiB`)、`/home/ayin/memos-server` (`121 MiB`) | 换出 4.34 GiB 占全机 Swap 近 30%；承载 2026-10~11 多批手打补丁 |
| **`neo4j-docker`** | Docker `running (healthy)` (Up 3w, `neo4j:5.26.6`) | **`1.85 GiB`** | `3.50 GiB` | **`3.12 GiB`** | **`4.97 GiB`** | 无 (`0`) | 卷 `neo4j_data` **`6.386 GB`**（容器内 `5.2G` DB + `778M` tx）+ `neo4j_logs` `7.75 MB`；镜像 `893 MB` | JVM + PageCache 吃掉近 5 GiB RAM+Swap；库内 49% 为非活跃节点 |
| **`qdrant-docker`** | Docker `running` (Up 3w, `v1.15.3`) | `290.4 MiB` | `4.57 GiB` | `82.3 MiB` | **`372.7 MiB`** | 无 (`0`) | 卷 `qdrant_data` **`4.947 GB`**（容器内 `/qdrant/storage` `3.4G`）；镜像 `291 MB` | 常驻极轻（仅 290 MiB），性价比最高；未开启量化与 `on_disk` HNSW |
| **`redis-docker`** | Docker `running` (Up 3w, `redis:7-alpine`) | `4.7 MiB` | `13.0 MiB` | `1.8 MiB` | **`6.5 MiB`** | 无 (`0`) | 卷 `redis_data` `264 B`（容器内 `20 KB`）；镜像 `57.8 MB` | **`MEMSCHEDULER_USE_REDIS_QUEUE=false`，Keyspace=0 键，纯空转** |
| *小计：MemOS 4 容器* | *4 running* | ***`2.92 GiB`*** | *峰值和 `11.91 GiB`* | ***`7.54 GiB`*** | ***`10.46 GiB`*** | *均无限制* | *卷 `11.34 GB` + 镜像 `3.13~5.01 GB` = **`14.5~16.4 GB`*** | **单记忆栈吃掉 50% 宿主机 Swap** |
| **`memory-graph-api`** | User systemd `active/running` (`:8200`, PID 7997) | `4.4 MiB` | `91.4 MiB` | `66.4 MiB` | `70.8 MiB` | 无 | `/home/ayin/scripts/graph_api.py`（复用 Hermes venv） | 仅服务 `ayin-portal` 前端 `MemoryView.vue`；另存在已停用旧系统单元 `memory-graph.service` |
| **`memreranker-proxy`** | User systemd `active/running` (`0.0.0.0:8001`, PID 8000) | `10.8 MiB` | `42.8 MiB` | `15.5 MiB` | `26.3 MiB` | 无 | `/home/ayin/.config/memos/memreranker-proxy.py` | **监听 `0.0.0.0:8001`；将查询和候选文本发往云端 `memos.memtensor.cn`！** |
| **`memos-path-bridge`** | User systemd `active/running` (`127.0.0.1:8010`, PID 7999) | `0.7 MiB` | `13.2 MiB` | `11.8 MiB` | `12.5 MiB` | 无 | `/home/ayin/.hermes/scripts/memos-path-bridge.py` | **僵尸服务：日志仅 18 行，最后一次真实请求为 `2026-10-15 15:51`** |
| **`codex-memory-worker`** | User systemd `oneshot` + `.timer`（每 2m） | `0 MiB`（空闲） | `14.9 MiB` | `0 MiB` | `0 MiB`（瞬时 15 MiB） | 无 | `/srv/data/memos/codex-memory`（`queue.sqlite3` `0.25 MiB` + 每日快照，计入 `/srv/data/memos` `9.4 MiB`） | 正常轮询；队列共 38 条候选（8 verified / 30 awaiting_confirmation） |
| **`integration--ayin-wechat-memos`** | System systemd `oneshot` + `.timer`（每 2m） | `0 MiB` | `18.8 MiB` | `0 MiB` | `0 MiB` | 无 | 见 `/srv/data/ayin-wechat` | **状态 `failed`（exit 1）：2026-11-24 起触发 `privacy_source_changed` 持续失败** |
| **`llama-embedding`** | User systemd `inactive/dead` (`:8082`) | `0 MiB` | — | `0 MiB` | `0 MiB` | — | 模型文件 `bge-large-zh-v1.5.Q8_0.gguf`（未加载） | 已被云端 `qwen3-vl-embedding` 替代 |
| **`dsh-stt-whisper`** *(关联多模态语音)* | User systemd `active/running` (PID 7978) | `6.8 MiB` | `1.11 GiB` | **`531.5 MiB`** | `538.3 MiB` | 无 | `/home/ayin/.dsh/.stt/` | 长期换出 531 MiB Swap；应纳入 ADR-0004 按需 GPU 租约 |
| **`/srv/data/ayin-wechat`** | 微信全账号不可变归档 + 身份库 + 同步态 | — | — | — | — | — | **`24 GiB`** 分配（用户可读 `20.0 GiB`；`understanding/` 为 `root:root 0700` 不可测） | `schema-backups` **9.6 GiB** + `state.sqlite` **7.8 GiB** + `archive/` **6.6 GiB**（152.5 万小 JSON 致 4.35 GiB 块放大）；`/srv/apps/ayin-wechat` `82 MiB` |
| **`/srv/data/ayin-magic`** | Magic 录音归档 + 任务账本 + 纠错台账 | — | — | — | — | — | **`1.1 GiB`**（逻辑 `1,044 MiB`，24,480 文件） | **`memory-retirements/` 占 `723 MiB`（67%！为清理 2.2 万条旧 MemOS 回执产生）**；`backup/` `143 MiB`；`archive/` `139 MiB`；`state.sqlite` `99 MiB`；`/srv/apps/ayin-magic` `15 MiB` |
| **`/home/ayin/.hermes`** *(记忆与会话资产)* | Hermes 状态库 + 内置 Markdown + 插件 | — | — | — | — | — | 总计 **`13 GiB`**（含 `state.db`+WAL **`2.46 GiB`**、`sessions/` `1.6 GiB`、`memos-plugin/` **`865 MiB`** [其中 `node_modules` 862 MiB]、`memories/` `1.1 MiB`、`memos-state/memos-local/memos.db` `0.49 MiB`、`image_cache/` `7.1 MiB`） | `MEMORY.md` 4,389/4,400 chars（余 11 字符）；`USER.md` 2,740/2,750 chars（余 10 字符）；`SOUL.md` 4,140 chars |
| **`hermes-memory-rot-test`** | 记忆腐烂评估、回归套件与历史证据仓 | — | — | — | — | — | **`588 MiB`**（`/home/ayin/Current_Works/hermes-memory-rot-test`） | 记录 R1–R7 腐烂证据、Batch 41–48 补丁验证、健康检查缺陷复现 |

> **观测边界说明**：`/srv/data/ayin-wechat/understanding` 权限为 `drwx------ root:root`（最后修改 `2026-11-17`），以非 root 只读审计权限无法统计其内部精确体积；上述 `24 GiB` 为用户侧 `du -sh` 可达部分，实际微信目录磁盘占用可能略高于 `24 GiB`。

---

### 1.2 核心存储只读规模与结构指标（Zero Private Content）

#### A. Qdrant 向量库实测（`http://127.0.0.1:6333`）

| 集合名 | 状态 | 总点数 (`points_count`) | 已建索引向量数 | 向量维度 & 距离 | 存储与索引配置 | Payload 索引字段 | 实际用途与健康诊断 |
|---|---|---:|---:|---|---|---|---|
| **`neo4j_vec_db_2048`** | `green` | **`71,431`** | `76,089` *(7 segments)* | `2048d` / `Cosine` | `on_disk_payload: true`, HNSW `on_disk: false`, **无量化 (`quantization: null`)** | `status`, `memory_type`, `user_name`, `vector_sync` | **主集合**（`qwen3-vl-embedding`）：`activated=40,829`、`deleted=16,173`、`archived=14,429`；`user_name=hermes` 占 `70,645`（98.9%） |
| **`neo4j_vec_db`** | `green` | **`9,793`** | `0` *(<10k full-scan)* | `1024d` / `Cosine` | 同上 | 同上 | **遗留僵尸集合**（旧 BGE 1024d，全部标 `activated`，`QDRANT_COLLECTION_NAME` 已切 2048d，完全无人读写） |
| **`memos_clip`** | `green` | **`0`** | `0` | `2048d` / `Cosine` | 同上 | 空 `{}` | **空集合**（历史 CLIP 多模态实验残余，零写入） |

#### B. Neo4j 图库实测（`neo4j-docker` 只读聚合，零正文输出）

| 维度 | 实测指标 | 结构洞察 |
|---|---|---|
| **总节点与标签** | **`67,219` 节点** — `100%` 为单一标签 `[:Memory]` | **并非真正的知识图谱**：无 `:Entity`、`:Person`、`:Event`、`:MediaAsset`、`:TimeRange`、`:Correction` 等异构节点模型 |
| **总关系与类型** | **`102,382` 条关系** — `MERGED_TO: 93,721 (91.5%)`、`RELATED_TO: 7,948 (7.8%)`、`SIMILAR_TO: 713 (0.7%)` | 图边中 91.5% 只是 MemOS 内部合并/重写谱系，语义关系极稀疏（平均每活跃节点仅 `0.25` 条 `RELATED_TO/SIMILAR_TO`） |
| **状态分布（墓碑率）** | `activated: 34,213 (50.9%)`、`deleted: 16,290 (24.2%)`、`archived: 13,560 (20.2%)`、`completed: 2,100 (3.1%)`、`context_only: 619 (0.9%)`、`skipped: 437 (0.7%)` | **49.1%（33,006 节点）为非活跃数据/软删墓碑**，持续占用 Neo4j 磁盘与扫描开销 |
| **记忆类型分布** | `LongTermMemory: 47,130`、`UserMemory: 12,805`、`DreamDiary: 3,234`、`SkillMemory: 2,595`、`Context: 1,262`、`InsightMemory: 167`、`WorkingMemory: 22`、`ToolTrajectoryMemory: 4` | `InsightMemory`（167 条）与 `DreamDiary`（3,234 条）在 Qdrant 中均为 **0 条** |
| **空间/租户分布** | `hermes` 空间 **`67,079` 节点（99.79%）**（其中活跃 `34,124`）；其余 11 个测试/遗留空间合计仅 `140` 节点（含 `rot-test: 71`、`reasonix: 24`、`None: 15` 等） | 实质上是**单租户个人库**，多租户隔离需求极低（但隐私分级 `Tier-0 / Tier-1` 需求极强，MemOS 恰恰缺失） |
| **活跃节点来源桶** | `timestamp_session (202*): 16,726`、`*magic*: 6,267`、`*wechat*: 3,589`、`(null): 3,350`、`cron_*: 3,293`、`other: 988`；`app_id=codex-memory: 11` | `magic` 全状态共 `17,907` 节点（含 10,139 archived）、`wechat` 全状态共 `4,228` 节点；仍有 `3,293` 条 `cron_*` 活跃节点混在主空间 |
| **活跃节点长度畸形** | 活跃 34,213 节点总字符 **`152,567,880`**（均长 4,459 字符）；其中 **`<500`: 27,113**、`500–2k`: 5,175、`2k–10k`: 1,330、`10k–50k`: 45、**`>=50k`: 550 节点（均长 25 万字符，最大 `2,225,399` 字符！）** | **仅 `1.6%`（550 个）超长节点占据 `90.1%`（1.375 亿字符）活跃正文**，是 Neo4j 5.2 GB 膨胀与 Dream `source_over_budget` 的核心元凶 |
| **多模态与溯源属性** | `HAS_FILE_IDS: 0`、`HAS_HISTORY: 0`、`HAS_URL: 2,546`（仅 5 条活跃）、`HAS_SOURCES: 61,841`、`HAS_EMBEDDING_PROP: 8,227`（旧版把向量直存节点属性！） | **MemOS 多模态字段在生产中完全为空（`file_ids = 0`）**；8,227 节点仍残留冗余浮点数组 |
| **索引与一致性缺陷** | 仅 4 个 RANGE 索引（`created_at`, `memory_type`, `updated_at`, `user_name`），**无 `id` 索引、无 `status` 索引**；存在 **`13` 组重复 ID（39 节点）** | 每次按 `id` 精确查/删均触发全表/属性扫描；重复 ID 从 10 月 21 日的 10 组/20 节点增至 13 组/39 节点 |
| **Neo4j vs Qdrant 漂移** | Neo4j `activated = 34,213` vs Qdrant `activated = 40,829`（**差值 `+6,616`**）；Neo4j `SkillMemory = 2,595` vs Qdrant `814`（差值 `-1,781`） | **双库强一致性缺失**（无分布式事务，Batch 45/48 明确标注“图/向量原子性仍开放”），导致 6,616 个幽灵向量参与召回竞争 |
| **月度写入增速** | 2026-05: 12,456 → 06: 3,020 → 07: 2,167 → 08: 3,048 → 09: 9,453 → 10: 14,645 → **11: 21,913** → 12（前7天）: 517 | 11 月因微信/Magic 批量接入达峰值（2.19 万/月）；12 月因微信隐私契约中断增速骤降 |

#### C. MemOS Dream 检查点与已知故障模式实证

- **Dream 实时状态**（`/srv/data/memos/dream-batching/signals.json`，`root 0600`，`mtime: 2026-12-07 10:57:54 CST`，大小 `4,134 B`）：`cube=hermes` 当前 **`pending_memory_ids = 97`**（较 2026-11-23 的 3,486 条大幅下降，得益于当日手动停容器裁剪 318 个 Neo4j 已删幽灵 ID + 本地热修 `budget.py` 将 `max_batches 4→12`、`max_calls 16→48`）。
- **已文档化的系统性故障模式**（来自 `/srv/ops/runbooks/memos-dream-batching.md`、`hermes-memory-recall.md`、`hermes-memory-mutations.md`、`memos-dream-budget-patch-20261123.md` 及 `/home/ayin/Current_Works/hermes-memory-rot-test/REPORT*.md`）：
  1. **Dream 契约脆弱（L3 Fork 债）**：2026-10-29 一天内连续发布 4 个紧急版本（`dream-batching` → `dream-live-receipt` → `dream-motive-contract` → `dream-source-handle`），仍发生模型伪造 50 个批次外 source ID、DeepSeek HTTP 402 余额失败、硬编码 `DreamBudget` 致队列净增、已删 ID 永不消费等故障；本地补丁一换上游 release 即被覆盖。
  2. **记忆腐烂核心缺陷（R1–R7 & MEM-01~03）**：虽然 Batch 41/42/45/48 修复了定向 ID 纠错、显式 `writable_cube_ids` 删除、Community `get_by_metadata` 过滤器与单 ID 写入，但**跨库（Neo4j+Qdrant）原子性、演化副本级联删除、演化 LLM 脑补（R4）、历史重复 ID（现 13 组/39 节点）、通用 filter 删除及真实日常任务收益**在 runbook 中全部仍标记为 **未关闭/待验收**。
  3. **Hermes 侧同步缺陷**：`memos-conversation-bridge.py` 存在“部分失败后仍推进全局时间游标导致永久跳过失败批次”（MEM-01）、系统注入过滤不完整（MEM-02）与子代理/定时任务隔离缺口（MEM-03）。

#### D. `ayin-wechat`、`ayin-magic`、`codex-memory` 与 `~/.hermes` SQLite 结构及媒体计数

| 数据域与数据库 | 大小 | 核心表与精确行数（Zero Text） | 媒体 / 文件计数与多模态现状 | 对 MemOS 的实际写入依赖 |
|---|---:|---|---|---|
| **`/srv/data/ayin-wechat/state.sqlite`** | **`7,970 MiB`** (`7.78 GiB`) | `messages`: **1,525,627**（**986** 会话，跨度 `2020-08 ~ 2026-11`）；`versions`: 1,525,652；`content_revisions`: 1,525,652；`observations`: 1,535,861；`memory`: 1,525,652（`not_submitted=1,525,494`、`verified=155`、`recheck_pending=3`）；**`media_links`: 380,728**；`media_objects`: **1**；`media_memory`: **1**；`sync_jobs`: 265（text verified 152, media deferred 110, text retry 3）；`batches`: 5,560 | **`media_links` 380,728 条**：`not_checked/pending_original=371,546`、`reference_missing=9,179`、`representation_archived=2`、`archived/native_verified=1`。原始微信图片/语音/视频全部留在 `ayin-win1` (`E:/AyinData/ayin-wechat/collector`)，服务器 `objects/` 仅 1 个文件（0.14 MiB）。`archive/` 含 **1,525,652 个小 JSON**（逻辑 2.25 GiB → 块分配 **6.6 GiB**）；`schema-backups/` 占 **9.75 GiB**（67 文件）；`identity/state.sqlite` `21.45 MiB` | **两层耦合**：(1) 实时受控两会话同步 `sync_worker.py`（仅写 155 条，**自 2026-11-24 因 `simple_struct.py` 哈希变更触发 `privacy_source_changed` 已完全停摆**）；(2) 历史理解批处理写入（Neo4j 现存 `3,589` 条 `*wechat*` 活跃节点）。**核心原始库完全独立于 MemOS** |
| **`/srv/data/ayin-magic/state.sqlite`** | **`98.04 MiB`** | `documents`: **123**（全部 `projection_state=complete`）；`versions`: **282**；`memories`: **32,706**（`confirmed & active=1`: **120**、`retired & active=0`: 17,335、`superseded & active=1`: 10,431、`retired & active=1`: 4,780、`unconfirmed`: 40）；`tasks`: **530**（candidate 327, source_changed 201, cancelled 2）；`memory_audits`: 172（complete 143, waiting_summary 11, publishing 11, auto_hold 4）；`recording_corrections`: **0**；`events`: 24,107（其中 `memory_revision_retired` 22,115）；`cloud_aliases`: 15 | `archive/` 含 1,522 个 JSON/MD 文件（132 MiB，保存转写/纪要，**无原始音频落盘服务器**）；**`memory-retirements/` 含 22,115 个 JSON 文件（671 MiB / 分配 723 MiB），占整个 Magic 目录 67% 体积**，纯为应付 MemOS 精确 ID 退库审计的副产品！同步生成 23 篇 Wiki 与 13 篇课程页 | 仅通过 `ayin_magic/memory.py` 的 3 个接口（`/product/add`, `/product/get_memory`, `/product/delete_memory`）将 120 条 `recording-v1` 活跃块推入 MemOS（Neo4j 另残留 6,267 条旧 `*magic*` 活跃节点）。**核心录音/任务/纠错账本完全独立于 MemOS** |
| **`/srv/data/memos/codex-memory/queue.sqlite3`** | **`0.25 MiB`** | `turns`: **550**；`candidates`: **38**（`awaiting_confirmation=30`, `verified=8`，全部 `source_kind=user_statement`, `device=server`，创建于 `2026-11-17 ~ 11-19`） | 仅含每日 SQLite 快照（`/srv/data/memos/codex-memory/snapshots/`） | **极轻单向写入依赖**：`hook.py`（UserPromptSubmit）+ `server.py`（5 个 MCP 工具）仅读写本地 SQLite；仅 `worker.py`（每 2m 定时器）调用 MemOS `/product/add` + `/product/get_memory` 验真（上线至今仅写入 **8 条**已验真记录！） |
| **`/home/ayin/.hermes/state.db`** | **`2,445 MiB`** (+65 MiB WAL) | `sessions`: **2,176**（`cron=1,565`、`weixin=141`、`feishu=139`、`subagent=102`、`api_server=60`、`cli=60`、`tui=24`、`acp=20`、`desktop=19`、`webui=19`、`napcat=9`、`telegram=1`）；`messages`: **108,763**（附 FTS5 + trigram 索引）；`session_model_usage`: 2,357 | `memories/`: 133 文件（0.80 MiB，含 117 备份）；`MEMORY.md` 4,389/4,400 chars，`USER.md` 2,740/2,750 chars；`memos-local/memos.db` `0.49 MiB`（旧版遗留）；`profiles/*` 共 8 个独立 `state.db`（合计 ~42 MiB） | Hermes 会话原文与 FTS5 索引完全独立于 MemOS；MemOS 通过 `memtensor` provider、MCP 桥与 15m 同步脚本接入 |

---

### 1.3 MemOS 全域上下游读写依赖表（Fan-In / Fan-Out Dependency Map）

#### A. Fan-In（所有调用 MemOS / Neo4j / Qdrant 的读写方）

| # | 调用方 / 组件 | 位置与运行方式 | 接入目标与协议 | 读写模式 | 使用的具体端点 / 工具 | 当前实测状态 | 迁移改动量评估 |
|---|---|---|---|---|---|---|---|
| 1 | **Hermes 主网关 + `game-dev`/`security` Profile** | `~/.hermes/memos-plugin/adapters/hermes/{__init__,bridge_client}.py`（软链自 `plugins/memory/memtensor`） | `http://localhost:8000` (HTTP) | **Read + Write + Feedback + Delete** | `/product/search`, `/product/add`, `/product/feedback`, `/product/delete_memory`, `/product/get_memory` | 活跃运行（主网关 + 2 Profile；其余 6 Profile `provider=None`） | **中**（2 个核心适配文件，已有完整回归套） |
| 2 | **Hermes `memos-mcp` + PC1 只读共享入口** | `~/.hermes/scripts/memos-mcp-bridge.py` + `ayin-mcp-entry.py memos-read`（PC1 经 SSH stdio） | `http://localhost:8000` (MCP stdio → HTTP) | **Read + Write**（PC1 强制只读 5 工具） | 9 工具调用 `/product/{search,add,feedback,get_memory,delete_memory,get_memory_dashboard}` | 活跃运行（含 PC1 远端只读） | **低–中**（单 Python 文件，面向 MCP 协议层即可平滑切换） |
| 3 | **Hermes 对话增量桥 Cron** | Cron `68f646e29dc8`（每 15m），`~/.hermes/scripts/memos-conversation-bridge.py` | `http://localhost:8000` (HTTP) | **Write** | `/product/add` | 启用（历史已证实 MEM-01/02/03 缺陷） | **低**（应退役，由事件湖直接消费 `state.db`） |
| 4 | **Hermes 夜间整理 Cron** | Cron `c1b68e9c1bef`（03:00 Dream 固化）+ `c206698dd2d6`（04:30 记忆整理） | 经 Hermes Agent / MCP 工具间接调用 | **Read + Write + Curate** | 经 `memos-mcp` / `MEMORY.md` 工具 | 启用（依赖 LLM 触发） | **低**（替换为确定性批处理调度） |
| 5 | **Ayin Dashboard Neo4j 统计 Cron** | Cron `ff113ed7e95e`（每 5m），`neo4j-stats-refresh.sh` → `/var/www/ayin-dashboard/stats.py` | **`http://localhost:7474`**（**直连 Neo4j HTTP Cypher**） | **Read** | 直接执行 5 条 `MATCH` Cypher 写 `/var/www/ayin-dashboard/stats.json` | 启用 | **极低**（1 个 40 行统计脚本改查新库） |
| 6 | **`ayin-magic` 记忆同步** | Hermes Cron `13060ac1ec9b`（每 2m），`/srv/apps/ayin-magic/current/ayin_magic/memory.py` | `http://127.0.0.1:8000` (HTTP) | **Write + Readback + Delete** | `/product/add`, `/product/get_memory`, `/product/delete_memory` | 活跃运行（已确认 120 活跃录音块） | **低**（仅 3 个 HTTP 调用集中在 `memory.py`） |
| 7 | **`ayin-wechat` 受控同步与理解模块** | System timer `integration--ayin-wechat-memos.timer`（每 2m）+ `/srv/apps/ayin-wechat/current/{memory_worker,media_memory_worker,understanding_worker,text_query,media_query,understanding_query}.py` | `http://127.0.0.1:8000` (HTTP) | **Write + Read + Delete** | `/product/add`, `/product/search`, `/product/get_memory`, `/product/delete_memory`, `/product/scheduler/status` | **主同步已故障停摆 13 天**（`privacy_source_changed`）；理解批处理已暂停待审 | **中**（解除 21 文件隐私补丁耦合后反而大幅简化！） |
| 8 | **Codex 官方 OpenAPI MCP（server / PC1 / PC2）** | `/srv/apps/memos/integrations/codex-mcp/20261026-v1/entry.py`（经 **`docker exec -i memos-api-docker`** 直入容器） | `http://127.0.0.1:8000`（容器内 loopback） | **Read + Write + Admin**（21 工具） | 全套 `/product/*` + Dream/Scheduler/Cube 管理端点 | 已安装（三机配置，PC1/PC2 经 SSH 调用） | **中**（强耦合 `memos-api-docker` 容器与 OpenAPI，需替换为统一 `ayin-strata` MCP） |
| 9 | **Codex 自动记忆队列 (`codex-memory`)** | `hook.py` + `server.py` (v2) + `codex-memory-worker.service`/`.timer`（每 2m，`worker.py`） | `http://127.0.0.1:8000` (仅 `worker.py`) | **Write + Readback** | `/product/add`, `/product/get_memory` | 运行中（累计仅交付 8 条） | **极低**（仅改 `worker.py` 203 行中的 2 个 POST） |
| 10 | **DSH Web 插件 (`dsh-memos-plugin` 0.1.2)** | `/home/ayin/dsh-memos-plugin/lib/index.js`（仅 `web` profile） | `http://localhost:8000` (HTTP) | **Read + Write + Feedback + Delete** | 5 工具调用 `/product/{search,get_memory,add,delete_memory,feedback}` | 活跃运行（`dsh-web`） | **低**（单 JS 文件，或切至统一 MCP） |
| 11 | **`ayin-autoloop` 记忆证据检索** | `/srv/apps/ayin-autoloop/current/integration/src/memory.ts` | `http://127.0.0.1:8000` (HTTP) | **Read-Only** | `/product/search`（`mode=fast`, `top_k<=8`） | 活跃部署 | **极低**（单 TS 文件 1 个读接口） |
| 12 | **Claude Code MCP (`~/.claude/mcp.json`)** | `/home/ayin/.hermes/mcp-servers/memos-mcp/server.py` | `http://127.0.0.1:8000` + **`http://localhost:7474` 直连 Neo4j** | **Read + Write + Direct Cypher** | MemOS HTTP + **硬编码明文 Neo4j Basic Auth 直跑 Cypher** | 已配置（**高危安全债**） | **极低**（立即替换为统一只读/受控 MCP 并移除硬编码凭据） |
| 13 | **`ayin-portal` 记忆图谱视图 & Admin Nginx** | `MemoryView.vue` → Nginx `/api/memory-graph` → `memory-graph-api` (`:8200`)；`memos-admin` / `interactive-memory` → `:8000` | **`bolt://localhost:7687`**（**直连 Neo4j**）& `:8000` | **Read-Only** | `graph_api.py` 3 种 Cypher 查询（列表/关键词/1-hop 展开） | 活跃运行 | **低**（`graph_api.py` 仅 337 行，3 个查询可直接切 SQLite/PG 图表） |
| 14 | **`memos-path-bridge`** (`:8010`) | `~/.hermes/scripts/memos-path-bridge.py` (`systemd user`) | `127.0.0.1:8010` → `127.0.0.1:8000` | 代理重写 | `/search/memory` → `/product/search` 等 | **休眠僵尸**（最后请求 `2026-10-15`） | **零**（确认无外部脚本依赖后可直接退役） |
| 15 | **宿主机健康监控 (`health-v2` / `selfcheck`)** | `~/.hermes/scripts/health-v2.py`、`memos-healthcheck.sh`（已禁用） | `:8000/health`、Docker 状态、`memory:bridge` | **Read-Only Probe** | HTTP `/health` + 容器检查 | 活跃运行 | **极低**（更新探针目标清单） |

> **确认无 MemOS 依赖的核心现役组件**：`ayin-paseo`（`control.json` 与配置零命中）、`ayin-control`、`wemux`、以及 Hermes 6 个子 Profile（`code-worker` / `ops-worker` / `researcher` / `writer` / `carnice` / `zhanwei-sentinel`）。

#### B. Fan-Out（`memos-api-docker` 的所有下游与外发依赖）

| 下游目标 | 地址 / 配置（脱敏） | 角色 | **隐私与稳定性审计评级** |
|---|---|---|---|
| `neo4j-docker` | `bolt://neo4j-docker:7687` | 主节点/关系库 | **高资源开销**（4.97 GiB RAM+Swap，无 `id`/`status` 索引） |
| `qdrant-docker` | `qdrant-docker:6333` (`neo4j_vec_db_2048`) | 2048 维向量检索 | **低内存可用**（290 MiB RAM），但存在 **6,616 条幽灵活跃向量漂移** |
| `redis-docker` | `redis-docker:6379` | 队列（已关闭：`MEMSCHEDULER_USE_REDIS_QUEUE=false`） | **冗余空转**（0 keys） |
| **`memreranker-proxy` → MemTensor 云端** | `http://host.docker.internal:8001` (`0.0.0.0:8001`) → `https://memos.memtensor.cn/api/openmem/v1/rerank`（经 Mihomo `:7890`） | 检索结果云端重排 (`memos-reranker-0.6b`) | **P0 Tier-0 隐私红线冲突**：默认路径将检索 Query 与候选记忆正文外发至第三方云端；且代理监听 `0.0.0.0` |
| **DeepSeek 云端 LLM** | `https://api.deepseek.com/v1` (`deepseek-v4-flash`) | MemReader 抽取、Feedback、Reorganizer、Dream | **Tier-0 边界冲突 + 外部配额脆弱**（曾因 HTTP 402 阻断整条纠错/整理链） |
| **Qwen3-VL 云端 Embedder** | `MOS_EMBEDDER_BACKEND=qwen3_vl` (`qwen3-vl-embedding`, 2048d) | 文本/多模态嵌入向量生成 | **Tier-0 边界冲突**：新写入记忆需经外部 API 向量化（本地 `llama-embedding` 未运行） |

---

## 2. Langfuse 与可观测性深度审计（Langfuse & Observability Audit）

### 2.1 真实运行状态、停机时间线与资源代价

- **实时容器状态（2026-12-07 12:38 实测）**：全部 **6 个 Langfuse 容器均处于 `Exited` 停止状态**，且运行态 `RestartPolicy = no`（尽管 `/home/ayin/langfuse/docker-compose.yml` 声明 `restart: always`），`OOMKilled = false`：
  - `langfuse-langfuse-web-1`：`Exited (137)` 于 `2026-12-07 08:44:25 CST`（日志确认收到 `SIGTERM`，超过 Docker 10s 宽限期后 SIGKILL）
  - `langfuse-langfuse-worker-1`：`Exited (137)` 于 `2026-12-07 08:44:25 CST`（日志显示已完整完成 ClickHouseWriter / Redis / Prisma / Tokenizer 优雅关闭）
  - `langfuse-postgres-1`、`langfuse-redis-1`、`langfuse-minio-1`：`Exited (0)` 于 `2026-12-07 08:44:26 CST`
  - `langfuse-clickhouse-1`：`Exited (0)` 于 `2026-12-07 08:44:30 CST`
  - **健康监控副作用**：`/home/ayin/.hermes/health/state.db` 与 `health-selfcheck/state.db` 自 `08:44:47 CST` 起已连续记录 **47 次** `warning/failed` 告警（6 个 open incidents），持续制造运维噪声。
- **RAM 成本实测与推断**：
  - **当前常驻（停机态）**：`0 MiB`。
  - **运行态推断成本（约 `8.29 GiB` RAM）**：直接查询 `health/state.db` 的分钟级 `host:memory` 采样序列，在 6 容器停机的精确 63 秒窗口内：
    - `08:43:43 CST`（停机前）：`MemAvailable = 25.24 GiB` (`27.11 GB`)，`host:psi:memory = 0.0`
    - `08:44:46 CST`（停机后 16 秒）：`MemAvailable = 33.53 GiB` (`36.00 GB`) → **瞬时释放 `+8.29 GiB`（`+8.90 GB`）物理内存**
    - *反证排除*：本地 `basalt` 进程（PID `2474685`）启动于 **`11:10:44 CST`**（2.5 小时后，此时 `MemAvailable` 从 `33.3 GiB` 骤降至 `11.8 GiB`），故 `08:44` 的 8.29 GiB 内存释放高度归因于 Langfuse 6 容器栈（*注：因容器已停机无直采 cgroup 峰值，严谨标注为宿主机窗口差分推断*）。
- **磁盘成本实测（即便停机仍持续占用 NVMe！）**：

| Docker 卷 / 镜像项 | 实测占用 | 说明 |
|---|---:|---|
| `langfuse_langfuse_clickhouse_data` | **`27.05 GB`** | **头号空间黑洞**（注：`/var/lib/docker/volumes` 仅 root 可读，未拆表核验；经验上 ClickHouse 默认配置常含大量 `system.trace_log`/`metric_log`/`query_log` 膨胀，建议清理前核验） |
| `langfuse_langfuse_minio_data` | `2.155 GB` | S3 事件/媒体原始载荷缓存 |
| `langfuse_langfuse_clickhouse_logs` | `1.644 GB` | ClickHouse 服务日志 |
| `langfuse_langfuse_postgres_data` | `63.72 MB` | 项目元数据与配置 |
| `langfuse_langfuse_redis_data` | `1.56 MB` | 队列缓存 |
| 6 个容器镜像合计 | `5.17 GB` | `worker 1.59G` + `web 1.39G` + `clickhouse 1.14G` + `postgres 645M` + `minio 235M` + `redis 170M` |
| **Langfuse 磁盘总占用** | **`~36.08 GB`** | **占整块 961 GB NVMe 根分区的 3.8%**（当前根分区 78%，距 85% 告警线仅余 65 GB 缓冲！） |

### 2.2 实际埋点覆盖率与工程价值评估

| 运行面 / Harness | Langfuse 接入现状（基于 runbooks + 配置核验） | 采集模式与缺口 |
|---|---|---|
| **Hermes 主网关 (`ayin-server`)** | 已启 `observability/langfuse` (`langfuse==4.12.0`) + Batch 46 `memory_provenance=true` | `sanitized` 模式；10-21 修复 Context detach 仅验证 2 轮微信对话，飞书复测与 `memory_provenance` 真实模型回合均未验收；`v3.175.0` 不支持 `/api/public/v2/observations`（404）；`totalCost=0` 无法当账单 |
| **DSH Web (`web` profile)** | 已启 `dsh-plugin-langfuse@0.8.0-ayin.1` → `127.0.0.1:3010/api/public/otel/v1/traces` | 仅 `metadata` 省略模式，Scores 关闭；仅验收合成事件 + 1 次 HTTP 402 失败，日常成功任务与其他 Profile 未验收 |
| **`ayin-win1` (PC1) / `ayin-win2` (PC2)** | **未启用** | PC1 仅在 Scratch 隔离验证了 SDK 安装，公网 `lf.ayinserver.xin` 被 Cloudflare Error 1010 拦截尚未处理；PC2 零接入 |
| **Codex / `ayin-paseo` / `ayin-control` / `ayin-autoloop` / `wemux` / Hermes 7 个非默认 Profile** | **零接入** | 完全不在 Langfuse 视野内 |

**可观测性审计结论**：
- **投入产出比严重失衡**：以 **~8.3 GiB RAM（45 GiB 宿主的 18.4%）+ 36.1 GB 磁盘 + 6 个异构中间件容器（ClickHouse/PG/Redis/MinIO/Web/Worker）** 的企业级重栈代价，仅覆盖全网 <20% 的 Agent 回合，且连真实费用核算、跨 Harness 关联（Wemux/Paseo/Codex）、全通道覆盖都未闭环，停机后业务反而零感知。
- **对 `ayin-lens` 的建议**：**不建议继续常驻 Langfuse**。在 ADR-0005 中将其裁决为 **退役（优先）或冷备份后回收 36 GB 空间**；`ayin-lens` 采用 **轻量本地 OTLP/JSONL 接收器 + SQLite/PG 结构化 Trace & Cost 账本（<100 MiB RAM，<1 GB 磁盘，内置 Tier-0 脱敏器与 Conformance Eval 核）**，原生嵌入 `ayin-axis` / `ayin-vessel` 协议层，一步覆盖所有 Harness（Hermes / Codex / DSH / Paseo / 本地 Qwen4）并记录真实的 Token/耗时/记忆溯源/人类注意力损耗。

---

## 3. 迁移工作量量化与三方案深度对比（承接 OD-02）

### 3.1 真实迁移工作量拆解（基于实测资产量，绝非估算拍脑袋）

若从 MemOS 迁出或重构，实际工程量可精确拆分为 **数据面** 与 **代码适配面** 两部分：

1. **数据面迁移工作量（远小于直觉！）**：
   - **微信（1,525,627 消息 / 380,728 媒体链接）与 Magic（123 录音 / 282 版本）的原始真相源本来就在独立 SQLite + 文件归档中**，**零需从 MemOS 抢救原始数据**！
   - **真正需要从 Neo4j 导出清洗的有效记忆规模**：
     - 全库 67,219 节点中，剔除 33,006 非活跃/墓碑（冷归档至只读 Parquet/SQLite 备查即可）与测试空间 89 活跃节点，**真实 `hermes` 活跃记忆仅 `34,124` 条**；
     - 进一步剔除已在 `ayin-magic`（6,267 活跃节点）与 `ayin-wechat`（3,589 活跃节点）拥有上游权威源的衍生记忆，以及 `3,293` 条 `cron_*` 噪声节点，**仅存留于 MemOS 的“纯对话/手工沉淀”活跃记忆约 `20,975` 条**（其中 550 条 `>=50k` 字符巨型节点必须先拆块或降级为冷文档引用）。
   - **向量重算工作量（最大隐性决定因素）**：
     - **如果保留 Qdrant `neo4j_vec_db_2048` 集合（Option C）**：对于未变更文本的活跃节点，可直接按 ID 保留/同步现有 2048d 向量，仅清理 6,616 幽灵向量 + 9,793 旧 1024d 僵尸点 → **零大规模重算成本**！
     - **如果更换为本地 Embedding 模型（满足彻底 Tier-0 离线化）**：重算 ~34k 条活跃文本（拆块后约 40k–50k chunks）在 RTX 5060 Ti (16 GB VRAM) 上用本地 `Qwen3-Embedding` / `BGE-M3`（经 ADR-0004 GPU 租约离线批跑），吞吐约 300–800 chunks/s，**纯计算耗时仅需 2–5 分钟**！
2. **代码适配面迁移工作量（14 个触点分级）**：
   - **直接可淘汰（3 处，0 迁移成本）**：`memos-path-bridge`（僵尸）、`redis-docker`（空转）、`memos-conversation-bridge.py`（有 MEM-01/02/03 缺陷，改由事件湖直接消费）。
   - **极低改动（5 处，每处 <0.5 人日）**：`codex-memory-worker`（改 2 个 POST）、`ayin-autoloop/memory.ts`（1 个搜索端点）、`ayin-dashboard/stats.py`（40 行统计）、`memory-graph-api/graph_api.py`（337 行 3 查询）、`Claude Code memos-mcp`（废弃硬编码脚本改挂统一 MCP）。
   - **中低改动（4 处，每处 0.5–1.5 人日）**：`ayin-magic/memory.py`（3 端点）、`dsh-memos-plugin`（5 工具）、`hermes memos-mcp-bridge.py`（含 PC1 只读入口）、`hermes memtensor adapter`（2 文件）。
   - **高收益解耦（2 处，每处 1–2 人日）**：`ayin-wechat`（摆脱 21 个 MemOS 隐私 monkey-patch 与 `privacy_source_changed` 脆弱锁定，直接向 `ayin-strata` 写入脱敏/Tier-0 事件）；`codex-mcp` 三机配置（从 `docker exec memos-api-docker` 21 工具改为标准 `ayin-strata` 统一 MCP）。
   - **总计可控工期**：若提供兼容薄层（Strangler Facade），**核心底座 + 首批切流仅需 1–2 周工程量**，且全程支持逐端灰度与按回退点秒级回退。

---

### 3.2 三大架构候选方案深度对比

- **Option A · 保留并加固 MemOS**：为 4 容器补 `MemLimit`、修 Dream 契约与 `simple_struct.py` 隐私漂移、关闭或本地化 `memreranker-proxy`、为 Neo4j 补 `id`/`status` 索引、以扩展属性外挂多模态引用。
- **Option B · 一次性全面替换为轻量多模态分层记忆**：停用整个 MemOS 栈（含 Qdrant/Neo4j/API），一次性重构为“不可变事件湖 + PG/SQLite 关系/时态图 + 新向量库 + 可审计 Markdown 语义核 + 多模态 Blob 索引”，同步重写全部 14 个上游读写方。
- **Option C · 混合绞杀演进（Hybrid Strangler Evolution，推荐）**：
  - **复用**：保留低内存高成熟度的 **`qdrant-docker`（290 MiB RAM，开启 int8 量化 + `on_disk` HNSW + 命名多向量空间）**，直接复用并统一 `ayin-wechat` / `ayin-magic` 已经跑通的“不可变事件湖 + 版本绑定纠错账本”设计范式；
  - **新建极简中枢 (`ayin-strata`)**：单一轻量网关（HTTP + 统一 MCP）管理 **4 层物理存储**：
    1. **L0 不可变事件湖（Immutable Event Lake）**：SQLite/PG + 内容寻址归档（WeChat/Magic/Hermes/Codex/未来穿戴统一 `IngestionEvent` 信封 + `privacy_tier` 硬标签）；
    2. **L1 多模态资产与时序索引（Multimodal Asset & Span Index）**：`media_assets`（SHA-256、热/温/冷存储位置、MIME、隐私级别）+ `media_spans`（`t_start_ms`, `t_end_ms`, 说话人, 关键帧路径, OCR/VLM 衍生版本）；
    3. **L2 双时态实体-事件图谱 + 纠错账本（Bitemporal Graph & Correction Ledger）**：SQLite/PostgreSQL 有类型节点表（`Entity`/`Event`/`Claim`/`MediaAsset`/`Artifact`）+ 有向带权时态边表（`valid_from`/`valid_to`/`observed_at`/`superseded_by`）+ FTS5/pg_trgm 精确检索；**版本绑定用户纠错表**物理优先于一切模型衍生摘要；
    4. **L3 语义向量索引（Qdrant Named Vectors）+ 可审计 Markdown 语义核**：Qdrant 仅存**经确认活跃的精炼记忆与多模态分片向量**（文本 / 图像 / 音视频关键帧独立命名向量空间），与关系图通过 `tx_outbox` 对账消除幽灵向量；高优先级个人偏好与规则沉淀为可 Git 审计的 Markdown 核（突破 4,400 字符硬锁）。
  - **替换/降级**：用 `ayin-strata` 渐进承接全部读/写方，**按 ADR-0004 用本地 `Qwen4-35B-A3B` / VLM 显存租约批处理替换脆弱的云端 DeepSeek Dream 循环**，最终完整下线 `neo4j-docker`、`memos-api-docker`、`redis-docker`、`memreranker-proxy`、`memos-path-bridge`。

#### 多维对比矩阵（重点评估未来超级 AI 多模态记忆兼容性）

| 评估维度 | Option A：保留并加固 MemOS | Option B：一次性全替换轻量多模态底座 | **Option C：混合绞杀演进（推荐）** |
|---|---|---|---|
| **1. 文本 + 百万级聊天（WeChat 152 万条）** | **差**：MemOS 把聊天拆碎为弱结构 `:Memory`，21 个隐私补丁极易因小改版中断（当前已断 13 天）；百万级写入会瞬间拖垮 Neo4j | **优**：原生事件湖承载百万级消息（SQLite/PG FTS5 + 分层摘要），按需索引高价值事件 | **优**：直接收编现有 `ayin-wechat/state.sqlite` 范式，零大搬迁，立刻消除 21 文件补丁耦合 |
| **2. 图像多模态（38 万 WeChat 媒体链接 / 截图 / 文档）** | **差**：Neo4j `file_ids=0`，`memos_clip=0`；图片强耦合云端 `qwen3-vl-embedding` + 补丁式 `image_parser.py`，无法管热/温/冷大文件 | **优**：独立 `media_assets` + 内容寻址存储 + 视觉/OCR/Caption 多版本衍生表 | **优**：同 B，且直接利用现有 Qdrant `v1.15.3` 原生 **Named Vectors**（同一点并存 text + image/VLM 向量），无需换向量引擎 |
| **3. 长录音与时间戳（`ayin-magic` 课程/会议）** | **差**：无原生 `t_start_ms..t_end_ms` 与说话人锚点，被迫把录音切碎写进 2.2 万条 chunk（退库产生 723 MiB 垃圾回执！） | **优**：原生 `Episode -> MediaSpan(t_start, t_end)`，摘要与原文时间戳精确回链，支持 Whisper 按需 GPU 租约重转写 | **优**：同 B，且立即消灭 `ayin-magic` 的 2.2 万条 MemOS 退库维护逻辑 |
| **4. 未来智能眼镜连续视频关键帧/片段（核心前瞻）** | **极差（架构不兼容）**：MemOS 面向对话文本设计，面对每天数万帧视觉流会出现：无分层 `Clip→Keyframe→Scene` 模型、单节点文本膨胀、JVM/Neo4j 内存雪崩、云端 API 费用与带宽爆炸、隐私彻底失守 | **优**：边缘提取关键帧 → 冷热分层 Blob 归档（PC1 大盘/NAS + 服务器热索引）→ 本地 VLM 空闲批处理提炼 `Scene/Event` → 多模态向量与时间轴入图 | **优**：同 B，Qdrant 支持标量/二进制量化（`int8`/`binary`）+ `on_disk` HNSW，在 **<500 MiB RAM** 内可支撑百万级智能眼镜关键帧向量检索！ |
| **5. 跨模态实体-时间图谱（人×事×物×时×地）** | **极差**：Neo4j 虽是图库，但 MemOS 上层强约束为单一 `:Memory` 节点 + 91.5% `MERGED_TO` 内部边，**要改造成异构双时态图谱等于重写整个 MemOS** | **优**：PG/SQLite 双时态有类型实体/事件/媒体表 + 递归 CTE（1–3 跳在 10 万边量级 <2ms），Schema 完全自主演进 | **优**：同 B；彻底甩掉 Neo4j JVM 5 GiB 内存债，且 `memory-graph-api` 可直接升级展示“实体-时间-媒体”真图谱 |
| **6. 版本绑定用户纠错与防腐烂（ADR-0002）** | **差**：LLM 演化易脑补（R4）、删不级联（R2）、双库不一致（6,616 幽灵向量）、需持续在下游打补丁对抗上游行为 | **优**：原件不可变 + `CorrectionLedger` 声明式覆盖 + `tx_outbox` 保证图/向量严格同步 | **优**：直接吸收 `ayin-magic` 纠错账本与 `ayin-wechat` 证据护栏，物理禁止模型覆写用户纠错 |
| **7. Tier-0 隐私硬边界（ADR-0002）** | **高危不达标**：原生强依赖云端 LLM + 云端 Embedder + `memreranker-proxy` 外发 `memos.memtensor.cn`，维持本地隐私全靠脆弱外挂补丁 | **优**：`privacy_tier` 为内核一等公民；Tier-0 仅走确定性 SQL/FTS + 本地按需 `Qwen4`/本地 Embedder/本地 Reranker（遵守 ADR-0004） | **优**：Phase 0 立即斩断 Tier-0 外泄路径，Phase 2 彻底切换本地按需 GPU 批处理 |
| **8. 45 GiB RAM + 961 GB NVMe 约束** | **差**：即便加 cgroup 硬限，Neo4j + MemOS API + Qdrant 仍需 **`4–6 GiB` 常驻 RAM**，且受限后 JVM GC / 检索抖动风险高 | **优**：常驻 RAM **`<600 MiB`**（总释放 **~9.8 GiB RAM+Swap**），彻底消除 Swap 满载 | **极优**：保留 Qdrant（量化后 ~200–350 MiB）+ `ayin-strata`（~150 MiB）= **总常驻 `<500 MiB`**，**释放 ~10.0 GiB RAM+Swap + ~8.3 GB MemOS 磁盘** |
| **9. 迁移风险、停机窗口与回退复杂度** | **低**（短期无迁移），但**长期维护债持续复利爆炸**（已出现 L3 Fork 失控迹象） | **高**：Big-Bang 一次性切换 14 个上游消费者 + 全部历史数据，灰度与回退难度大，违反稳态演进原则 | **低（最均衡）**：按绞杀者模式分 3 阶段推进；Phase 1 双写+兼容代理零破坏；每步可独立验证与秒级回退 |
| **10. 开源供应链三档铁律（ADR-0002）** | **违背**：已被迫落入最差档 **L3 深度二开（Fork）**（21+ 隐私补丁 + 6+ 纠错/删除/Dream 补丁，无法跟进上游） | **符合**：自研极简微核 + L1 黑盒复用开源底座 | **最符合**：Qdrant / SQLite / PG 全部保持 **L1 纯黑盒上游镜像**（零改上游源码），个人语义逻辑全部收敛在可控自研薄层 `ayin-strata` |

---

## 4. 面向 ADR-0005 的分阶段落地建议（供决策参考，本审计不执行任何变更）

如果决策采纳 **Option C（混合绞杀演进） + Langfuse 退役/冷归档**，建议按以下零破坏顺序纳入后续施工：

### Stage 0 · 立即止血与减熵（0 架构迁移，需用户显式运维授权）
1. **Tier-0 隐私与安全漏洞排查**：核实 `memreranker-proxy` 对 `hermes` 空间检索的外发范围（限制绑定 `127.0.0.1` 并评估关闭/替换本地轻量 Reranker）；撤销 `/home/ayin/.hermes/mcp-servers/memos-mcp/server.py` 硬编码明文 Neo4j 凭据。
2. **清理明确空转与僵尸项**：停用并清理 `redis-docker`（0 keys）、`memos-path-bridge`（自 10-15 无流量）、回收遗留 1024d Qdrant `neo4j_vec_db`（快照后）、归档清理 `ayin-wechat/schema-backups/`（9.75 GiB 历史迁移前备份，核实 Restic 覆盖后释放）。
3. **Langfuse 拍板处置**：导出所需历史元数据（如有需要）→ 正式移除 6 个已停容器及 **`30.91 GB` 卷 + `5.17 GB` 镜像**，并同步更新 `health-v2` 巡检白名单消除 47 次无效告警；同时缓解 `MEMORY.md` / `USER.md` 仅剩 10–11 字符的写入锁死问题。
4. **评估微信同步阻断**：无需再在 MemOS 上继续叠第 22 个补丁修复 `simple_struct.py` 哈希；保持 `ayin-wechat` 全账号 SQLite 采集独立运行，待 Stage 1 直接接入 `ayin-strata`。

### Stage 1 · 建立 `ayin-strata` 统一网关、事件湖与多模态资产索引（绞杀层上线）
1. 在 `ayin-strata` 落地四张核心契约表（SQLite WAL 或复用现有 PostgreSQL）：`events`（不可变事件湖 + `privacy_tier`）、`media_assets` & `media_spans`（内容寻址 + 时间戳 + 热/温/冷位置，预留智能眼镜 `clip/keyframe/scene` 层级）、`graph_nodes` & `graph_edges`（双时态有类型图谱）、`corrections`（版本绑定用户纠错账本）+ `vector_outbox`（与 Qdrant 强对账）。
2. 在现有 `qdrant-docker` 创建新的标准化多模态集合（启用 `int8` 标量量化、`on_disk: true`、Named Vectors：`text` / `visual` / `audio_summary`），严格实现 **0 幽灵向量** 事务对账。
3. 提供统一 `ayin-strata` MCP 与 HTTP 兼容薄层，率先将低耦合写入方切换过来：`codex-memory-worker` → `ayin-magic` → `ayin-wechat` → `ayin-autoloop` → `dsh-web`。

### Stage 2 · 历史清洗迁移 + 本地按需 GPU 提炼闭环
1. 只读导出 Neo4j `34,124` 条 `hermes` 活跃记忆：
   - 将 550 条 `>=50k` 字符巨型节点拆离为文档归档引用；
   - 去重 13 组重复 ID、剔除已由 Magic/WeChat 权威源覆盖的旧块与 `cron_*` 噪声；
   - 将剩余约 `2.1 万` 条高价值活跃记忆 + `RELATED_TO/SIMILAR_TO` 关系导入 `ayin-strata` 双时态图谱与 Qdrant；将 3.3 万条历史墓碑压为只读冷归档包。
2. 将 Dream 夜间整理迁移为符合 **ADR-0004** 的确定性批处理作业：通过 `gpu_lease` 夜间按需拉起本地 `Qwen4-35B-A3B`（及未来本地 VLM / `dsh-stt-whisper`）执行 Tier-0 隐私提炼与跨模态实体消歧，产出带版本锚点的结构化事实与可审计 Markdown 语义核。
3. 将 `hermes`（含 PC1 只读入口）、`codex`（三机）、`ayin-portal` (`MemoryView` → 新图谱 API) 切换至 `ayin-strata`。

### Stage 3 · 退役 Neo4j 与 MemOS API，释放 ~10 GiB 内存债务
1. 连续 14 天影子验证与读回一致性验收通过后，制作最终不可变冷备份；
2. 下线 `neo4j-docker`、`memos-api-docker`、`memreranker-proxy` 及 `hermes` 旧 `memos-plugin`（865 MiB `node_modules`）；
3. **最终稳态收益预估**：
   - **内存/Swap 释放**：MemOS 栈释放 `~10.1 GiB`（RAM+Swap），加上 Langfuse 已停机不再重启省下 `~8.3 GiB` → **合计为 `ayin-server` 腾出 `~18.4 GiB` 内存空间**，叠加 ADR-0004 `basalt` 按需化后，彻底根除 15 GiB Swap 满载死机隐患；
   - **磁盘释放**：Langfuse `36.1 GB` + Neo4j/MemOS 镜像与冗余卷 `~10+ GB` + `ayin-wechat/schema-backups` `9.75 GB` + `ayin-magic/memory-retirements` 归档清理 `0.7 GB` → **可释放 `~50–56 GB` NVMe 空间**（根分区使用率有望从 78% 降至 ~72%）。

---

## 5. 观察缺口与待用户确认项（Open Questions for ADR-0005）

1. **Langfuse 历史 Trace 价值**：`langfuse_langfuse_clickhouse_data`（27.05 GB）中是否存在必须保留的评测基线 Trace，还是可以直接冷归档/彻底清除以立刻回收 ~36 GB NVMe？（另：今日 `08:44 CST` 停机是否为用户/其他维护会话主动停止，待确认。）
2. **微信 `understanding/` 目录体积**：因 `/srv/data/ayin-wechat/understanding` 属主为 `root:root 0700`，本轮只读审计未进入统计；在清理或迁入事件湖前需以特权只读盘点其磁盘占用与未完成的 295 条待审洞察。
3. **本地 Embedding / Reranker 选型边界**：ADR-0005 需拍板 Tier-0 数据是否强制 100% 本地向量化（如按需 GPU 批跑 `Qwen3-Embedding` / `BGE-M3` + 本地轻量 CPU/GPU Reranker），从而彻底切断对 `qwen3-vl-embedding` 云端与 `memos.memtensor.cn` 重排 API 的依赖。
4. **未来智能眼镜与大体积媒体冷热分层落点**：`ayin-server` 根分区仅剩 207 GB（且另有 885 GB NTFS 分区，`ayin-win1` 亦有大容量本地盘）；建议在 **Audit-3（全域个人资产盘点）** 中一并明确多模态原始大文件（音频/视频流）的主冷存落点与 `AyinLink` 同步策略。

---

### 附录：核心证据文件路径索引（均经只读核验）

- 宿主机与现役基线：[environment-baseline.md](file:///home/ayin/Current_Works/AyinOS/docs/project/environment-baseline.md)、[status.md](file:///home/ayin/Current_Works/AyinOS/docs/project/status.md)、[0002-architectural-principles-and-invariants.md](file:///home/ayin/Current_Works/AyinOS/docs/adr/0002-architectural-principles-and-invariants.md)、[0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md](file:///home/ayin/Current_Works/AyinOS/docs/adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)
- MemOS 与运维登记：[deployment--memos.json](file:///srv/ops/inventory/services/deployment--memos.json)、[integration--codex-memory.json](file:///srv/ops/inventory/services/integration--codex-memory.json)、[integration--ayin-wechat.json](file:///srv/ops/inventory/services/integration--ayin-wechat.json)、[deployment--ayin-magic.json](file:///srv/ops/inventory/services/deployment--ayin-magic.json)、[memos-dream-batching.md](file:///srv/ops/runbooks/memos-dream-batching.md)、[memos-dream-budget-patch-20261123.md](file:///home/ayin/.hermes/docs/ops/memos-dream-budget-patch-20261123.md)、[hermes-memory-recall.md](file:///srv/ops/runbooks/hermes-memory-recall.md)、[hermes-memory-mutations.md](file:///srv/ops/runbooks/hermes-memory-mutations.md)
- 记忆组件代码与状态：[worker.py](file:///srv/apps/memos/integrations/codex-memory/20261117-v1/worker.py)、[memos-path-bridge.py](file:///home/ayin/.hermes/scripts/memos-path-bridge.py)、[memreranker-proxy.py](file:///home/ayin/.config/memos/memreranker-proxy.py)、[graph_api.py](file:///home/ayin/scripts/graph_api.py)、[entry.py](file:///srv/apps/memos/integrations/codex-mcp/20261026-v1/entry.py)
- 腐烂与健康度历史证据：[REPORT.md](file:///home/ayin/Current_Works/hermes-memory-rot-test/REPORT.md)、[REPORT_DEEP_20261014.md](file:///home/ayin/Current_Works/hermes-memory-rot-test/REPORT_DEEP_20261014.md)、[REPORT_FULL_20261014.md](file:///home/ayin/Current_Works/hermes-memory-rot-test/REPORT_FULL_20261014.md)、[REPORT_HEALTHCHECK_CRON_20261015.md](file:///home/ayin/Current_Works/hermes-memory-rot-test/REPORT_HEALTHCHECK_CRON_20261015.md)
- Langfuse 登记与运行手册：[deployment--langfuse.json](file:///srv/ops/inventory/services/deployment--langfuse.json)、[langfuse-hermes.md](file:///srv/ops/runbooks/langfuse-hermes.md)、[langfuse-dsh.md](file:///srv/ops/runbooks/langfuse-dsh.md)
