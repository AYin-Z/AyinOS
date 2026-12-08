# AyinOS 总蓝图：极简心智模型、八大可独立产品与分阶段路线图（Master Blueprint）

- **状态**：`Converged (Phase 1.5 Frozen Baseline)`
- **日期**：2026-12-08
- **关联决议**：[ADR-0008（Tier-0 二维分级与 SpaceACL）](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009（模块化 Monorepo 与产品抽离）](../adr/0009-modular-monorepo-and-product-extraction.md) · [统一命名字典 v3](canonical-glossary-and-map.md) · [RFC-0001 ~ RFC-0006 清册](../rfc/README.md)
- **核心目标**：将前期累积的 6 篇 RFC 与 3 份专项调研彻底**去冗余、收敛、收口**为一张人人一页看懂的蓝图；同时将有价值的内核组件封装为 **8 个可独立导出、反哺主核的产品化子项目**（开源库 / 4C 2027 竞赛 / 顶会论文 / 独立工具），并用严格的**防膨胀裁剪表**守住单机低开销与交付节奏。

---

## 一、一页极简心智模型（去冗余总览）

> **一句话讲清 AyinOS**：
> 宿主机上只常驻 **一个极瘦的纯 Go 主核进程 `ayinosd`（目标 `≤ 80 MiB`、硬上限 `< 150 MiB` RSS，零新增 Node/Python/DB 常驻服务）**——日常轻交互交给常驻参谋（Envoy），重工作一键直操/双向接管；由物理独立的 **Ring-0 网络底座（`AyinLink`）**、**带外医生（`AyinForge`）** 和 **本地优先二维隐私记忆仓（`AyinStrata`）** 托底，永不漏隐私、永不自我写砖、永不复活已删记忆。

### 1.1 运行时只剩 4 块实体积木（告别概念膨胀）

```mermaid
flowchart TB
    YOU["系统主人 Ayin<br/>轻交互：飞书 / 4 个常驻参谋 (Envoy)<br/>重工作：Web 驾驶舱 (:8780) · IDE 侧边栏 · CLI (ayinos)<br/>（一键 Attach / Adopt / Handoff，双向零割裂）"]

    subgraph KERNEL["实体 1 · ayinosd（唯一常驻纯 Go 二进制 · CGO_ENABLED=0 · <150 MiB RSS）"]
        AXIS["AyinAxis · 大脑与调度核<br/>五级对象树 · 权威 IAM (SpaceACL)<br/>共享黑板 · 编排策略 · 因果交接"]
        VESSEL["AyinVessel · 手脚与防火墙<br/>Sentinel 出境墙 · MCP Gateway<br/>S0/S1 bwrap 无网沙箱 · 执行适配器"]
        STRATA["AyinStrata · 十年记忆仓<br/>热层 SQLite WAL + FTS5 + CAS<br/>二维隐私 (EgressClass ⊥ SpaceACL)"]
        LENS["AyinLens · 黑匣子与评测<br/>全链路 Trace · 费用 · SLO 门禁<br/>去偏安全 Bandit 自进化信号"]
        COCKPIT["AyinCockpit · 嵌入式驾驶舱<br/>//go:embed Thin SPA (:8780)<br/>独立预览源 (:8781) 防 XSS/CSWSH"]
    end

    REG["实体 2 · registry/（单一声明式资产库）<br/>参谋 · 技能 · 设备图谱<br/>providers/egress-policy.yaml（LOCKED Ring-0）"]
    LINK["实体 3 · AyinLink（Ring-0 独立网络底座）<br/>全机智能代理 · EasyTier · R10 续传 · 40s 回滚<br/>（零向上依赖；ayinosd 挂掉网络依然在线）"]
    FORGE["实体 4 · AyinForge（带外医生 + Ops Surface）<br/>独立进程 + forge.db · 自动化施工与回滚<br/>Ring-0 审批直连校验（绝不经 ayinosd 代理）"]

    YOU <-->|"飞书 · Web :8780 · 预览 :8781 · IDE"| COCKPIT
    COCKPIT <--> AXIS
    AXIS <--> VESSEL
    AXIS <--> STRATA
    VESSEL --> LENS
    LENS -.->|"SLO / Bandit 反馈"| AXIS
    KERNEL <--> REG
    VESSEL --> LINK
    KERNEL -.->|"代码演进与带外故障投递"| FORGE
    YOU -.->|"Ring-0 直连人工审批"| FORGE
```

*(远端 Windows 浏览器/桌面手脚 `AyinNode` 归入 `v0.3+` 演进位，过渡期复用现役 `Hermesrelay`，不污染 `v0.2` 复杂度。)*

### 1.2 六篇 RFC 压缩为六句大白话

