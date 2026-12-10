# Changelog

本项目变更记录遵循语义化、可追溯原则；**所有时间条目强制精确到秒级（`YYYY-MM-DD HH:MM:SS +08:00`）**，与 Git 提交时间严格对齐。重大架构决策同步登记在 [docs/adr/](docs/adr/README.md)。

## [Unreleased]

### 2026-12-10

- **`2026-12-10 15:53:13 +08:00`** 修复 Pi 聊天的 Strata 检索预算、混合命中清关、飞书主人新话题等级及终态回报。步骤代理记录上游失败并允许多轮请求上传，Pi 在收到结束事件后回收进程。[运行交接](docs/project/status.md)

### 2026-12-09

- **`2026-12-09 14:39:06 +08:00`** v0.3-alpha 接入真实 Pi 步骤、逐轮 Sentinel、授权 MCP 与动态技能。飞书和 Cockpit 可审批参谋发起的 S1 子任务。真实二进制的隔离验收覆盖卡片、工作树、T0 续轮拒绝和子进程回收。[运行交接](docs/project/status.md)

- **`2026-12-09 13:24:36 +08:00`** Stage B 交付 Strata 离线洗涤、隔离报告、原件 CAS、带墓碑与纠错保护的显式导入、冷层 JSONL 清单及黄金评测 CLI。MemOS 首批只读投影已隔离待复核。[项目交接](docs/project/status.md)

- **`2026-12-09 13:07:46 +08:00`** Stage A 接入只读多轮工具与逐轮 Sentinel 清关。飞书主人显式 `/codex` 绑定登记仓库、步骤和代次；Axis 接受 L2 后才派发隔离工作树，卡片及 Cockpit 共用决定回执。

- **`2026-12-09 12:43:57 +08:00`** Stage C 新增离线 `ayinos inspect`，从 Go 工作区、注册表、Cockpit 路由及 systemd 单元编译 JSON 和 Markdown。第九项仓库门禁逐字节核对[系统清单](docs/generated/system-manifest.md)。[项目交接](docs/project/status.md)仅保留当前运行面与下一阶段。

### 2026-12-08

- **`2026-12-08 22:18:52 +08:00`** v0.2.1 接通飞书及 Cockpit 的 Sentinel 流式聊天、Axis 黑板与步骤结算、Lens 计量，并支持部署源与 Access 所有者会话。[工程交接](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v021-实时聊天与-cockpit-会话)

