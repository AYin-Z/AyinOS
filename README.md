# AyinOS

> **面对恐惧，创造未来。**  
> 一套长在自己硬件与私网上的**个人主权 AI 基础设施**——内核持会话、脑手跨机解耦、参谋分权隔离、感官原档不可篡改，并自带物理隔离的带外免疫与自维护系统。

---

## 为什么叫 Ayin

这个名字带了一点藏了挺久的私心，最初就是冲着《脑叶公司》里的 **Ayin（A）** 去的。

我一直很喜欢月亮计划里这个角色的气质：他不是站在聚光灯下喊口号的英雄，而是在幕后搭起整座设施、定好规矩、扛住无数次试错、最后只留下一句“面对恐惧，创造未来”的总架构师。我觉得一套真正值得长期托付的底层系统，就该有点这种克制——少废话、少刷存在感，把脏活、乱线和风控边界全兜在里面，让人能专心往前走。

更巧的是，**Ayin** 在希伯来语里原本就有两层特别贴合工程的意思：

- **`אין`（无 / 收缩）**：先画边界、做减法，再谈能力。AI 工具最容易翻车的从来不是能力太弱，而是上下文、权限和脚本到处野蛮生长；先把不确定的东西装进严密的“容器（Keli）”，系统才不会炸。
- **`עין`（眼 / 泉源）**：透明、清醒、有迹可循。不做“像魔法一样但坏了根本修不了”的黑盒——系统干了什么、参考了哪条原始记录、哪一步报错了，全都清清楚楚摆在明面上。

---

## 我们到底在解决什么问题（愿景）

今天市面上从不缺喊着“个人 AI 操作系统”“现实版 Jarvis”“永不遗忘的第二大脑”的项目，但真正重度用下来，你会撞上一堵很荒诞的墙：

- **一边是云端巨头的“租借陷阱”**：OpenAI Dots、Claude Duet、Meta Muse、Warmwind 让你把记忆、浏览器和工作流交进他们的云端虚拟机——模型锁死一家，云端浏览器碰不到你本机真实的登录态与内网，而且像 Limitless 一样，一旦被收购或停服，你的“第二大脑”可能一夜归零。
- **另一边是开源自托管的“胶水地狱”**：模型每月换代，Agent Harness 每季洗牌。我手里有 24 小时跑服务的 Linux 主机、挂着真实登录态和微信的主力 Windows 机、随身便携机和手机，还有录音、日程与未来的穿戴设备——凭什么每换一个开源 Agent，我都要重新配一遍 SSH、Relay、十几个 MCP 和技能目录，还得天天自己盯着哪条同步脚本悄悄挂了、哪个网关又把内存吃爆了？

**AyinOS 不是又一个套壳聊天框，也不是租来的云端员工，而是给易朽的 AI 生态筑一座归自己所有的常青底座**：

- **把模型和 Harness 降级为可随时热换的“耗材”**：会话主权归微内核持有，而不是锁死在某个第三方 CLI 里；任务跑到一半发现当前模型不够用或想切编码工具，原地无损热切，不再重开上下文。
- **脑手跨机分离，全网一处配置**：服务器做大脑，主力桌面做手脚——跑在 Linux 服务器上的强模型任务，经 `AyinLink` 私有加密网直接调用你 Windows 本机已登录的浏览器和 Computer Use；换到便携二号机开发时，连上唯一 Hub 即可直调服务器环境、记忆与全部技能，零重复配置。
- **感知你所感知，且主权永远在你手里**：用足够高的通用感知事件源抽象，接住微信、录音、桌面操作乃至未来的智能眼镜与穿戴设备；原始归档不可篡改，你的人工纠错永远高于模型推断，高敏数据绝不静默出境。
- **分权参谋层，而非单一黑盒大管家**：把交互层做成多个轻量声明式 `Envoy` 身份——日常有极简静默的总控，飞书群里有可随时召唤的“Ayin 智囊团”，拉进多人团队群时则派生硬隔离作用域的专派个体，对外协作绝不串染私人生活与密钥。
- **带外免疫系统（像服务器 BMC 一样自维护）**：全网报错、采集漂移和每一次被迫人工救火，都会带唯一 `trace_id` 流入全局状态面，唤醒物理故障域隔离的带外维护层（秒级无 LLM 反射弧 → 演进分诊台与重大变更精简双角色对抗复审 → 锁定版本的 `ayin-forge` 工蜂与不可变评测核）完成修补、评测与灰度回滚，并持续以黑盒协议自动吸纳新开源生态；底层网络与逃生通道则钉死在零向上依赖的 `AyinLink`（Ring-0）。

---

## 项目演化时间线

AyinOS 不是凭空拍脑袋画出来的蓝图，而是从过去半年多真实踩坑、长出几十个自研部件后，下决心做的一次系统性归拢与重构：