| RFC | 负责哪一块 | 一条不可妥协的铁律 |
|---|---|---|
| **[RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md)**（`AyinAxis`） | 管任务树（`Matter→Run→Step→Action`）、预算与权威权限表（`SpaceACL`）。 | **人类永远拥有最高裁决权**：下层直操/接管（`attach`/`adopt`）实时以最高优先级写入黑板；测试/演示必须跑在物理隔离的 `--data-dir` 实例。 |
| **[RFC-0002](../rfc/RFC-0002-multi-orchestration-and-self-evolution.md)**（`AyinAxis` + `AyinLens`） | 管可插拔编排策略（`v0.2` 硬交付 `single_agent` + `supervisor_dag`）与受控自进化。 | **严禁静默改坏内核**：Ring-2/1 演进必须过契约与 SLO 门禁；`egress-policy.yaml` 归属 Ring-0 仅人工审批。 |
| **[RFC-0003](../rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)**（`AyinVessel`） | 管五档沙箱（`S0–S3 + S2-VM`）、`Sentinel` 出境墙与 `MCP Gateway`。 | **沙箱零信任**：`S1` 强制 `bwrap --unshare-net` + UDS 物理隔离宿主机回环端口；权限由服务端签入 `ScopedToken`；外部生产密钥绝不进 LLM 沙箱。 |
| **[RFC-0004](../rfc/RFC-0004-ayinlink-ring0-and-cross-node.md)**（`AyinLink`） | 管跨节点智能代理（国内直连/海外智能/SG 严格池/校网 aTrust）、EasyTier 与 R10 续传。 | **零向上依赖**：任何上层组件不得反向绑死 `AyinLink`；Windows 推行顺序锁死 **`ayin-win2` 先行 → `ayin-win1`**（原生 Mihomo 服务 + 可选只读托盘）。 |
| **[RFC-0005](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)**（`AyinCockpit`） | 管嵌入式 Web 驾驶舱（4 视图）、飞书 CardKit 2.0 与 IDE 侧边栏。 | **零重后端、零同源 XSS**：React 19 Thin SPA 通过 `//go:embed` 零内存开销内嵌；AI 预览独立跑在 `:8781`（零 API/Cookie）；Ring-0 审批直连 `AyinForge`。 |
| **[RFC-0006](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)**（`AyinStrata`） | 管十年个人/项目/科研记忆仓、MemOS 洗涤迁徙与 GB 级临时 ETL 暂存区。 | **二维正交隐私（[ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md)）**：数据去哪（`EgressClass`）与谁能看哪个仓（`SpaceACL`）彻底解耦；读取零幽灵、删除防复活（`MRR → 0%`）。 |

### 1.3 Phase 1.5 已拍板锁定决策（不再反复争论）

1. **`ADR-0008` Tier-0 拆分**：默认个人私密数据走 **`T0_TRUSTED_API`**（本机 GPU + 经显式认证的合规官方直连 **DeepSeek Official** / **阿里云百炼 Official**，硬禁中转站与 `memos.memtensor.cn`）；极敏数据打标 **`T0_LOCAL_ONLY`**（严格本机回环/GPU，零出网）；`registry/providers/egress-policy.yaml` **锁死 Ring-0**。
2. **驾驶舱 `#1` 嵌入式 Thin SPA**：`apps/cockpit/`（React 19 + Vite + `shadcn/ui` + `@assistant-ui/react` + `@xyflow/react` + `@xterm/xterm`）编译进 `packages/web/`（`//go:embed`，`:8780` 主控 + `:8781` 独立预览源）。`ayin-paseo` 保持原样做 Phase-1 临时伴随工具，待 `v0.3+` 达标后退役（回收 `~299 MiB` RAM）。
3. **`/srv/vol1`（885.4 GiB）存储拓扑（当前仅落文档，等 `U06` 签字再格式化）**：确认与 `/` 同属物理 NVMe 故障域 **`nvme0n1-ayin-server`**（只解容量，不充当异盘副本）；规划 `/srv/vol1/eval/`（`100 GiB`，Restic 排除）专供 rootless Podman/评测集，保护 `/` 余量。
4. **`AyinLink` Windows 顺序**：`ayin-win2` 先行验证，再落 `ayin-win1`（原生 Mihomo 服务 + 可选只读托盘）；待试点稳定后按 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) 四阶段 SOP 通过 `git subtree` 归并至 `ring0/ayin-link/`。
5. **全仓统一纯 Go SQLite 驱动**：Sprint 1 统一替换 CGO `mattn/go-sqlite3` 为纯 Go **`modernc.org/sqlite`**（`CGO_ENABLED=0` 静态单二进制、内置 FTS5、无双引擎重复链接）。
6. **外部 Agent 历史记忆懒采集（Lazy Ingestion）**：散落在 Codex / Claude Code / Hermes / Cursor 的历史对话**绝不在 `v0.2` 上线前硬迁移**，上线后以零常驻进程 Skill + 按需 MCP 采集补齐（`authority_rank = 40`）。

