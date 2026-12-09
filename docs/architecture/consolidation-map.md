# 现役资产收敛矩阵（Brownfield Consolidation Map）

> **核心原则**：AyinOS 在 `ayin-server`（45 GiB RAM / 16 GB VRAM）上采用**绞杀榕收敛路线**——绝不在现有 53 个用户服务与 19 个容器上直接堆砌“第五套控制面”。任何新层落地前，必须明确其对现役资产的处置归属。
> **状态说明**：本表已完成 Phase 0.5（Audit-1 / 2 / 3）实证更新，并与 **`v0.1 / M1` 完整清册** [m1-consolidation-ledger.md](m1-consolidation-ledger.md)（18 项组件 + 16 组孤儿/副本漂移 + `~/.hermes/scripts/` 104 文件全分类 + 唯一权威写者表 + 48 GiB 控制盘硬预留）及 [docs/project/status.md](../project/status.md) 保持单一口径；未经用户明确授权不得对现役生产服务执行停启、迁移或删除。

---

## 1. 现役资产与 AyinOS 映射表

| 现役资产 / 服务 | 当前所在位置 | 在 AyinOS 中的目标定位 | 建议处置策略 | 关联决策 |
|---|---|---|---|---|
| **AyinLink**（EasyTier + Mihomo + SSH + R10） | `/home/ayin/Current_Works/AyinLink` | **Ring-0 网络与出口底座** | **保留独立分仓**；P2 补齐 `ayinlink inspect --json` 与命名出口策略池，砍掉独立 Web UI 改暴露 CLI 原语给 Ops Surface | `ADR-0001` 已定 |
| **aTrust + cloudflared + Authelia + FRP** | `/srv/apps/` & Docker/systemd | **Ring-0 专网、带外逃生与现役 Web SSO/硬件密钥底座** | **保持原位并复用**：现役 `authelia`（`ayin/authelia:4.39.28-touch3`，~23 MiB，健康运行，OIDC + WebAuthn 已验证）直接供 `ayin-gate` 复用做统一 Web SSO 与心流态解锁；带外仍保留不依赖 Docker/Authelia 的本地 `ssh-sk` 逃生口 | `ADR-0001` / `ADR-0007` 已定 |
| **Hermesrelay（Ayin-Relay）** | `/home/ayin/Current_Works/Hermesrelay` | **Leaf GUI / 桌面与手机桥接提供方** | **收缩边界保留**：常规命令与文件传输逐步让位给 AyinLink 原生 SSH / R10；Relay 专注 Windows 桌面 GUI 交互与手机端能力桥 | 随 AyinLink P2 推进 |
| **ayin-paseo** | `/srv/apps/ayin-paseo` | **可复用组件来源 / 过渡期执行工作台** | **不作顶层外壳**（`ADR-0003`）：Audit-1 已完成盘点，Phase 1 暂保留 `ayin-paseo.service` 作过渡工作台，抽离其 5 套 ACP 配置、worktree 模型与 MCP 注入设计；同步拟退役空转的 `ayin-paseo-host.service`（`chat.sqlite=0`） | `ADR-0003` + Audit-1 完成 |
| **hermes-gateway（多 Profile）+ Web UI / Dashboard** | `~/.hermes` & user systemd | **重点解耦与分波次拆解对象** | **先解耦再独立裁决**（`ADR-0003`）：Audit-1 已拆清 36 个 systemd 单元耦合与 12 个无模型 cron；Wave 0 拟先回收 `hermes-web-ui`（含 3 个僵尸 Profile 网关）、`hermes-dashboard`（`0.0.0.0:9119` 裸奔）与 `hermes-api-game-dev`（合计 ~1.21 GiB）；Wave 1 迁出非 Hermes 脚本与 venv；Wave 2 逐通道切流并将 Hermes 本体降级为可选 ACP 适配器 | `ADR-0003` + Audit-1 完成 |
| **acp-bridge**（`3099`） | user systemd | **`ayin-vessel` ACP 协议适配样本** | **保留研究并泛化**：Audit-1 查明其存在 `*:3099` 裸奔及被 `hermes-gateway` `cleanup.conf` 误杀风险，后续纳入 `ayin-vessel` 规范收编 | Audit-1 完成 |
| **ayin-control-core & ayin-autoloop** | `/home/ayin/Current_Works/coworking/ayin-control-core`、`/srv/apps/ayin-control`、`ayin-autoloop` | **自研不可变微内核原语的主要复用来源** | **抽取复用**（`ADR-0003`）：`ayin-control` 已停机（257/257 测试通过），抽取其 PG 状态机、预算锁、`awaiting_acceptance` 门禁、审查闸门与飞书卡片回读校验；抽取 `ayin-autoloop` 的 `decide/evolve` 与崩溃模拟套件，拟退役 99.89% 空心跳的 `ayin-autoloop-hub` | `ADR-0003` + Audit-1 完成 |
| **wemux / dsh-web / cloudcli / ayin-portal** | `/srv/apps/` & `Current_Works/` | **历史多入口 / 并行协作面板** | Audit-1 查明 `wemux-worker` 陷 WSS 报错死循环（7 天 8.3 万行报错，整套占 ~466 MiB）、`cloudcli` 仅被动监听；确认无外部调用方后进入 Wave 0 退役队列；`dsh-web` 保留过渡、`ayin-portal` 后续并入统一 Ops Console | `ADR-0003` + Audit-1 完成 |
| **ayin-wechat** | `/home/ayin/Current_Works/ayin-wechat`、`/srv/apps/ayin-wechat` | **Tier-0 私有数据源采集器（首批接入）** | **保留独立采集与不可变归档**；未来以 L1 薄适配器接入统一 `Ingestion Event Schema` 与 `ayin-chronos` 语义静默窗 | 遵循 `ADR-0002` |
| **ayin-magic** | `/home/ayin/Current_Works/ayin-magic`、`/srv/apps/ayin-magic` | **Tier-0 录音采集器与纠错原型** | **保留独立采集**；将其“不可变原件 + 版本绑定用户纠错 + 任务账本”升格为 `ayin-strata` 全源通用契约 | 遵循 `ADR-0002` |
| **MemOS（Neo4j + Qdrant + Redis + Dream）** | `/srv/apps/memos` & Docker | **`ayin-strata` 记忆演进（Option C 混合绞杀 · D 起步→A 演进）** | **已拍板并经 Astra 复审**：先建立单写者 SQLite WAL 热库 + CAS 对象仓（远期按范围封存 Parquet/DuckDB）；保留 Qdrant 为首选热窗向量引擎；影子期严禁回写旧库，经 **50 题私有黄金集考赢 + 越权/复活/纠错失效一票否决** + 恢复演练 + 核销启动探针后，方分批下线旧组件 | **`ADR-0005` 已定** |
| **Langfuse（ClickHouse + PG + MinIO + Redis）** | `/srv/apps/langfuse` | **历史未投产观测栈（退役）** | **已拍板退役**：由独立分库极轻 OTel `ayin-lens` 替代主链路；清理前须先核销 `backup--database-exports`（Restic 前置 Langfuse PG 导出）与监控白名单，以独立确认单获准后回收空间（实际释放以磁盘差分为准） | **`ADR-0005` 已定** |
| **散落辅助件（`ayinserver-status-mcp` / `dsh-memos-plugin` / `hermes-memory-rot-test` 等）** | `/home/ayin/Current_Works/` & `~/.hermes/scripts/` | **M1 归拢清册必查项** | 列入 **`v0.1 / M1` 硬前置归拢台账**，逐项查清真实调用方、写权限与四类归属（收纳/契约对接/冻结/退役），不留匿名孤儿 | `AGENTS.md 1.1` + `v0.1 M1` |
| **basalt（Qwen4-35B-A3B-NVFP4）+ Whisper STT** | `/home/ayin/opt/basalt-q4`、`dsh-stt-whisper` | **本地实验推理与按需 GPU 算力** | **已核销现状**：当前无长期服务依赖本地 LLM（`basalt` 为 12-07 上午临时实验品）；未来本地模型与多模态统一纳入按需 GPU 租约调度（`ADR-0004`） | `ADR-0004` 已定 |
| **/srv/ops + /srv/dsh-bridge + Restic/夸克备份** | `/srv/ops`、`/srv/dsh-bridge` | **带外可维护操作面（Ops Surface）雏形** | **直接演进升格**：复用 `dsh-bridge` 只读白名单机制、`inventory/` 事实库与 `AyinLink` 原子回滚范式，封装为统一 `ayin-ops` 原语 | Phase 1 优先落地 |

