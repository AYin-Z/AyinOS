# AyinOS 项目进度与唯一交接状态

> 本文档是 `AyinOS` 的**唯一进度、待拍板清单与跨会话交接真相源**。所有状态更新直接维护本文件，禁止另建平行状态报告。

- **最后更新**：2026-12-07（Asia/Shanghai）
- **当前阶段**：`Phase 0 · 立项与架构总纲收敛`（尚未进入内核编码与现役服务切流）
- **开发入口**：`/home/ayin/Current_Works/AyinOS`（`main` 分支）
- **生产部署**：`null`（无新增常驻服务，未改动任何现役生产服务）

---

## 1. 已完成里程碑

- [x] **M0.1 概念架构基线（V2.1）**：完成五平面分层、双形态节点、可维护操作面与工蜂解耦、民主集中制代表大会、时间流引擎、上游注册表与 Feature Card 概念设计。
- [x] **M0.2 Ring-0 边界审视**：确立 `AyinLink` 作为零向上依赖底座的定位及四个待预留接口边界（节点角色正交化、命名出口策略池、CLI 运维原语替代独立 Web UI、纳入上游注册表）。
- [x] **M0.3 2026 社区与商业竞品调研**：完成六大赛道全景扫描，明确优先兼容 ACP/MCP/A2A、吸收 Sentinel 替身凭据边界与写时溯源门禁、黑盒纳管成熟采集能力等反哺建议。
- [x] **M0.4 真实环境盘点与现实校准**：完成 `ayin-server` 硬件/内存/显存水位、多端设备网与现役 53 user services / 19 containers 资产映射。
- [x] **M0.5 正式立项与唯一工作区落盘**：建立 `/home/ayin/Current_Works/AyinOS` 独立 Git 仓、施工纪律 `AGENTS.md`、初始 ADR（`0001`、`0002`）与 `/srv/ops` 登记。

---

## 2. 当前待拍板架构决策（Open Decisions）

以下 4 项为进入 **Phase 1（V3 现实落地架构图 + 核心协议 Specs + 最小闭环 MVP）** 前必须由用户拍板的核心取舍；拍板后逐项转为编号 `ADR`：

| 编号 | 决策主题 | 核心选项 / 权衡焦点 | 状态 |
|---|---|---|---|
| **OD-01** | **现役四套控制面收口**（`ayin-paseo` / `hermes-gateway` / `ayin-control & autoloop` / `wemux`） | A. 以 `Paseo` 承接工程侧多 Harness 统一交互与移动控制，外包一层旁路秘书 + 统一通知网关 + 从 `ayin-control` 抽取极薄确定性状态/账本内核；<br>B. 自研统一入口壳层，将 `Paseo` 也降级为后端执行引擎之一。<br>同时需明确 `hermes-gateway`（8 Profile）与 `wemux` 哪些保留、哪些进入收敛退役队列。 | `待拍板` |
| **OD-02** | **记忆层与可观测性瘦身**（`MemOS` & `Langfuse`） | 在 45 GiB RAM 红线下：<br>A. 保留现役 `MemOS`（Neo4j + Qdrant + Redis + Dream）并加资源上限与契约护栏；<br>B. 逐步轻量化为“不可变原始事件湖（SQLite/PG）+ 向量检索 + 明文可审计 Markdown 核心记忆”，释放 Neo4j 内存。<br>`Langfuse`（ClickHouse 全家桶）同理决定常驻、按需启停或轻量替代。 | `待拍板` |
| **OD-03** | **本地 `Qwen4-35B-A3B` 与 16 GB VRAM 策略** | 当前 `basalt` 单进程占 ~23 GiB RAM + 15 GiB VRAM：<br>A. 24h 常驻作为 Tier-0 隐私与轻量路由底座（前提：先裁剪其他常驻服务释放内存/Swap）；<br>B. 按需拉起/空闲卸载/夜间批处理，白天为 Whisper STT / 训练等任务让出显存与内存。 | `待拍板` |
| **OD-04** | **V1 多节点主从与离线自治边界** | A. V1 采用“`ayin-server` 唯一权威主核（Primary Full Node）+ `ayin-win1`/`ayin-win2` 本地采集队列与单机 CLI 降级自治”，把复杂的多全功能节点对等选主留到 V2；<br>B. V1 即要求 `ayin-win1` 脱网独立运行完整时间流与多 Agent 调度。 | `待拍板` |

---

## 3. 下一阶段路线（Phase 1 草案）

1. 完成 **OD-01 ~ OD-04** 拍板，产出 `ADR-0003` ~ `ADR-0006`。
2. 基于拍板结果冻结 **AyinOS V3 现实落地架构图** 与 **现役服务分批收敛/退役计划**（压降 `ayin-server` Swap 与常驻内存）。
3. 在 `docs/specs/` 落盘五份核心契约规范：
   - `harness-adapter-protocol.md`（优先兼容 ACP/MCP）
   - `node-capability-manifest.md`（对接 `ayinlink inspect --json`）
   - `ingestion-event-schema.md`（统一 `ayin-wechat`、`ayin-magic` 及未来采集器）
   - `ops-surface-primitives.md`（从 `/srv/ops` 与 `/srv/dsh-bridge` 抽离的无 LLM 原语清单）
   - `upstream-registry-schema.md`（Feature Card + 协议一致性测试套规范）
4. 启动最小闭环 MVP（不重造轮子，优先打通单入口 + 首个 Ops Surface 原语集 + 真实内存减熵）。

---

## 4. 风险与现场阻断提示

- **高优先级现场隐患**：截至 2026-12-07 观测，`ayin-server` 内存已用 33 GiB / 45 GiB，**Swap 已用 15 GiB / 15 GiB（剩余 742 MiB）**。在开启任何新常驻服务前，必须优先评估并治理内存与 Swap 压力。
- **跨项目并行提醒**：`AyinLink` 当前停在 P1 Step 3C（`ayin-win1` 模式 A 零打扰准备），其后续施工继续在 `/home/ayin/Current_Works/AyinLink` 推进，不受本仓架构讨论阻塞。