---

## 二、四大前沿创新支柱（严格区分“前沿创新”与“工程底座”）

为同时支撑顶会论文原创性红线（绝不把工程胶水包装成算法创新）、4C 2027 国赛硬核壁垒与开源产品竞争力，系统严格划清 **4 项 2026 前沿创新** 与 **工程底座**：

| 分类 | 核心创新点 | 对应内核可插拔接口 | 产出出口（产品 / 论文 / 竞赛） |
|---|---|---|---|
| **创新支柱 1** | **延迟隐式人类覆盖去偏的安全闭环 RSI（Two-Timescale Debiased Safe Bandit）**：用日常自然产生的稀疏延迟人类返工信号（`human_override`/`adopt`/`rollback`）在线校准易被刷分的高频代理指标，配合不可篡改 `EvolutionContract` 与跨轮次证伪门禁防“瞬态故障固化”。 | `packages/axis` 定义 `RouterPolicy` / `SLOEvaluator`；`packages/lens` 落盘未坍缩原始信号元组 | `AyinLens` + `AyinEval` · **左翼论文候选 B**（COLM/NeurIPS/ICSE）· 4C 进化日报与一键回滚 |
| **创新支柱 2** | **因果最小充分交接切片与无损双向 `Human ↔ Envoy` 接管**：将 `Run→Step→Tool/Worktree` 建模为执行因果 DAG，基于信息瓶颈分离「已验证因果证据」与「认知毒药（错误假设/死循环 CoT）」，配合非幂等 `unknown` 副作用对账与污点安全热切换。 | `packages/axis` 定义 `ContextPackAssembler` / `HandoffPackBuilder`；`lens.db` 保留 `metadata_json` | `AyinAxis` · **左翼论文候选 A**（COLM/NeurIPS，直测 SWE-bench Verified / τ-bench）· 4C 现场演示 #2 |
| **创新支柱 3** | **零 JVM 双时态本地优先记忆湖（`EgressClass ⊥ SpaceACL` + 防复活单调撤销水位线）**：在 `<100 MiB` 热核（含 int8 Qdrant `<450 MiB`）内实现双时态知识图谱 + Go CSR 2-hop PPR + 服务端绑定二维权限格 + 跨故障域哈希链撤销水位（`MRR → 0%`），根治 MemOS 级腐化与误删复活。 | `packages/axis` 定义 `MemoryBackend`；`packages/strata` 独立实现，支持与 Mem0/Zep/Letta 同核对照 | `AyinStrata` · Systems/Datasets 论文（EuroSys/NeurIPS D&B）· 4C 现场演示 #4 |
| **创新支柱 4** | **OS 原生五档能力沙箱（`S0–S3 + S2-VM`）+ 零回环 UDS 代理 + 三源密码学信任切分**：`bwrap --unshare-net` 让宿主机 `127.0.0.1` 管理端口物理不可达；外部生产密钥零入沙箱；`:8780` 驾驶舱 / `:8781` 预览源 / 独立直连 `AyinForge` 三源隔离彻底堵死同源 XSS、CSWSH 与控制面自审批。 | `packages/vessel`（`Sentinel` + `MCP Gateway` 生产禁用态 `Middleware` 钩子） | `AyinVessel` + `AyinCockpit` · Security 论文（USENIX Sec/CCS/S&P）· 4C 现场演示 #3 |
| **工程底座** *(非算法创新)* | 单二进制纯 Go `ayinosd`、`modernc.org/sqlite`、`//go:embed` Thin SPA、飞书 CardKit 2.0、`DomainClock` 依赖注入、`AyinLink` 配置渲染与 Restic、`git subtree` 导出脚本、懒加载外部记忆采集器。 | 保证生产稳态、低内存与开发体验，**不作为 AI/ML 论文创新点包装**。 | 日常生产高可用 + 1-click 复现基石 |

### 2.1 十年多模态数据底座：Zero-JVM 现代湖仓演进阶梯（`Scale Tier 0 → 3`）

为支撑 10 年个人生命流、AI 眼镜音视频与海量 Agent 轨迹而不引入重型 Hadoop/常驻 Spark 拖垮 45 GiB 宿主机，`AyinStrata` 在 `v0.2` 严格维持 **0 新增常驻大数据守护进程**，同时以 **Zero-JVM 开放湖仓（Iceberg / Parquet + Lance）** 保证零整仓重导的平滑扩容（详见 [RFC-0006 §2.3](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)）：