- **`2026-12-08 21:25:57 +08:00`** Sprint 4 支持 systemd 用户级 cgroup v2 委托及显式租约根。Axis 预留、S1 原子入组与恢复使用同一根，真实内核已验证清空及回收。[模板与验收](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#sprint-4-s1-cgroup-v2)

- **`2026-12-08 20:56:09 +08:00`** 修复旧版飞书 L2 卡片恢复。获取令牌失败计入三次恢复预算，创建结果不明时停止重发。[第四轮回归验收](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#sprint-3-第四轮飞书恢复验收)

- **`2026-12-08 20:32:34 +08:00`** Sprint 3 第二轮加固关闭九项 P1，补齐跨连接灰度裁决、步骤与审批绑定、跨空间回执、飞书拒绝及卡片重启恢复、Forge 传输保护和 Demo 清关回归。[验收与交接](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-3-hardening-pass-2)

- **`2026-12-08 20:06:04 +08:00`** 修复 Sprint 3 首轮审计的 8 项 P1 及 P2-5/6/7，覆盖 Ring-2 灰度遥测与回滚、派发清关与持久熔断、飞书任务重放与 CardKit、Axis 审批事务和 Forge 保护路径。[验证与交接](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-3-hardening)

- **`2026-12-08 19:39:10 +08:00`** 装配 Cockpit 同源读接口、实时 WS/SSE、持久 L2 审批、飞书卡片与 Ring-2 策略路由、冷却及回滚。新增隔离端到端验收与三个 Forge 保护路径。[交接记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-3c-integration)

- **`2026-12-08 18:41:39 +08:00`** adopt 登记表新增必填的 `git_dir`，重启时核对 Git 元数据目录。策略步骤在租约激活前失败时也可原子释放预留租约。[验收记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-2c-assembly)

- **`2026-12-08 18:37:57 +08:00`** 修正 `30c853d` 复审余项。adopt 绑定 Git 元数据目录，S1 在建组前崩溃后可恢复，idle 超时后原子提交失败事件并释放租约。[验收记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-2c-assembly)

- **`2026-12-08 18:21:12 +08:00`** 修复 `ceb437b` 的 12 项 Sprint 2 审查发现。人工接管等待 S1 退出，仓库接纳使用服务端来源授权，Ring-0 投影从首帧生效。离线 eval 运行器消费策略命令并回写步骤结果。[修复及验收](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-2c-assembly)

- **`2026-12-08 18:02:38 +08:00`** 完成 v0.2 Sprint 2C 本地装配。Forge 保护 Envoy IAM 投影；Cockpit 与同 UID 的 CLI 经独立监听器启动编排、接管、接纳脏树、交接检查点和级联取消。新增真实双 socket 与 Bubblewrap 验收。[验收记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-2c-assembly)

- **`2026-12-08 17:11:44 +08:00`** 收口 `6da029c` 的三项余项。守护进程在监听及撤权提交前确认同次开机的遗留子进程 cgroup 已清空；PTY 在每帧交付时复核写租约与授权代次；Forge 看板与人工 CLI 显式绑定候选、目标基线和最终树三个 SHA。[验收记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-1c-assembly)

- **`2026-12-08 17:00:18 +08:00`** 收口 `8fff29a` 审查余项。S1 要求 cgroup 清空证明，所有非公开秩均关闭通用出口。恢复 PTY 观察者读票，Forge 可核验显式批准三元组。私有盲评使用只读快照与内存遥测，demo 支持离线回放。Go 门禁默认强制执行可用的 Bubblewrap。[验收记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-1c-assembly)

- **`2026-12-08 16:47:30 +08:00`** 修复 Sprint 1 审查的交付、S1 撤权与出口、预览隔离、PTY 租约、SQLite、实例恢复、Sentinel、Forge 审批及生产动词契约。加入实际 Bubblewrap 严格门禁与并发回归。[装配记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-1c-assembly)

- **`2026-12-08 16:24:06 +08:00`**：Sprint 1C 装配纯 Go 守护进程与 CLI、实时 grant epoch 和 S1 撤权围栏、双源 Web 骨架及经授权的 Strata MCP 检索。Forge 扩展策略加载器与 Sentinel 的审批保护。[装配记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#v02-sprint-1c-assembly)
- **`2026-12-08 15:52:46 +08:00`**：落地 v0.2 Sprint 1A Foundation。八个 Go 模块统一使用纯 Go SQLite 与根工作区。新增 Ring-0 [出境策略](registry/providers/egress-policy.yaml)，扩展 Forge 候选审批保护路径，加入 SQLite、导入边界和 Ring-0 静态门禁。
- **`2026-12-08 10:19:56 +08:00`**：吸收用户对 `RFC-0003` 的批注与 `strata` 追问，将 Phase 1.5 详细架构冻结扩充至 6 篇 RFC——① 升级 [RFC-0003](docs/rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) 至 v2（新增 **Tier S0–S3 分层沙箱架构**[`bwrap`+`cgroups v2` / 无网 Rootless 容器 / 无 LLM Ops Surface]、新增人↔参谋双向接管解耦 `ayinos run/attach/adopt`、校准 `AyinLink` 全能智能路由定位、锁定 Streamable HTTP MCP Gateway 与热切前对账规则）；② 起草 [RFC-0004](docs/rfc/RFC-0004-ayinlink-ring0-and-cross-node.md)（基于实盘 `AyinLink@ea83406` 固化国内直连/海外智能/SG 严格池/校网 aTrust 聚合定位、向上 4 原语契约与双 Windows 独立施工蓝图）；③ 在 [docs/rfc/README.md](docs/rfc/README.md) 正式增设 **`RFC-0006`（`ayin-strata` 采集→处理→入库→消费全链路详细设计）**。
- **`2026-12-08 10:04:33 +08:00`**（`f0cb3b1`）：吸收用户对 `RFC-0001`/`RFC-0002` 的首轮批注与 ARTEX 纳新实战压测——① 升级 [RFC-0001](docs/rfc/RFC-0001-control-plane-scheduler-and-dispatch.md) 至 v2（确立“多常驻 Envoy 参谋层 + 重工作直操层”双轨共脊交互、强制下层直操 `human.direct_action` / `human.worktree_delta` 上行回流防意图割裂、三段式活性超时与 PSI 动态压力水位）；② 升级 [RFC-0002](docs/rfc/RFC-0002-multi-orchestration-and-self-evolution.md) 至 v2（补齐黑板架构位置图与 Tier-1 人类直操覆盖、新增 Astra 周期性系统级事故复盘机制、锁定失败实时推/成功每日进化日报与独立落盘）；③ 起草 [RFC-0003](docs/rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)（五层正交解耦、Sentinel + 统一本机 MCP Gateway + 单源 Skill/Envoy 物化、双轨热切状态机，及外部功能性 Agent 双向桥接与供应链纳新/二开 4 步管线）。
- **`2026-12-08 09:27:04 +08:00`**（`e27bea7`）：正式进入 `Phase 1.5 · 详细架构设计冻结`——完成覆盖调度层、多编排并存、五层解耦、双轨热切、MCP×A2A、闭环自进化与 `AyinLink` Ring-0 边界的 13 项根决策对齐（`Q1–Q13`），起草并登记首批两篇详细架构 RFC 草案：[RFC-0001](docs/rfc/RFC-0001-control-plane-scheduler-and-dispatch.md)（宏观控制面 `ayinosd`、五层对象 DDL、入口分发器、4 类租约与 `DispatchEnvelope/Lease` 协议）与 [RFC-0002](docs/rfc/RFC-0002-multi-orchestration-and-self-evolution.md)（6 原语执行内核、5 种编排并存嵌套、黑板数据面、Ring-0/1/2 闭环自进化 SLO 自主裁决与人类可审计日志、带外 `ayin-forge` 投递契约），同步更新 [docs/rfc/README.md](docs/rfc/README.md) 与 [docs/project/status.md](docs/project/status.md)。

### 2026-12-07

- **`2026-12-07 22:18:49 +08:00`**：按用户纠偏全面升级“给人看”的文档线为高密度 **Owner & Architect Decision View**——① 修订 [AGENTS.md](AGENTS.md) §1.4 与 [README.md](README.md)，废除“刻意屏蔽端口/服务名/代码细节”的旧规，明确面向系统主人的决策视图须保留实做成熟度、具体服务/端口/路径、定量资源基线与方案硬代价；② 重写 [docs/guide/README.md](docs/guide/README.md)（原初 V3 设计 vs v0.1 实做成熟度矩阵 + 三处设计漂移复盘 + ADR 落码核对）；③ 新增 [docs/guide/v0.2-realignment-decisions.md](docs/guide/v0.2-realignment-decisions.md)（D1–D6 可批注回正决策单）；④ 彻底重构 [docs/guide/wave0-confirmations.md](docs/guide/wave0-confirmations.md)（补全全部实名服务/端口/RSS/盘占用/Restic 硬前置与 `U01–U10` 未知项）与 [docs/guide/feishu-setup-guide.md](docs/guide/feishu-setup-guide.md)（补全离线边界、平台 6 条硬约束、两阶段权限与凭据隔离落位）。
- **`2026-12-07 21:13:00 +08:00`**（`e393b3d`）：吸收 `GPT-6.2-Astra` 对 `0868bd6` 的最后 4 项精查意见并完成全量门禁复验（并获 Astra 最终无条件 `GO` 裁决）——① `_commit_tree` 强制提交消息脱敏，复用已冻候选 SHA 时复验单父链与消息脱敏；② 共享 MCP 传输彻底禁批受保护路径（`forge_approve_candidate` 与 `forge_ui_approve_candidate` 均拒），仅接受本地交互终端（TTY）运行 `cli.py approve-candidate --sha <全长SHA>` 并由 OS UID 推导审批人（看板抽屉提供一键复制审批命令，重编 `board.html` 850.7 KiB）；③ [tests/resilience/recovery_test.go](tests/resilience/recovery_test.go) 对单调撤销水位检查与 `Renameat2` 切流加 `unix.Flock` 并发互斥锁并补 `-race` 竞争回归；④ Forge 后端单测扩至 22 项（含多父候选拒用、敏感标题阻断、PTY 交互终端审批与旧库下游解锁验证）。
- **`2026-12-07 21:01:00 +08:00`**（`0868bd6`）：关闭 `GPT-6.2-Astra` 二轮复审最后 3 项 `CONDITIONAL-GO` 卡点与 3 项 P1 遗留——① [packages/web/offline_test.go](packages/web/offline_test.go) 切换至强制门禁闭环（`StartGatedRun`/`PassRunGate`/`DispatchWithResult`）并补全缺门禁/非人类验收/L2 未批负向回归；② [ops/ayin-forge/autopilot.py](ops/ayin-forge/autopilot.py) 令 `_candidate()` 始终基于受信任 `base` 直接生成净树候选 ref（切断未扫描中间历史）并规范合入提交主题；③ [ops/ayin-forge/store.py](ops/ayin-forge/store.py)、[server.py](ops/ayin-forge/server.py)、[cli.py](ops/ayin-forge/cli.py) 强化显式全长 SHA 审批与审计字段落盘；④ 补齐 [tests/resilience/recovery_test.go](tests/resilience/recovery_test.go) 单调撤销水位防回滚、[ops/ayin-forge/planner.py](ops/ayin-forge/planner.py) 不可覆盖 `expected_graph_revision` 守卫与自包含旧库迁移单测，同步更新 `status.md`、`docs/guide/README.md` 与 `docs/audits/README.md`。
- **`2026-12-07 20:42:00 +08:00`**（`66af9d8`）：归档 `GPT-6.2-Astra` 二轮独立复审报告 [docs/audits/astra-v0.1-reaudit-verdict.md](docs/audits/astra-v0.1-reaudit-verdict.md)（首轮 23 项 0 未解决，给出 `CONDITIONAL-GO` 与 3 项精确收尾项）。
- **`2026-12-07 20:32:00 +08:00`**（`f77ca91` / `68ea2cc`）：升级 `ayin-forge` 前端布局为 Plan A（已折叠阶段 3 列蛇形换行 + 活跃阶段动态拓扑横向泳道 + 按需右侧证据 + 上下句柄 + 弱化 `contains` 虚线）并加入旧 MCP 服务快照兜底与动态阶段下拉列表，无头 Chromium 实测通过并重新打包 `board.html`。
- **`2026-12-07 20:10:00 +08:00`**（`f0464f2`..`2fb71a9`）：通过 `ayin-forge` v0.4（默认 `gpt-6.2-sol`，升格 `gpt-6.2-astra`）一次跑通 Stage `M6` 全部 4 个红队整改包（`M6-A/B/C/D`，0 次重试），并现场实测 `M6-D` 受保护脚本触发 `awaiting_approval` 后由人工放行。
- **`2026-12-07 19:45:00 +08:00`**（`683ba16` / `bf6dd4a` / `abf2fe8`）：归档 `GPT-6.2-Astra` 首轮代码与 Forge 审计（[astra-v0.1-code-and-forge-review.md](docs/audits/astra-v0.1-code-and-forge-review.md)），并完成 `ayin-forge` v0.4 全栈重构（`stages`/`intent_scopes`/`GATE_REGISTRY`/`gate_receipts`/`pending_integrations`、脱敏先行隔离 squash + CAS 原子合入、受保护路径人工门禁、双轨 `subtask`/`repair` 关系与双遍图投影前端）。

- **`2026-12-07 18:48:54 +08:00`**：M5-1 核实并替换披露测试中的合成标记，复验通过；飞书测试租户手册、三张维护确认单及终审证据已就绪。

- **`2026-12-07 17:39:03 +08:00`**（未完成）：重验 M3-2；strata 与 lens 依赖校验和不完整，隔离环境缺失依赖且无法联网，原验收未通过。

- **`2026-12-07 17:36:28 +08:00`**（未完成）：恢复 M3-1 axis 原型并部分接入并发基线；28 条重放尚未实现，原验收未通过。

- **`2026-12-07 17:25:02 +08:00`**（待提交）：新增 M2-2 跨语言合成契约样例及 Schema、脱敏、本地链接、文档索引一键校验门禁；结果待独立验收。

- **`2026-12-07 12:27:18 +08:00`**（`b652c62`）：正式立项 `AyinOS`，建立唯一开发工作区 `/home/ayin/Current_Works/AyinOS`（独立本地 Git 仓 `main` 分支）；落地 `README.md`、`AGENTS.md`、立项章程、唯一进度表、脱敏环境基线、V2.1 架构总纲、现役资产收敛矩阵、2026 竞品调研、首批 `ADR-0001`/`ADR-0002` 与目录骨架。
- **`2026-12-07 12:33:17 +08:00`**（`dd7423b`）：完成首轮战略拍板，采纳 `ADR-0003`（控制面定制重构自研 + Hermes 先解耦再审视去留）与 `ADR-0004`（本地 GPU 按需拉起 + V1 主从拓扑 + 个人资产图纳入议程），确立 Phase 0.5 三大前置只读审计主线。
- **`2026-12-07 12:50:23 +08:00`**（`3a8bdc6`）：完成并归档 Phase 0.5 全部三份只读脱敏实证审计报告（`docs/audits/audit-1` ~ `audit-3`），形成面向 `ADR-0005` 与 `ADR-0006` 的定量事实基线。
- **`2026-12-07 13:32:56 +08:00`**（`4336178`）：吸收首轮审阅批注，首次重写 `README.md` 与 `AGENTS.md`，核销 `Audit-3`/环境基线/`ADR-0004` 中的资产归属与无长期本地 LLM 依赖口径并补充硬盘分区白话解读，重构 `Audit-2` 客观优劣权衡表并新增 `docs/architecture/memory-and-observability-frontier-2026.md`。
- **`2026-12-07 14:13:14 +08:00`**（`a3b9955`）：基于 12 个同类项目愿景调研重写 `README.md`（人话版 Ayin 故事 + 差异化反套话愿景 + 演化时间线）并同步 `charter.md`；将 `AGENTS.md` 贴合项目实际重写并加入开工前归拢散落组件门禁；升级 `overview.md` 至 V3（三张清晰拓扑图 + 全局状态面回流自维护）；拉高 `Audit-2`“感知用户的感知”通用事件源抽象层。
- **`2026-12-07 14:30:40 +08:00`**（`cb93451`）：将 `CHANGELOG.md` 升级为秒级时间戳规范；新增 `docs/engineering/work-domains-and-scaffolding.md`（六大施工域 + 借鉴 ARTEX 意图链的检查点自治脚手架 + 反堆爆与文档防过期门禁）与 `docs/architecture/strategic-horizons.md`（双层注册思考、OS 三阶下沉狂想、家人/朋友/团队多圈层设想与个人微信远期研究）；在 `overview.md` 补齐**前沿研究定期吸收赋能 RSI**与**多维图谱/多层透视图可视化演进策略**，并在 `Audit-3` 与 `status.md` 登记个人微信远期专题。
- **`2026-12-07 14:48:16 +08:00`**（`070a3f7`）：确立借鉴 ARTEX 的统一极简编排引擎 `ayin-forge`（同时服务开发期检查点脚手架与运行期带外蜂群基座，归口 `ops/`）；新增 `docs/architecture/feishu-platform-capabilities-2026.md`（飞书 Card JSON 2.0 / CardKit 流式卡 / 话题群 / 多身份智囊团 / 飞书日历 v4 / 多维表格与云文档 / 个人免费企业配额与五大硬坑实证调研）；完成全仓 30 份文档的“项目之宪”一致性体检与 12 处口径归一（0 死链、0 旧数/旧词漂移）。
- **`2026-12-07 14:58:36 +08:00`**（`ecbeafe`）：将剩余全部待拍板事项落盘为可逐条批注的 `Proposed` 草案——新增 [ADR-0005](docs/adr/0005-memory-strangler-and-lightweight-lens.md)（记忆混合绞杀 + `ayin-lens` 轻量溯源）、[ADR-0006](docs/adr/0006-personal-asset-graph-and-topology-governance.md)（全域个人资产图与三源分治）、[ADR-0007](docs/adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)（Go/TS/Python/SQLite WAL 微内核栈、飞书落地与取消“代表大会”重构为「演进分诊台 / RFC Arbiter」+ `ayin-forge`）及 [Checkpoint v0.1 施工计划](docs/engineering/checkpoint-v0.1-plan.md)，同步更新 `docs/adr/README.md`、`README.md` 与 `docs/project/status.md`。
- **`2026-12-07 15:10:09 +08:00`**（`c99eb40`）：经用户 ELI5 拍板正式采纳 `ADR-0005`、`ADR-0006`、`ADR-0007` 核心方向——确立记忆混合绞杀 + 50 题黄金评测门禁、退役未投产 Langfuse + 内置 `ayin-lens`、飞书混合多身份智囊团、L2 **「演进分诊台 + 重大变更精简双角色对抗复审」**混合治理模式；同步在 `AGENTS.md` / `README.md` 确立 **Human View（`docs/guide/README.md` ELI5 对齐层）vs Agent View（完整底层工程层）** 双视图文档拓扑，全仓统一 L2 措辞，准备提交 **GPTAstra** 执行对抗式底层工程复审。
- **`2026-12-07 15:18:27 +08:00`**（`d347b5d`）：完成 **GPTAstra（`gpt-6.2-astra`）** 全仓只读对抗式架构复审并归档至 [docs/audits/astra-design-review-v0.1.md](docs/audits/astra-design-review-v0.1.md)，定位 7 项 P0 红线级隐患、8 项 P1 契约盲区及 `Checkpoint v0.1` 瘦身重排建议，同步更新 `docs/audits/README.md` 与 `docs/project/status.md`。
- **`2026-12-07 15:33:57 +08:00`**（`124f113`）：完成 **GPTAstra** 两路专项加审并归档——[物理密钥 × 现役 Authelia（`4.39.28-touch3`）三档零打扰心流鉴权](docs/audits/astra-hwkey-flow-review-v0.1.md) 与 [面向 10–30 年超大规模个人数据的记忆与存储演进](docs/audits/astra-hyperscale-memory-review-v0.1.md)（裁决 `D 起步 → A 演进` + 8 条不可逆不变量）；将全部三轮 Astra 红队修补与用户拍板的 **方案 B** 完整吸收进 `ADR-0005/0006/0007`、`checkpoint-v0.1-plan.md`、`overview.md`、`consolidation-map.md`、`docs/guide/README.md` 与 `status.md`（清零 3 处旧文档口径漂移），正式冻结 `Phase 0.5` 基线，就绪启动 `v0.1 / M1`。
- **`2026-12-07 15:39:26 +08:00`**（`d77ac82`）：按用户纠偏校准 V1 权限模型——去掉面向单人个人 OS 过于繁琐的企业级逐项硬件签章，收口为**现役 Authelia（物理密钥登录）+ 本人手机飞书正常审批验收 + 统一现有成熟多级自动审批（`auto_review` 风格）+ 物理密钥仅管核按钮**，把重型逐项硬件签章退为远期多服务对象/团队协作的可选策略插件（契约仅留扩展位），同步更新 `ADR-0007`、`checkpoint-v0.1-plan.md`、`overview.md`、`docs/guide/README.md`、`status.md` 与 `astra-hwkey-flow-review-v0.1.md`。
- **`2026-12-07 15:52:30 +08:00`**（`1327e54`）：完成 `v0.1 / M0`——在 `ops/ayin-forge/` 落地极简 ARTEX 双图施工编排核心（SQLite WAL + FTS5 跨工蜂检索 + 隔离 Worktree `codex`/`dsh` 派发器 + FastMCP 服务端 + `@modelcontextprotocol/ext-apps` 单文件双图侧边栏 UI），打包安装 Antigravity 插件 `~/.gemini/config/plugins/ayin-forge/` 并通过 `GetAllPlugins`、单测（5/5）、TS 类型检查与 stdio MCP 端到端冒烟验证；同步在 `AGENTS.md` 与 `checkpoint-v0.1-plan.md` 固化“M0 插件先行 + 先打通业务闭环、M4 独立上下文统一安全对抗加固”的防上下文污染原则。
- **`2026-12-07 15:58:10 +08:00`**（`a3825d9`）：修复 `ops/ayin-forge/ui/build.mjs` 中 `String.prototype.replace` 误展开 JS 内 `$&`/`$'` 导致 `board.html` 语法报错卡在“连接中”的缺陷（改为函数替换 + 编译期 `new Function` 解析校验 + `boot()` 错误显式呈现，产物从 525 KiB 缩至干净 385 KiB）；同步按用户批注在 `checkpoint-v0.1-plan.md` 明确 `ayin-forge` 作为后期带外维护层与受控自进化操作面的原型定位。
- **`2026-12-07 16:03:28 +08:00`**（`769e9b6`）：将 `ayin-forge` MCP App 前端重构升级至与 ARTEX 同源 MIT 绘图栈（**React 19 + `@xyflow/react` 12 + `lucide-react`**，零复制 AGPL 代码），落地全屏点阵可缩放/拖拽画布、底部小地图（`<MiniMap />`）与缩放控件、顶部悬浮图例与施工域筛选、四列探索链路（`起点 → 里程碑目标 → 意图节点 → 事实/验收证明`）、独立施工域覆盖图画布及右侧滑出式详情抽屉（单文件 `board.html` 818 KiB，`tsc --noEmit` 0 错误）。
- **`2026-12-07 16:06:57 +08:00`**（`19e0c26`）：实测核验 `ayin-forge` 全套真实功能并修复 3 处实战隐患——① 修正 `dsh` 无头调用参数为 `dsh --profile headless --approval-policy never --permission-mode <mode> -`（真机跑通 `DSH_OK`）；② 为 `codex`/`dsh` 在可写 Worktree 模式下补齐 `--add-dir <repo>/.git` 确保工蜂可独立提交；③ 在 `server.py` 补齐 Planner 查工蜂运行态/日志尾部的 `forge_get_intent` 工具并新增真 Git Worktree 生命周期测试（`6/6` 通过），热刷新 Antigravity MCP 服务生效。
- **`2026-12-07 16:19:23 +08:00`**（`535de44`，含合入 `e70a9d6` & `ffd23e8`）：通过 `ayin-forge` 并行派出 `dsh`（`M1-1`）与 `codex / gpt-6.1-terra`（`M1-2`）双隔离 Worktree 工蜂并全部验收合入 `main`——交付 526 行全量散落组件归拢与唯一权威写者台账（[m1-consolidation-ledger.md](docs/architecture/m1-consolidation-ledger.md)，盘清 18 组件 / 16 组孤儿漂移 / 104 脚本 / 48 GiB 控制盘硬预留并发现 Restic 保留策略文档漂移）与 30 条 7 大类可重放核心行为基线（[control-core-v0.1-baseline.json](tests/baselines/control-core-v0.1-baseline.json)），清理全部临时 Worktree，同步 `consolidation-map.md`、`status.md` 与 `docs/guide/README.md`，看板自动解锁 `M2-1`。
- **`2026-12-07 16:25:01 +08:00`**（`206cb27`）：为 `ayin-forge` 补齐真正的 **ARTEX 风格无状态事件驱动自主编排引擎（[autopilot.py](ops/ayin-forge/autopilot.py)）**——支持脱离聊天窗口在后台独立持续推进 DAG（注入上游压缩事实 → 并发派发隔离 Worktree 工蜂 → 自动执行脱敏与 `verify_cmd` 门禁 → 自动提交合入 `main` 并清 Worktree → 自动沉淀 `test_proof` 事实并解锁下一波意图 → 失败自动重试超限挂起）；同步在 `server.py` / `cli.py` 与 React Flow 顶栏接入 **目标里程碑选择器（M2–M5）+「▶ 自动推进 / ⏸ 暂停」按钮 + 实时事件状态条**，端到端自动推进与防密钥泄漏测试 `7/7` 全绿、`tsc --noEmit` 0 错误。
- **`2026-12-07 17:16:00 +08:00`**（本次提交）：深度打磨 `ayin-forge` 至可长期投入实战及后期带外自维护的完整形态——① 新增无状态 LLM 规划器 [planner.py](ops/ayin-forge/planner.py)（Schema 校验动态派生子意图、调整 `P1..P9`、挂载紫色 `提示` 节点）、阶段摘要自动折叠（`digests`）、实仓文件/代码/测试覆盖扫描与 `forge_submit_goal`（支持人类及未来 `ayin-lens`/RFC 注入维护目标）；② 全面重构前端 UI：用自研深浅色 Popover 替换原生 `<select>` 根治白底白字、修复 `@xyflow/react` v12 `useNodesState` + 显式尺寸让 `<MiniMap />` 清晰着色、拆分顶栏/筛选条彻底消除面板重叠、落地 ARTEX 同款“起点扇出 + 已完成阶段摘要折叠 + 聚焦前沿拓扑分层 + 原地点击展开”自组织布局与单一真源 `palette.ts` 1:1 配色；③ 通过 `8/8` 后端单测、`tsc --noEmit` 0 错误与无头 Chromium 真实渲染 3 场景逐像素截图验收。