---

## 2. 经审计量化的资源减熵目标（获准后分波次执行）

1. **Wave 0 立即可回收内存与磁盘（低风险止血）**：将临时实验进程 `basalt` 移出 `hermes-gateway` cgroup 并按需启停（~22.8 GiB）+ 清理僵尸控制面（~1.25–1.81 GiB）+ 处置未投产已停机的 `Langfuse`（**~36.1 GB NVMe**），立刻消除 15 GiB Swap 满载并拉回 `/` 磁盘安全缓冲。
2. **中长期稳态内存预算**：新增 AyinOS 核心控制面、`ayin-strata` 与 `ayin-lens` 常驻内存严格控制在低熵级别（以百兆计，目标 `<600 MiB`），彻底避免再起 GB 级 JVM/ClickHouse 栈。
3. **单一迁移铁律**：任何旧服务收缩或退役均按 `/srv/ops/filesystem-sop.md` 执行——先核实真实调用方、落一致性备份与回退检查点、验证替代链路后再停旧。

Stage A 收纳既有 Cockpit 与飞书入口的只读取数和显式代码任务。两者共用 MCPGateway、Axis 审批事务及 Vessel 的 S1 派发。宿主健康数据由守护进程读取 procfs、文件大小与 statfs；独立的 AyinServer 状态 MCP 继续服务原调用方。迁移范围见 [M1 台账](m1-consolidation-ledger.md)。

Cockpit 对话界面优化沿用已有飞书与 Web 入口、Axis 黑板投影和 IDE 只读客户端。浏览器会话在原有授权围栏内读取事项摘要，运行绑定工具继续使用事项 ID。旧控制面处置沿用 M1 台账。

v0.3-alpha 的 Pi 作为独立 CLI 通过 Vessel 契约接入。MCP、Sentinel、Axis 审批与 CardKit 回执继续使用 Stage A 实现。调用方与迁移边界见 [W1 台账](m1-consolidation-ledger.md)。