| 档位 | 量级与阶段 | 核心架构栈 | 隐私擦除与常驻成本 |
|---|---|---|---|
| **`Tier 0`** (`v0.2`) | `< 50M` 行 / `< 100 GiB` | `strata-{user,system}.db`（SQLite WAL + FTS5）+ CAS；Day-1 冻结 `UUIDv7`、`(space_id, ingest_date)`、`SegmentArchiver`/`MemoryBackend` 端口 | **`0` 额外大数据进程**；`revocations` 即时阻读（`MRR=0%`） |
| **`Tier 1`** (`v0.3`) | `50M–1B` 行 / `100 GiB–2 TB` | `/srv/vol1/strata/lake` 开放 **Apache Iceberg / Parquet (Zstd) + Lance**；按需 **DuckDB / DataFusion / Polars** SIMD 压缩与 Z-order 裁剪 | **`0 MiB` 空闲常驻**；P4 后台 Iceberg/Parquet 分区重写物理擦除已删行 |
| **`Tier 2`**（眼镜/穿戴） | `1B–10B+` 行 / `2–50 TB` | S3 兼容对象存储（NAS / **RustFS** / MinIO / 加密云冷层）+ **NATS JetStream**/Redpanda 轻量流控 + **LanceDB** / 盘量化 Qdrant | 零 JVM 异步 ASR/关键帧背压，上层 MCP 契约不变 |
| **`Tier 3`**（集群科研） | `10B+` 行 | 存算分离直挂同一开放湖至 **Ray Data / Daft / Spark / Trino** | 校内 GPU 集群实验与全历史重索引**零格式转换** |

---

## 三、组件产品化矩阵（8 大可独立导出模块与反哺飞轮）

通过 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) 定义的 `go.work` + 反转分层 DAG + `ops/release/products.yaml`（`git subtree split` / `pull`），内部统一开发、对外一键导出干净独立仓（统一 Go 导出前缀 **`github.com/ayin-os/ayin-*`**，内部 `go.work` 零脏 `replace` 折腾），所有外部开源 PR、论文算法与竞赛打磨原路反哺 AyinOS 主核。

### 3.1 八大规范可独立产品模块（+ 延后 `AyinNode`）

| # | 产品名 | Monorepo 路径（DAG 层级） | 独立产品形态 | 一句话独立价值主张 | 目标受众与出口 | 如何反哺 AyinOS 主核 |
|---|---|---|---|---|---|---|
| **1** | **`AyinLink`** | `ring0/ayin-link/` *(Tier 0 · 0 依赖)* | 独立多节点智能网络 CLI + Mihomo/EasyTier 服务 + 可选托盘 | 「带 40 秒自动回滚与抗 1180 MTU 断点续传的个人多机主权网络底座。」 | 自托管玩家、跨校网/多端开发者（**开源工具/独立产品**） | 经受多端验证的代理模板、Windows 托盘与 R10 修复经 `git subtree pull` 直接加固 Ring-0。 |
| **2** | **`AyinAxis`** | `packages/axis/` *(Tier 1 · 零内部依赖 Go 叶包)* | 独立 Go Agent 微内核库（`github.com/ayin-os/ayin-axis`） | 「带层级空间 IAM（`SpaceACL`）、共享黑板与无损人机双向接管的事务型多 Agent 状态机。」 | Go AI 框架作者、企业 Agent 团队、**AI/Systems/HCI 论文** | 论文验证的因果交接切片（`HandoffPackBuilder`）与状态机并发修复直插 `ayinosd` 大脑。 |
| **3** | **`AyinStrata`** | `packages/strata/` *(Tier 1 · 零内部依赖 Go 叶包)* | 独立本地优先记忆引擎（Go 库 + MCP Server + MemOS 洗涤器） | 「零 JVM（`<100 MiB`）双时态本地记忆湖，原生二维隐私格与零复活遗忘。」 | 本地隐私优先 AI 应用、科研人员、MemOS/RAG 迁移者（**开源产品 / D&B 论文**） | 公共评测集（`CRR/MRR/WPR`）调优、新存储后端与多模态索引直接升级十年个人记忆。 |
| **4** | **`AyinLens`** | `packages/lens/` *(Tier 1 · 零内部依赖 Go 叶包)* | 独立 Agent 黑匣子遥测与安全 Bandit 路由库（Go 库 + DuckDB 分析模板） | 「防代理指标刷分与瞬态故障固化的 Agent 飞行记录仪与去偏安全进化核。」 | AI/ML 研究者、MLOps 工程师（**左翼论文候选 B**） | 数学验证的 `RouterPolicy` / `SLOEvaluator` 无缝替换 `v0.2` 启发式规则。 |
| **5** | **`AyinVessel`** | `packages/vessel/` *(Tier 2 · 依赖 `axis`/`strata`/`lens`)* | 独立 Agent 零信任运行时与出境防火墙（Go 库/网关） | 「OS 原生 `bwrap --unshare-net` 沙箱与 LLM 出境防火墙，拦截提示词注入后的提权与窃密。」 | 注重安全的研发团队、**Security 顶会论文**（AgentDojo/InjecAgent） | 社区红队绕过用例、新 CLI/A2A 适配器与安全策略直接加固日常 `S1` 沙箱。 |
| **6** | **`AyinCockpit`** | `apps/cockpit/` + `packages/web/` *(Tier 3 · pnpm + `//go:embed`)* | 可内嵌无头 Agent 驾驶舱 SPA + IDE 侧边栏 MCP App（`Forge Board`） | 「零额外服务端内存的 React 19 驾驶舱（多参谋对话 + 实时 DAG + PTY 接管 + 独立源多版预览 + 密码学审批）。」 | 厌倦重型 Python/Node 聊天壳的 Go/Rust Agent 开发者；**4C 2027 旗舰展示面** | 4C 评委级交互打磨、移动端适配与 Trace/溯源抽屉直接内置于日常 `ayinosd`。 |
| **7** | **`AyinForge`** | `ops/ayin-forge/` *(Tier 0 · 0 `packages/*` 依赖，Python)* | 独立带外自进化施工厂 + 确定性无 LLM `Ops Surface` | 「物理独立的自动化维修医生，在独立 Worktree 改代码、跑门禁、带独立 Ring-0 人工闸门发布与回滚。」 | 生产环境自治运维/SRE 团队（**开源运维安全套件**） | 更稳健的带外自愈剧本与周期复盘模板，把宿主机人工维护降至趋近于零。 |
| **8** | **`AyinEval`** | `adapters/eval/` *(Tier 2 · 驱动独立 `--data-dir` + `lens`)* | 独立真核基准评测驱动 + Cassette/Chaos 工具 + 一键 Docker 演示包 | 「借助虚拟时钟（`DomainClock`）与录制回放，1 分钟内在真实 Agent 内核上复现 SWE-bench/τ-bench/AgentDojo。」 | 顶会审稿人（一键复现）、**4C 2027 评委**（一键离线 Docker 演示） | 论文与竞赛期间暴露的每一条回归用例都会沉淀为永久 CI 守门测试。 |
| *(延后)* | *`AyinNode`* | `apps/ayin-node/` *(`v0.3+` · 接替 `Hermesrelay`)* | 跨平台远端登录态浏览器与桌面 CUA 手脚 | 「带租约与失败重试的 Windows/macOS 远端 GUI 手脚。」 | 多机协同用户（**明确延后至 `v0.3+`**） | 待 `v0.2` 稳态后再解锁跨机浏览器/桌面接力。 |

