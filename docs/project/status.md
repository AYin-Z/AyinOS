# AyinOS 项目进度与唯一交接状态

> 本文档是 `AyinOS` 的**唯一进度、待拍板清单与跨会话交接真相源**。所有状态更新直接维护本文件，禁止另建平行状态报告。

- **最后更新**：2026-12-07（Asia/Shanghai）
- **当前阶段**：`v0.1 / M1 全部验收完成（M1-1 归拢台账 + M1-2 旧控制核 30 条可重放行为基线已合入 main）→ Ayin Forge 已自动解锁 M2-1（冻结 4 组最小跨域结构契约）`
- **开发入口**：`/home/ayin/Current_Works/AyinOS`（`main` 分支）
- **生产部署**：`null`（无新增常驻服务，未改动任何现役生产服务）

---

## 施工交接（2026-12-07 17:39:03 +08:00）

- M3-2-2 未完成，父意图尚不可验收：基线 `63b21df` 的原命令 `cd packages/strata && go vet ./... && go test -race ./...` 在 vet 阶段因 SQLite 的传递依赖缺少校验和失败；`packages/lens` 独立 vet 同样因缺少 `go.sum` 失败。默认 Go 启动器受沙箱限制，改用 `/snap/go/current/bin/go` 和 `/tmp` 构建缓存后复现依赖问题。
- 离线 `go mod tidy` 无法取得缓存中缺失的依赖，网络访问也被沙箱阻断；未改版本或伪造校验和。现有合成测试源码覆盖回执、纠错与版本检索及 lens 重开，但本次未能执行，不能作为通过证据。需在具备依赖获取能力的隔离环境补全两模块依赖并重跑原命令及 lens 验证，再复核业务验收。

## 施工交接（2026-12-07 17:36:28 +08:00）

- M3-1-1 未完成：从 `eaf04c3` 恢复 axis 原型，接入两个并发基线向量；完整门禁中其余 28 条因适配器及任务、验收、闸门、恢复能力缺失而明确失败。现有账本按动作结算预留，不能代替基线的 run 预算语义。尚未修复这些业务缺口，不得合入并宣称 M3-1 验收通过。
- 验证：使用已有 Go 模块缓存与可写构建缓存运行原 `cd packages/axis && go vet ./... && go test -race ./...`；vet 通过，race 测试中两个并发向量通过，28 条未实现失败。

## 1. 已完成里程碑

- [ ] **M2-2 工蜂交付待验收**：在 `tests/conformance/` 增加四组结构样例与 Go/Python 合成行为分类，在 `ops/scripts/check_repo.py` 增加一键门禁；本工作树验证通过后仍须独立复审和合入。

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
- [x] **M0.9 用户 ELI5 核心拍板 + GPTAstra 三轮对抗式红队复审全部完成并吸收冻结**：
  - 首轮总审：[astra-design-review-v0.1.md](../audits/astra-design-review-v0.1.md)（7 P0 / 8 P1 / 排期修正）；
  - 物理密钥 × 现役 `authelia 4.39.28-touch3`（~23 MiB）三档心流鉴权校准：[astra-hwkey-flow-review-v0.1.md](../audits/astra-hwkey-flow-review-v0.1.md)；
  - 面向 10–30 年超大规模个人数据的记忆存储研讨：[astra-hyperscale-memory-review-v0.1.md](../audits/astra-hyperscale-memory-review-v0.1.md)（裁决 `D 起步 → A 演进` + M2 冻结 8 条不可逆不变量）；
  - 用户拍板 `v0.1` 方案 B，全部修补已写入 `ADR-0005/0006/0007`、`checkpoint-v0.1-plan.md`、`overview.md`、`consolidation-map.md` 与 `docs/guide/README.md`，顺手清零 3 处旧文档漂移。
- [x] **M1.0（`v0.1 / M0`）极简 ARTEX 施工插件 `ayin-forge` 落地与 AGY 插件激活**：在 [ops/ayin-forge/](../../ops/ayin-forge/README.md) 完成 SQLite WAL + FTS5 双图账本、隔离 Worktree `codex`/`dsh` 派发器、FastMCP 服务端与基于 `@modelcontextprotocol/ext-apps` 打包的单文件双图侧边栏 UI（`board.html` 525 KiB），打包安装至 `~/.gemini/config/plugins/ayin-forge/` 并通过 Antigravity `GetAllPlugins` 与 stdio MCP 端到端冒烟验收；同步确立“先建业务闭环、最后在独立上下文统一安全对抗加固（`M4`）”的防上下文污染原则。
- [x] **M1.1（`v0.1 / M1`）并行双工蜂实战验收完成（`M1-1` `dsh` + `M1-2` `codex`）**：
  - [m1-consolidation-ledger.md](../architecture/m1-consolidation-ledger.md)（`ffd23e8`）：清点 18 项组件、16 组孤儿/副本漂移、`~/.hermes/scripts/` 104 文件与 8 子目录、P0-6 唯一权威写者表、媒体缺口（`380,728` 引用 vs 1 服务器对象）与 48 GiB 控制盘硬预留，发现并登记 Restic 保留策略脚本与 runbook 漂移；
  - [control-core-v0.1-baseline.json](../../tests/baselines/control-core-v0.1-baseline.json) 与 [tests/baselines/README.md](../../tests/baselines/README.md)（`e70a9d6`）：从 `ayin-control-core`（HEAD `7c7b547`）只读提取 30 条 7 大类语言无关可重放核心行为基线向量。

