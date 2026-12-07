# ADR 0007: 自研微内核技术栈、飞书混合多身份与「演进分诊台 + 重大变更对抗复审」

- **状态**：`Accepted`（飞书混合多身份与 L2 混合治理已拍板；微内核语言栈、存储与 `ayin-forge` 底层工程细则进入 GPTAstra 对抗复审）
- **决策日期**：2026-12-07
- **关联决策与依据**：承接 [ADR-0003](0003-control-plane-consolidation-and-hermes-decoupling.md) 与 `OD-05`；依据 [feishu-platform-capabilities-2026.md](../architecture/feishu-platform-capabilities-2026.md)、[overview.md](../architecture/overview.md) 与 [work-domains-and-scaffolding.md](../engineering/work-domains-and-scaffolding.md)

## 1. 背景与问题

确定“大刀阔斧自研/定制 AyinOS 统一控制面与单入口”后，需在进入 `Checkpoint v0.1` 施工前锁定四项基础工程决策：① 微内核、跨机 `ayin-node` 与 `ayin-forge` 的语言与存储栈；② 参谋交互层（`Envoy Council`）在主 IM 飞书上的工程落地形态；③ 将原概念阶段随手命名的“代表大会”做去伪存真收敛；④ 统一开发脚手架与带外蜂群编排引擎。

## 2. 决策内容（已拍板）

1. **核心技术栈与存储选型（面向 45 GiB RAM 减熵 + Linux/Windows 零依赖分发）**：
   - **Go（单一静态二进制层）**：承载不可变微内核守护进程（`ayin-gate` / `ayin-axis` / `ayin-chronos` / `ayin-vessel` / `ayin-lens`）、跨机轻量节点代理 **`ayin-node`**（无缝编译 Linux + Windows 双端，彻底告别 Windows Python venv/文件锁痛点）、带外 **`Ops Surface` CLI** 与统一编排引擎 **`ayin-forge`**。目标常驻内存 **30–60 MiB**；
   - **TypeScript + React（交互与可视化层）**：承载统一 Web 工作台、多维透视运维驾驶舱，以及内嵌进 Antigravity 侧边栏的 **`ayin-forge` MCP App 双图可视化前端**；
   - **Python（外环数据与评测层）**：承载异构采集器桥接（兼容现有 `ayin-wechat` / `ayin-magic`）、离线多模态批处理与黄金评测脚本；
   - **嵌入式 SQLite WAL（核心账本与图存储）**：微内核事务/会话/审批/幂等账本、`ayin-strata` 双时态图与 `ayin-lens` OTel 溯源账本统一采用 **SQLite WAL**（零额外数据库容器、单文件在线热备、接口层保持标准 SQL，未来真达高并发瓶颈时可平滑迁 PostgreSQL）；`ayin-forge` 过程 Trace 账本同样走不入 Git 的本地 `.local-state/forge.db`。

2. **参谋交互层（`Envoy Council`）与飞书主 IM / 日历落地规范**：
   - **通信模式**：全走飞书 **WebSocket 长连接**（覆盖事件与 `card.action.trigger`，零公网暴露），按 **1 万次/月免费底线**做令牌桶限流、零高频轮询与 300–500ms 流式合批；
   - **低噪三件套**：话题格式群（一任务一 `thread_id` 绑定规范会话，免 `@` 续聊）+ 单张 CardKit v1 流式原地刷新卡（收尾关 `streaming_mode: false` 再挂 L1/L2 按钮）+ 表情 Reactions 微回执；
   - **混合多身份方案**：3–4 个常驻核心身份用独立自建应用（独立头像与 `@`），长尾身份走动态卡片 Header；**严禁使用飞书 Bot-to-Bot 事件驱动编排**，所有参谋轮次与预算锁均在 `ayin-axis` 服务端完成；外派团队群强制使用经实名认证开启「对外共享」的独立最小权限 App；
   - **主动日程与协作面**：以应用身份创建专用共享辅助日历 **`[Ayin 拟定]`** 承载 L1 排期（冲突检测强制合并主日历 `freebusy/list` + 辅助日历增量事件），配合飞书任务 v2（碎片待办）、多维表格（仅作可视化投影，写并发=1）与云文档（长报告/Diff 溢出，剥离表格 `merge_info`）。

3. **L2 治理抽象升级：取消“代表大会”，确立「演进分诊台 + 重大变更精简双角色对抗复审（Hybrid Triage & Adversarial Review）」**：
   - **取消拟人化“全员代表投票”**：节点与采集器是信号源而非政治代表，日常不做多 LLM 模拟开会；
   - **常规路径（演进分诊台 / Evolution Triage）**：四类客观信号源（人类直提最高权 > `ayin-lens` 报错/痛点聚类 > 上游供应链变更 > 前沿情报雷达）汇入统一 `Pain & Proposal Ledger`，经确定性权重去重排序 + 单一归并器产出限额 Top-N 唯一 RFC；低风险外环修补直接入工蜂队列；
   - **高风险路径（重大变更精简双角色对抗复审）**：凡涉及不可变内核契约、权限/隐私边界、重大架构改版或跨模块破坏性变更的 RFC，在提交人类拍板前**强制触发一次精简双角色对抗复审（提案方 vs 独立红队/架构审查模型，如 GPTAstra）**，将致命盲区、正反争议与回滚代价压缩为一页 ELI5 摘要呈报人类定夺，确保日常省钱不废话、大事零盲区。

4. **统一编排基座 `ayin-forge`（开发脚手架 = 带外蜂群基座）**：
   - 借鉴 ARTEX 的双图意图链、无状态事件驱动 Planner、共享依赖 Todolist、单意图 Worktree Worker 与跨 Worker Trace 检索，自建极简纯核 **`ayin-forge`**（不整仓 Fork AGPL-3.0 渗透测试仓库），同一套引擎在开发期接入 Antigravity MCP App 作为并行施工指挥台（AGY = Planner，本机 `codex`/`dsh` = Workers），上线后直接成为 AyinOS 物理隔离的带外维护蜂群底座。

## 3. 备选方案与取舍理由

- **未选全栈 TypeScript/Node 做微内核与 `ayin-node`**：虽与 `ayin-control-core`/`ayin-paseo` 语言一致，但 Windows 节点分发、常驻内存与长周期子进程/PTY 并发稳健度不如 Go 单静态二进制；
- **未选微内核首期直接依赖独立 PostgreSQL 容器**：违背 45 GiB RAM 极简低熵目标，且 SQLite WAL 在个人主权单核场景下性能和备份简洁度显著更优（保留复用 `ayin-control-core` 事务/CAS/预算锁设计逻辑而非绑定其容器）。

## 4. 影响与后续动作

- 拍板后立即更新 `overview.md` 与 `ADR-0002`（附注替换“代表大会”措辞），并按 [Checkpoint v0.1 施工计划](../engineering/checkpoint-v0.1-plan.md) 率先搭建 `ayin-forge` AGY 插件与开发脚手架，接通全自动并行施工。