### 3.2 反转分层依赖 DAG（三叶零依赖，确保真正可抽离）

核心接口（`HarnessAdapter`、`MemoryBackend`、`RouterPolicy`、`SLOEvaluator`、`DomainClock`、`HandoffPackBuilder`）定义在 `packages/axis`，使 `axis`、`strata`、`lens` 成为 **3 个零内部兄弟依赖的纯 Go 叶包**，由 `ops/scripts/check_repo.py` 在 CI 强制校验：

```mermaid
flowchart BT
    subgraph T0["Tier 0 · Ring-0 与带外安全边界（0 内部导入）"]
        LINK["ring0/ayin-link (AyinLink)"]
        SURF["ops/surface (无 LLM 宿主机操作面)"]
        FORGE["ops/ayin-forge (AyinForge)"]
    end

    subgraph T1["Tier 1 · 三个零兄弟依赖纯 Go 叶包（可直接独立 go get）"]
        AXIS["packages/axis (AyinAxis)<br/>状态机 · 权威 IAM · 黑板 · 核心接口"]
        STRATA["packages/strata (AyinStrata)<br/>记忆湖 · 二维隐私校验 · 撤销水位"]
        LENS["packages/lens (AyinLens)<br/>黑匣子 Trace · SLO · Bandit 原始信号"]
    end

    subgraph T2["Tier 2 · 执行运行时与外部驱动"]
        VESSEL["packages/vessel (AyinVessel)<br/>Sentinel · MCP Gateway · S0-S2VM · 适配器"]
        FEISHU["adapters/feishu<br/>飞书 CardKit 2.0"]
        EVAL["adapters/eval (AyinEval)<br/>公共基准 · Cassette/Chaos · --demo-mode"]
    end

    subgraph T3["Tier 3 · 装配二进制与嵌入式前端"]
        COCKPIT["apps/cockpit (AyinCockpit)<br/>Web Thin SPA + IDE Forge Board"]
        WEB["packages/web<br/>:8780 API + :8781 预览源 + //go:embed"]
        CMD["cmd/ayinosd & cmd/ayinos"]
    end

    VESSEL --> AXIS
    VESSEL --> STRATA
    VESSEL --> LENS
    VESSEL -.->|"CLI / UDS 契约"| LINK
    VESSEL -.->|"白名单 CLI"| SURF
    FEISHU --> AXIS
    EVAL --> LENS
    EVAL -.->|"拉起独立 --data-dir 实例"| CMD
    WEB --> AXIS
    WEB --> VESSEL
    WEB --> STRATA
    WEB --> LENS
    WEB --> FEISHU
    COCKPIT -->|"静态产物 -> //go:embed"| WEB
    COCKPIT -.->|"Forge Board 直连 Ring-0 RPC"| FORGE
    CMD --> WEB
```