---

## 2. 核心架构决策台账

| 编号 | 决策主题 | 当前结论 / 审计建议 | 状态 / 落盘 |
|---|---|---|---|
| **OD-01** | 现役四套控制面收口与单入口路线 | 复用可用部件，大刀阔斧定制二开/自研 AyinOS 统一控制面与单入口；Audit-1 已完成 Hermes 解耦盘点与复用模块清单。 | `已拍板` → [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md)（待补交互模型与微内核语言栈拍板） |
| **OD-02** | 记忆层（`MemOS` vs 新底座）与 `Langfuse` / `ayin-lens` 取舍 | **已冻结（含超大规模演进）**：采纳 **Option C 绞杀 + `D 起步 → A 演进`**（分库 SQLite WAL + CAS 对象仓起步，零新增常驻 DB；历史按范围封存 Parquet + DuckDB 读；Qdrant 首选热窗向量，LanceDB/PG 留演进位；M2 冻结 8 条不可逆不变量；50 题私有黄金集考赢 + 越权/复活/纠错失效一票否决）；核销备份依赖后退役未投产 Langfuse，独立分库极轻 `ayin-lens`。 | `已冻结` → [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md) |
| **OD-03** | 本地模型与 16 GB VRAM 策略 | **已核销现状**：当前无任何长期服务依赖本地 LLM，`Qwen4-35B-A3B` 仅为 12-07 上午临时实验品；未来本地推理/多模态统一走**按需拉起 + 显存独占租约**（过期须确认旧进程退出且显存回落）。 | `已冻结` → [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) |
| **OD-04** | V1 节点拓扑与 Personal Asset Graph | **已冻结**：个人 5 节点核心与非个人/代维资产边界核销，三源分治零双写，确立**登记 ≠ 授权**（取登记能力 ∩ 实时健康 ∩ 任务授权交集），并纳入现役 `authelia 4.39.28-touch3`（~23 MiB）。 | `已冻结` → [ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md) |
| **OD-05** | 微内核栈、轻量个人鉴权、飞书与 L2 混合治理 | **已冻结**：Go 权威写者 + SQLite 物理分 4 库（`axis/strata/lens/forge`）+ Python/DuckDB 按需计算 + TS 前端；**V1 个人模式轻量鉴权**（复用现役 Authelia 物理密钥登录 + 手机飞书正常审批验收 + 统一现有成熟多级自动审批，物理密钥仅管核按钮；Astra 重型逐项签章退为远期多服务对象可选插件）；飞书混合多身份 + 持久月配额账本；L2 演进分诊台 + 重大变更红队对抗复审；双视图文档拓扑。 | `已冻结` → [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) |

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

1. **`v0.1 / M2`（`ayin-forge` 看板中 `M2-1` 已自动转为就绪）**：冻结 4 组最小跨域结构契约（轻量多级审批与动作账本、会话交接、通用感知事件与 8 条超大规模不变量、四域分库与恢复清单）+ 跨语言合成样例；
2. **`v0.1 / M3`**：专注打通第一条业务垂直核心闭环（离线飞书入站 → `axis` 记账 → 受限适配器 → `strata` + CAS 原件与纠错 → 多级审批/验收 → 可查回执动作 → 极简状态页），不边写业务边打繁琐安全补丁；
3. **`v0.1 / M4 ~ M5`**：在独立新上下文统一完成安全对抗加固 + 全套断电/容灾恢复实战演练 → 输出独立审计证据、飞书测试租户接入手册与三张拆单确认单。详见 [Checkpoint v0.1 施工计划](../engineering/checkpoint-v0.1-plan.md)。

## 5. 远期专题候选（明确不纳入 Phase 1）

以下构想已完整记录于 [strategic-horizons.md](../architecture/strategic-horizons.md)，一期仅保留极轻接口/字段预留，不拉入首期施工范围：
- 个人微信双向/主动接入专项研究（一期保持 `ayin-wechat` 只读归档不动）；
- 服务与项目双层注册自动投影；
- 从用户态向不可变定制 Linux 镜像 / AI-Native OS 的三阶下沉演进；
- 家人/朋友共享生活域、受托代维域与跨 AyinOS 实例联邦协作；
- 基于单一数据源的多维图谱 / 多层透视图交互式架构可视化看板；
- 前沿领域研究定期吸收雷达（Frontier Research Radar → L2 演进分诊台/对抗复审 → RSI）。
