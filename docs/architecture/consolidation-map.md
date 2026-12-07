# 现役资产收敛矩阵（Brownfield Consolidation Map）

> **核心原则**：AyinOS 在 `ayin-server`（45 GiB RAM / 16 GB VRAM）上采用**绞杀榕收敛路线**——绝不在现有 53 个用户服务与 19 个容器上直接堆砌“第五套控制面”。任何新层落地前，必须明确其对现役资产的处置归属。
> **状态说明**：标注 `[待拍板]` 的行与 [docs/project/status.md](../project/status.md) 中的 `OD-01 ~ OD-04` 联动，未经用户确认不得实施迁移或停服。

---

## 1. 现役资产与 AyinOS 映射表

| 现役资产 / 服务 | 当前所在位置 | 在 AyinOS 中的目标定位 | 建议处置策略 | 关联决策 |
|---|---|---|---|---|
| **AyinLink**（EasyTier + Mihomo + SSH + R10） | `/home/ayin/Current_Works/AyinLink` | **Ring-0 网络与出口底座** | **保留独立分仓**；P2 补齐 `ayinlink inspect --json` 与命名出口策略池，砍掉独立 Web UI 改暴露 CLI 原语给 Ops Surface | `ADR-0001` 已定 |
| **aTrust + cloudflared + Authelia + FRP** | `/srv/apps/` & systemd | **Ring-0 专网与带外逃生入口** | **保持原位不动**，作为 AyinLink 共存与带外救援边界 | `ADR-0001` 已定 |
| **Hermesrelay（Ayin-Relay）** | `/home/ayin/Current_Works/Hermesrelay` | **Leaf GUI / 桌面与手机桥接提供方** | **收缩边界保留**：常规命令与文件传输逐步让位给 AyinLink 原生 SSH / R10；Relay 专注 Windows 桌面 GUI 交互与手机端能力桥 | 随 AyinLink P2 推进 |
| **ayin-paseo** | `/srv/apps/ayin-paseo` | **可复用组件来源 / 后端执行引擎候选** | **不作顶层外壳**（`ADR-0003`）：纳入 **Audit-1** 评估其多 Harness 会话、worktree 与移动端协议的复用价值，决定拆组件复用还是降级为后端适配引擎 | `ADR-0003` 已定方向；细项待 **Audit-1** |
| **hermes-gateway（多 Profile）+ Web UI / Dashboard** | `~/.hermes` & user systemd | **重点解耦与拆解对象** | **先解耦再独立裁决**（`ADR-0003`）：纳入 **Audit-1** 彻底剥离附着在其上的业务、通道、定时任务与 Profile，逐项决定保留适配 / 抽离重构 / 降级 / 退役 | `ADR-0003` 已定方向；细项待 **Audit-1** |
| **acp-bridge**（`3099`） | user systemd | **`ayin-vessel` ACP 协议适配样本** | **保留研究并泛化**：作为 ACP 一等公民适配模式的现成验证底座 | 与 `docs/specs/` 联动 |
| **ayin-control-core & ayin-autoloop** | `/home/ayin/Current_Works/coworking/ayin-control-core`、`/srv/apps/ayin-control`、`ayin-autoloop` | **自研不可变微内核原语的主要复用来源** | **抽取复用**（`ADR-0003`）：经 **Audit-1** 抽取 PG 状态机、预算预留锁、`awaiting_acceptance` 门禁与幂等账本，剥离其内自研通用编码执行器 | `ADR-0003` 已定方向；细项待 **Audit-1** |
| **wemux / dsh-web / cloudcli / ayin-portal** | `/srv/apps/` & `Current_Works/` | **历史多入口 / 并行协作面板** | 纳入 **Audit-1** 盘点真实使用频率与可复用片段，产出温和收编/退役清单 | `ADR-0003` / **Audit-1** |
| **ayin-wechat** | `/home/ayin/Current_Works/ayin-wechat`、`/srv/apps/ayin-wechat` | **Tier-0 私有数据源采集器（首批接入）** | **保留独立采集与不可变归档**；未来以 L1 薄适配器接入统一 `Ingestion Event Schema` 与 `ayin-chronos` 语义静默窗 | 遵循 `ADR-0002` |
| **ayin-magic** | `/home/ayin/Current_Works/ayin-magic`、`/srv/apps/ayin-magic` | **Tier-0 录音采集器与纠错原型** | **保留独立采集**；将其“不可变原件 + 版本绑定用户纠错 + 任务账本”升格为 `ayin-strata` 全源通用契约 | 遵循 `ADR-0002` |
| **MemOS（Neo4j + Qdrant + Redis + Dream）** | `/srv/apps/memos` & Docker | **`ayin-strata` 记忆演进（Option C 混合绞杀）** | **Audit-2 与前沿调研已完成**：先抽离不可变事件湖 + 多模态索引 + 纠错账本；在黄金评测集门禁下，于 **C1（可插拔前沿开源语义引擎）** 与 **C2（保留 Qdrant + 全自研双时态图）** 间择优切流 | **OD-02** → 拟立 `ADR-0005` |
| **Langfuse（ClickHouse + PG + MinIO + Redis）** | `/srv/apps/langfuse` | **历史未投产观测栈** | **已核销从未投产**；对比评估后拟退役回收 36.1 GB 空间，由轻量原生 OTel `ayin-lens` 溯源账本（+ 可选临时 Arize Phoenix）承接可解释与可溯源能力 | **OD-02** → 拟立 `ADR-0005` |
| **basalt（Qwen4-35B-A3B-NVFP4）+ Whisper STT** | `/home/ayin/opt/basalt-q4`、`dsh-stt-whisper` | **本地实验推理与按需 GPU 算力** | **已核销现状**：当前无长期服务依赖本地 LLM（`basalt` 为 12-07 上午临时实验品）；未来本地模型与多模态统一纳入按需 GPU 租约调度（`ADR-0004`） | `ADR-0004` 已定 |
| **/srv/ops + /srv/dsh-bridge + Restic/夸克备份** | `/srv/ops`、`/srv/dsh-bridge` | **带外可维护操作面（Ops Surface）雏形** | **直接演进升格**：复用 `dsh-bridge` 只读白名单机制、`inventory/` 事实库与 `AyinLink` 原子回滚范式，封装为统一 `ayin-ops` 原语 | Phase 1 优先落地 |

---

## 2. 资源减熵前置目标（待 OD-01 ~ OD-03 拍板后量化）

1. **首要红线**：消除 `ayin-server` 当前 **15 GiB Swap 打满** 状态，确保常态内存保留健康可用水位，降低死机/IO 卡死风险。
2. **明确增量预算**：Phase 1 新增的 AyinOS 核心控制层常驻内存预算应严格控制在低熵级别（目标以百兆计，而非再起一套 GB 级 JVM/ClickHouse 栈）。
3. **单一迁移铁律**：任何旧服务收缩或退役均按 `/srv/ops/filesystem-sop.md` 执行——先确认无依赖、落一致性备份与回退检查点、验证替代链路后再停旧。