### 3.3 「一核四出口」正向飞轮

1. **日常生产（`ayin-server` + 飞书 + IDE）** → 沉淀真实任务流、延迟返工信号与安全摩擦数据；
2. **4C 2027 国赛（`v0.2.x`，`2027.03–07`）** → 以「面向科研与开发者的本地数据主权可信自主 Agent OS」定位（绝非极客玩具），输出 **一键离线 Docker `--demo-mode`**（4 个 10 分钟现场演示：跨节点协同、任务中途一键无损热切换、沙箱/出境/带外闸门实时拦截提示词注入、人类钉选纠错与全链路溯源）；
3. **顶会 AI/ML 论文（`2027.03–05`：COLM / ARR / NeurIPS）** → 2 天查重后**只选 1 条空白**（因果最小充分交接切片 **或** 延迟返工去偏安全 Bandit），通过 `AyinEval` 在真实内核上跑通公开基准曲线与 arXiv 预印本，直接为 4C 国赛（`2027.06–07`）提供降维打击的量化证据；
4. **独立开源产品发布（`v0.3+`）** → 经 `export_product.py` 一键发布干净独立仓，外部社区反馈回流主核。

---

## 四、四阶段清晰路线图与防膨胀裁剪表

### 4.1 四个规范里程碑（全团队 100% 统一口径）