| 时间 | 阶段 | 真实落地的探索与积木 |
|---|---|---|
| **2026.12.08** | **v0.2.1 实时聊天接线** | 飞书和嵌入 Cockpit 可通过 Sentinel 接入 DeepSeek 官方流，生产入口支持 Access 所有者会话。开发验收使用回环服务。[配置与信任边界](apps/cockpit/README.md#v021-实时聊天与生产入口) |
| **2026.12.08** | **v0.2 Sprint 4 S1 委托** | 用户级 systemd 单元可将守护进程放入 `daemon`，将 S1 租约放入同级 `leases`。真实内核已验证原子入组、清空与回收。[模板与验收](docs/project/status.md#sprint-4-s1-cgroup-v2) |
| **2026.12.08** | **v0.2 Sprint 3 第二轮加固** | 灰度晋级要求 Axis 步骤已结算。跨空间 L2 决定仅写审批账本。隔离飞书测试覆盖重启后补发按钮及不确定回执对账。[九项 P1 与联调边界](docs/project/status.md#v02-sprint-3-hardening-pass-2) |
| **2026.12.08** | **v0.2 Sprint 3C 端到端集成** | 已在隔离实例验证嵌入式 Cockpit 的实时事件与撤权、飞书 ACK 后的任务重放、绑定 Axis 等待门的审批，以及依据持久灰度组遥测的策略晋级及回滚。[验收与部署边界](docs/project/status.md#v02-sprint-3c-integration) |
| **2026.12.08** | **v0.2 Sprint 1C 本地装配** | `ayinosd` 已装配 Axis、Strata 双库、Lens 和 Vessel。Cockpit 与逐 Run 预览分别绑定回环端口 8780、8781，`ayinos` 可检查实例配置与健康。运行边界见[项目进度](docs/project/status.md#v02-sprint-1c-assembly)。 |
| **2026.05** | **萌芽与个人助手初探** | 在 `ayin-server` 部署 Hermes Agent、飞书/微信/QQ 通道、各类独立技能与早期多端桥接，开始高频用 IM 驱动个人 AI 处理日常琐事。 |
| **2026.08 – 10** | **记忆、多 Agent 与全机秩序化** | 引入 MemOS 记忆栈与 Wemux 多 Agent 协作；`10.15` 落地 `AyinServer` 全机文件系统拓扑 SOP（`/srv/ops`）及每日 Restic + 夸克异地加密备份；开展记忆腐烂系统性排查（`hermes-memory-rot-test`）。 |
| **2026.10 – 11** | **多路专项实战造轮子** | 陆续跑通多块关键拼图：`ayin-magic`（双 PC 讯飞录音去重归档 + 版本绑定人工纠错 + 课程/日历闭环）、`ayin-control-core`（事务级控制核，257/257 隔离验证）、`ayin-autoloop`（事件溯源原型）、`ayin-wechat`（152 万条全账号微信归档）、`ayin-paseo`（多 Harness 调度试点）、`/srv/dsh-bridge`（只读白名单操作面雏形）与 EasyTier 私网组网。 |
| **2026.11.30** | **Ring-0 网络底座独立分仓** | 正式立项 [AyinLink](/home/ayin/Current_Works/AyinLink)，剥离任务态，专注 EasyTier 组网、严格新加坡出口池（fail-closed）与看门狗自动回滚，完成 `ayin-server` 真机切换。 |
| **2026.12.07** | **AyinOS 正式立项（Phase 0 → 0.5）** | 建立 `/home/ayin/Current_Works/AyinOS` 唯一开发入口，固化核心纪律与 `ADR-0001 ~ 0004`；完成三项宿主机全量只读实证审计（控制面解耦 / 记忆与观测 / 全域资产图）与前沿调研，收敛出 V3 架构草案，准备进入散落组件归拢与协议冻结阶段。 |

---

## 仓库定位与双视图导航（给人看 vs 给 Agent 读）

本仓库 `/home/ayin/Current_Works/AyinOS` 是 **AyinOS 的唯一正式立项、架构设计、工程规范、协议契约与代码开发入口**。仓内文件按受众严格分为**双视图拓扑**（同源投影、零冲突）：

### 给人审阅与批注决策（Owner & Architect Decision View）

去噪但不降维——保留全部真实成熟度、服务/端口/路径、定量资源基线与方案代价，供总架构师直接批注拍板：

- **系统主人决策总览（原初设计 vs v0.1 实做矩阵与漂移复盘）**：[docs/guide/README.md](docs/guide/README.md)
- **v0.2 回正与核心架构决策批注单（D1–D6）**：[docs/guide/v0.2-realignment-decisions.md](docs/guide/v0.2-realignment-decisions.md)
- **Wave 0–W5 宿主机实名维护与迁移决策单**：[docs/guide/wave0-confirmations.md](docs/guide/wave0-confirmations.md)
- **飞书测试租户与 v0.2 工程接入前置单**：[docs/guide/feishu-setup-guide.md](docs/guide/feishu-setup-guide.md)
- **项目立项章程（初衷与边界）**：[docs/project/charter.md](docs/project/charter.md)

### 给 Agent 读（工程与施工真相视图）

完整暴露底层复杂度、协议边界、真实宿主机数据与施工门禁，供规划、编码与审计 Agent 精准对齐：

- **施工纪律、降熵规范与双视图规则**：[AGENTS.md](AGENTS.md)
- **当前进度与唯一交接真相源**：[docs/project/status.md](docs/project/status.md)
- **真实硬件与现役环境基线（脱敏）**：[docs/project/environment-baseline.md](docs/project/environment-baseline.md)
- **架构总纲（V3 · 三张清晰拓扑图）**：[docs/architecture/overview.md](docs/architecture/overview.md)
- **现役资产收敛矩阵**：[docs/architecture/consolidation-map.md](docs/architecture/consolidation-map.md)
- **远期战略构想与预留边界**：[docs/architecture/strategic-horizons.md](docs/architecture/strategic-horizons.md)
- **施工域划分、`ayin-forge` 脚手架与文档保鲜规范**：[docs/engineering/work-domains-and-scaffolding.md](docs/engineering/work-domains-and-scaffolding.md)
- **第一期施工计划（Checkpoint v0.1）**：[docs/engineering/checkpoint-v0.1-plan.md](docs/engineering/checkpoint-v0.1-plan.md)
- **架构决策记录（ADR-0001 ~ 0007）**：[docs/adr/README.md](docs/adr/README.md)
- **Phase 0.5 只读实证审计报告**：[docs/audits/README.md](docs/audits/README.md)
- **专题调研**：[2026 竞品调研](docs/architecture/market-research-2026.md) · [2026 前沿记忆与轻量观测](docs/architecture/memory-and-observability-frontier-2026.md) · [飞书开放平台能力调研](docs/architecture/feishu-platform-capabilities-2026.md)

## 仓库目录归属

| 目录 | 视图归属 | 职责 | 状态 |
|---|---|---|---|
| `docs/guide/` | **Owner Decision View** | 面向系统主人的高密度决策视图：实做成熟度矩阵、设计漂移复盘与可批注决策/维护单 | 现役维护 |
| `docs/project/` | 共享 / Agent | 立项章程、唯一进度交接表（`status.md`）、真实环境基线 | 现役维护 |
| `docs/architecture/` | **Agent View** | V3 架构总纲、现役系统收敛路线图、远期战略边界与前沿技术调研 | 现役维护 |
| `docs/engineering/` | **Agent View** | 六大施工域划分、检查点自治施工脚手架与文档保鲜门禁规范 | 现役维护 |
| `docs/audits/` | **Agent View** | 严格只读、脱敏的宿主机实证审计与对抗式架构复审归档 | 持续归档 |
| `docs/adr/` | **Agent View** | 不可推翻或需显式替代的编号架构决策记录（ADR） | 现役维护 |
| `docs/specs/` | **Agent View** | 核心协议契约、Feature Card 规范与 Ops Surface 接口定义 | 规范起草区 |
| `docs/rfc/` | **Agent View** | 演进分诊台与重大变更对抗复审的痛点提案与决议档案（RFC） | 治理归档区 |
| `registry/` | **Agent View** | 上游开源组件、能力卡与个人资产图的单一事实来源（Git 声明式） | 准备就绪 |
| `packages/` | **Agent View** | 不可变微内核与核心抽象包（`ayin-gate` / `axis` / `chronos` / `vessel` / `strata` / `lens`） | 归拢与协议冻结后落码 |
| `adapters/` | **Agent View** | 外环可进化适配层（Harness 包装、全源采集器、通知通道） | 归拢与协议冻结后落码 |
| `ops/` | **Agent View** | 无 LLM 确定性操作面（`Ops Surface`）与统一编排引擎 `ayin-forge` | 准备落码 |
| `tests/` | **Agent View** | 协议一致性测试集（Conformance Suite）与回归评测集（Eval Suite） | 规范先行 |

## 关联独立仓（保持分仓演进）

- **Ring-0 网络与出口底座**：`/home/ayin/Current_Works/AyinLink`（对 AyinOS 保持零向上依赖）
- **Windows 桌面连接器**：`/home/ayin/Current_Works/Hermesrelay`（`AYin-Z/Ayin-Relay`）
- **现役全源采集器**：`/home/ayin/Current_Works/ayin-wechat`、`/home/ayin/Current_Works/ayin-magic`
- **历史控制面原型（待归拢收编）**：`/home/ayin/Current_Works/coworking/ayin-control-core`
- **宿主机全机治理入口**：`/srv/ops`