| 里程碑 | 目标窗口 | 必交核心内容（Must-Haves） | 清晰验收判据（Done） |
|---|---|---|---|
| **`v0.2` · 核心 MVP** | **`2026.12 → 2027.02`** | • 单二进制纯 Go `ayinosd`（`CGO_ENABLED=0`、`modernc.org/sqlite`、`≤80 MiB` 目标 / `<150 MiB` 上限）<br>• **`AyinAxis`**：五级对象树、权威 IAM（`spaces`/`space_edges` 向下继承/`space_grants`）、黑板（含 `space_id`+`egress_class`、可空 `producer_run_id`）、`DomainClock` vs `RuntimeMonotonicClock`、**2 种硬交付编排策略（`single_agent` + `supervisor_dag`）**、4 常驻个人参谋与双向 `attach/adopt/handoff`、独立 `--data-dir`<br>• **`AyinVessel`**：`S0/S1`（`bwrap --unshare-net` + UDS）、`Sentinel` 强制 Ring-0 `egress-policy.yaml`（[ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md)）、`MCP Gateway` 服务端签入 `ScopedToken`、无 LLM `external_prod_write` 代理、生产禁用态 Middleware 钩子<br>• **`AyinStrata`（热层）**：`strata-user.db` + `strata-system.db`、`chunks ≤ 8,000`、FTS5、CAS、`revocations` 零幽灵读过滤、分层 `core-blocks/`、`MemoryBackend` 接口<br>• **`AyinCockpit`**：嵌入式 Thin SPA（`//go:embed`，`:8780` 四视图 + `:8781` 独立预览源 + CSWSH 防御）、飞书 CardKit 2.0（规范会话键 `thread_id \|\| root_message_id \|\| message_id`）、直连 `AyinForge` 的 Ring-0 审批闸门<br>• **`AyinLens` & Ring-2 试点**：解耦原始 `proxy_signals`/`rework` 落盘、`RouterPolicy`/`SLOEvaluator` 接口、每日进化日报<br>• **`AyinLink`**：`ayin-win2` 先行完成 → `ayin-win1` 原生 Mihomo 服务 + 可选只读托盘 | 成为 `ayin-server` 日常主力；所有 P0 安全项过 CI；零新增常驻 Node/Python 进程；`go test -race` 无需 `pnpm` 全绿。 |
| **`v0.2.x` · 4C 展示与评测就绪** | **`2027.02 → 2027.03`** *(论文冲刺至 `2027.05`)* | • **一键单容器 Docker `--demo-mode`**：零私人数据/飞书/EasyTier 依赖、硬拒绝 prod `--data-dir`/`secrets/`、仅绑 `127.0.0.1`，内置 4 幕 4C 现场演示剧本<br>• **驾驶舱只读抽屉**：在视图 1/4 内嵌 `GET /api/v1/runs/{id}/trace` 与 `GET /api/v1/strata/provenance/{id}`（不增第 5 视图）<br>• **`AyinEval`**：`adapters/eval/` 拉起临时 `--data-dir` + `/srv/vol1/eval/` rootless Podman（零 `docker.sock`）+ 外部 DuckDB 导出 Parquet<br>• **左翼单篇论文冲刺**：专注 1 个算法空白完成 Gate 1→3 公开基准显著性实验 | `2027.04` 校赛前完成 4C 演示彩排；`2027.04–05` 产出顶会投稿曲线并反哺 `2027.06–07` 国赛。 |
| **`v0.25 / S1` · 记忆深化、MemOS 切流与懒采集** | **`2027.04 → 2027.05`** *(获 `U06` 签字后)* | • **`/srv/vol1` 扩容挂载**：获 `U06` 明确批准后格式化 `ext4`（绑定与 `/` 相同的 `nvme0n1-ayin-server` 故障域）<br>• **Pre-S0 MemOS 6 阶段洗涤**：无损取证归档 → 7 桶守恒（`67,219`）→ 重号/巨型节点拆解 → **Stage 4a 无 LLM 密钥/`#local-only` 前置清洗严格先于 LLM** → `+6,616` 幽灵对账 → 写入 `16,290` 撤销水位<br>• **深层记忆引擎**：Qdrant `strata_hot_v2`（`int8` 本地 RTX 5060 Ti 嵌入）、SQLite 双时态 KG（`entities`/`facts` + Go CSR PPR）+ `episodes` + 夜间巩固<br>• **上线后外部 Agent 懒采集（Lazy Harvesting）**：声明式 Harvester Skills + 按需 MCP `strata.ingest` 渐进回采 Codex/Claude/Hermes/Cursor 历史记录（**`authority_rank = 40`**）<br>• **S1/S2 盲评**：14 天单向影子并跑 → 50 题私有黄金集盲评（`CRR`/`MRR`/`WPR`） | 50 题盲评考赢现役 MemOS、`MRR = 0%`、Qdrant 内存 `<450 MiB`；外部历史记忆按需清洁入湖。 |
| **`v0.3+` · 十年冷湖、多节点与开源生态** | **`2027.06+`** | • **冷湖（`D→A`）**：Parquet 不可变段 + Manifest + 按需 DuckDB<br>• **微信 38 万条媒体回填**：按优先级经 `AyinLink` R10 渐进拉至 `/srv/vol1/strata/cas`（与 `win1-disk-e` 互证 `independent_replica_verified`）<br>• **重型隔离与纳新**：`Tier S2` Rootless 容器、`S2-VM` KVM 微虚拟机（网安样本/动态逆向）、ARTEX/A2A 纳新<br>• **多方与多端**：外派 `external_group` 参谋、`AyinNode`（接替 `Hermesrelay`）、其余 3 种扩展策略（`envoy_group`/`event_actor`/`reflection_debate`）<br>• **退役与对外发布**：MemOS S3 退役（回收 `~10.46 GiB`）、`ayin-paseo` 退役（回收 `~299 MiB`）、`AyinLink` 按 SOP `git subtree` 归并、自动化独立开源仓发布 | 宿主机回收 `>10.7 GiB` 内存；冷湖与 38 万媒体跨故障域闭环；核心模块开源反哺生态运转。 |

### 4.2 明确「`v0.2` 严禁构建」防膨胀裁剪表（Cutlist）

凡以下条目试图挤入 `v0.2`（`2026.12–2027.02`），一律驳回并按表延后或永久淘汰：

| 诱人但致膨胀的项目 | 处置结论 | 裁剪理由 | 归属里程碑 |
|---|---|---|---|
| **上线前集中迁徙 Codex / Claude / Hermes / Cursor 散落历史记忆** | **明确延后** | 阻塞主核上线且制造一次性脏脚本；改为上线后零常驻懒采集（§4.3）。 | **`v0.25 / S1` → `v0.3+`** |
| **双时态 KG（Go CSR PPR）、`episodes`、Qdrant `strata_hot_v2`、夜间巩固** | **明确延后** | `v0.2` 热层 SQLite WAL + FTS5 + CAS + `core-blocks` + `revocations` 已足以 `<100 MiB` 稳跑。 | **`v0.25 / S1`** |
| **MemOS Pre-S0 洗涤与容器退役** | **明确延后** | 现役 MemOS 保持只读不动，待 `v0.2` 稳态与 `U06` 获批后再启切流。 | **`v0.25 / S1`（S3 归 `v0.3+`）** |
| **微信 38 万条媒体全量回填 & Parquet/DuckDB 冷湖** | **明确延后** | `/` 仅剩 `62 GiB` 有效余量，必须等 `/srv/vol1` 落地后再渐进拉取。 | **`v0.3+`** |
| **除 `single_agent` / `supervisor_dag` 外的 3 种扩展编排策略** | **明确延后** | 2 种核心策略覆盖 `v0.2` 95% 真实需求，避免过早引入状态机测试膨胀。 | **`v0.2.x` / `v0.3+`** |
| **二开 `ayin-paseo` 或部署 LibreChat / Open WebUI / LobeChat** | **永久淘汰** | 违背零新增 Node/Python 服务铁律，额外吃掉 `300 MiB–2.5 GiB` RAM。 | **永不做**（`v0.3+` 退役 `ayin-paseo`） |
| **在 `ayinosd` Go 二进制内嵌 Parquet 写入依赖** | **永久淘汰** | 徒增主核体积；外部 DuckDB 一条命令直读 `lens.db` SQLite WAL 即可导出 Parquet。 | **永不做** |
| **Tier `S2` ARTEX 自动纳新、`S2-VM` 微虚拟机、`external_group` 参谋、`AyinNode`** | **明确延后** | `S0/S1` + 4 个人参谋 + 现役 `Hermesrelay` 足以支撑 `v0.2` 与 4C 2027。 | **`v0.3+`** |
| **当下强行 `mv /home/ayin/Current_Works/AyinLink`** | **明确延后** | 严格遵守 `/srv/ops` SOP；先原地跑完 `win2→win1` 试点，再经四阶段 `git subtree` 归并。 | **`v0.3+`** |
| **2027 春季同时冲击 ≥2 篇 AI/ML 顶会论文** | **明确否决** | 精力分散必导致论文与 4C 双双翻车；2027 春季严格锁定 **1 个算法空白**。 | **`v0.2.x` 冲 1 篇，其余 `v0.3+`** |

### 4.3 上线后外部 Agent 历史记忆懒采集设计（Lazy Ingestion）

面对散落在 Codex、Claude Code、Hermes、Cursor、Antigravity 等外部工具中的历史记忆，不设独立常驻监听进程，统一采用 **零常驻声明式 Harvester Skill** 模式（`v0.25+ / v0.3+`）：

1. **双触发零打扰**：
   - **按需即拉（On-Demand）**：当你询问参谋「上个月在 Claude Code 里定的方案是什么」时，参谋即时调用对应 `registry/skills/harvest-<agent>/SKILL.md` 按时间窗/关键词抽取入湖；
   - **低优空闲清扫（P4 Idle Sweep）**：可选通过 `axis` 定时调度在宿主机低负载夜间窗口增量扫描单个历史目录（遇高内存/满盘/前台重任务自动暂停），依赖 `(source_instance, source_key, source_version)` 幂等续传。
2. **统一洁净门禁与低权威等级**：所有懒采集条目必须先过 `RFC-0006` Stage 4a **无 LLM 密钥/PII 与 `#local-only` 预检**、强制 `≤ 8,000` 字符切片、默认 fail-closed 打标 `(owner:personal, T0_TRUSTED_API)`，并锁定 **`authority_rank = 40`**——严格低于 AyinOS 核验写入（`50`）与人类显式纠错（`100`），确保外部旧猜测永不覆写你的最新拍板。
3. **零内核改造**：`v0.2` 的 `AyinStrata` 已开放 `strata.ingest` MCP 工具与 `Envelope v2.0` 契约，上线后接入新外部 Agent 来源只需新增一个声明式 Skill。

---

## 五、防膨胀守护指标（产品级红线）

| 守护维度 | 硬性指标 | 验收方式 |
|---|---|---|
| **心智简洁度** | 全系统 1 页说清：4 实体积木、4 视图驾驶舱、零平行术语 | 严禁新增第 5 驾驶舱主视图；全仓命名以 [canonical-glossary-and-map.md](canonical-glossary-and-map.md) 为唯一准绳 |
| **宿主机资源** | `ayinosd` 空载 RSS **`≤ 80 MiB` 目标 / `< 150 MiB` 上限**；**0** 新增常驻 Node/Python/DB 服务 | `lens` 指标监测 + CI 内存门禁；`/` 磁盘严守 `< 83%` |
| **隐私与安全** | `T0_LOCAL_ONLY` 零出网；`T0_TRUSTED_API` 零进中转站；已删记忆复活率 **`MRR = 0%`** | Ring-0 `egress-policy.yaml` 单测 + `bwrap --unshare-net` 与 `:8781` 预览源安全套件 |
| **产品可抽离度** | `axis` / `strata` / `lens` 零内部兄弟导入；8 大模块过 `check_repo.py` 与 `GOWORK=off` 洁净编译 | CI 自动 DAG 检查 + `go test -race ./...`（无 `pnpm` 依赖） |
| **2027H1 外部杠杆** | `2027.03` 交付 **1** 套 4C 一键离线 Docker 演示；`2027.04–05` 交付 **1** 篇同核可复现顶会投稿 | 单容器冒烟测试 + `AyinEval` 多种子复现脚本 |
