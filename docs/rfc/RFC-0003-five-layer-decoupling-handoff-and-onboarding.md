# RFC-0003：五层正交解耦、分层沙箱、双向热切与外部 Agent 纳新

- **状态**：`Revised Draft (v2)`（已吸收首轮批注：新增分层沙箱架构 S0–S3、双向接管解耦 `ayinos run/attach/adopt`、修正 `AyinLink` 全能智能路由定位、锁定 MCP Gateway 与热切对账规则）
- **日期**：2026-12-08
- **关联共识**：`Q4`（双物理执行形态）、`Q7`（五层解耦 + 统一本机 MCP Gateway + 单源声明式 Skill）、`Q8`（双轨热切 + Token 吊销）、`Q9`（纵向 MCP × 横向 A2A）、ARTEX 实战压测（双向桥接 + 供应链纳新管线）
- **前置依赖**：[RFC-0001 (v2)](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002 (v2)](RFC-0002-multi-orchestration-and-self-evolution.md)

---

## 1. 设计目标：把一切异构模型、工具与 Agent 降级为可热换外设

当前宿主机最核心的架构债是**配置、凭据与状态多点复制**：Codex、DSH、Claude Code、Hermes、Paseo 各自维护一份 MCP 列表、技能目录、明文 API Key 和私有会话文件（导致 5 个 stdio MCP 被重复拉起吃 308 MiB、换工具就重开上下文、229 个本地脏补丁无法升级）。

本 RFC 在 `ayin-vessel` 层确立**五层正交解耦模型**、**四档分层沙箱架构**、**双向接管与双轨无损热切**，以及 **外部功能性 Agent（如 ARTEX）双向吸纳与二开管线**。

---

## 2. 五层正交解耦架构（Q7）

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ Layer 1 · Model & Sentinel 代理层（本机 127.0.0.1，零明文密钥下发）          │
│   逻辑路由名 → Provider/Model + 流动民主权重 + GPU 租约 + AyinLink 智能出口  │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 2 · 统一本机 MCP Gateway（Streamable HTTP over 127.0.0.1，已锁定）    │
│   聚合 strata / blackboard / ops / win1-desktop / feishu / calendar        │
│   按单次 Step 短期 ScopedToken(jti) 服务端动态过滤可见工具与数据作用域       │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 3 · 声明式知识与多常驻身份层（registry/ 单源托管，Ring-2 可进化）      │
│   • registry/skills/*.md   纯声明式 SOP + 触发元信息 + 依赖 MCP 声明        │
│   • registry/envoys/*.yaml 4 个个人常驻身份 + v0.3 外派外部群硬隔离身份     │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 4 · Plugin 扩展边界（严禁外部插件绕过 Gateway 直连核心 SQLite）        │
│   • 平台扩展：Strategy / 频道 Adapter / HarnessAdapter / MemoryProjector    │
│   • 外部原生插件：仅在各自沙箱内作黑盒工具运行，严禁直连 axis.db/strata.db   │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 5 · 薄 Harness & A2A Adapter 层（无状态可替换执行壳，支持双向接管）    │
│   • 本地轻循环：InProcessThinRunner（Go 协程直调 L1 + L2）                   │
│   • 本地重 Harness：Codex / DSH / Claude / Hermes-ACP 薄包装                 │
│   • 横向黑盒 Agent：A2A Adapter（ARTEX / 开源专业 Agent / 未来联邦实例）     │
└────────────────────────────────────────────────────────────────────────────┘
```

### 2.1 Layer 1：Sentinel 本地模型与凭据代理（消费 `AyinLink` 智能多域路由）
- 监听 `127.0.0.1`（或 Unix Domain Socket），暴露标准 OpenAI Responses/Chat Completions 与 Anthropic Messages 兼容接口；
- **零明文密钥铁律**：真实 API Key 仅存宿主机受限目录 `/srv/data/ayinos/secrets/`（`0600`）并只加载进 Sentinel 内存；任何托管执行器只拿短期 `ScopedToken`（绑定 `step_id + run_id + budget_limit + model_route`）；
- **消费 `AyinLink` 全能路由底座（已按批注校准）**：Sentinel 不把流量硬编码写死成单一地区，而是按供应商/目标服务的逻辑出口策略（`smart_auto` 智能分流 / `cn_direct` 国内直连 / `sg_strict` 高纯净海外 IP 严格池 / `campus_atrust` 校网隧道）路由至本机 `AyinLink`（详见 [RFC-0004](RFC-0004-ayinlink-ring0-and-cross-node.md)）；所有调用费用与延迟实时记入 `matters.budget_spent` 与 `lens.db`。

### 2.2 Layer 2：统一本机 MCP Gateway（已锁定协议）
- 取代多套重复 stdio MCP 子进程：全宿主机内部能力统一注册到 `ayinosd` 内嵌的 **MCP Gateway**，主传输采用 **MCP Streamable HTTP over `127.0.0.1`**（带 `Authorization: Bearer <ScopedToken>`），对仅支持 stdio 的老旧客户端配 20 行极轻 stdio-to-HTTP 转发器；
- **服务端动态裁剪**：客户端查 `tools/list` 时仅见 `PolicyFloor.AllowedMCPTools` 子集；`tools/call` 实时校验作用域与 Token 吊销态（吊销后毫秒级 `401`）。

### 2.3 Layer 3：声明式 Skill 与多常驻 Envoy 单源物化
- **Skill（`registry/skills/<id>/SKILL.md`）**：纯声明式 Markdown + YAML Frontmatter，启动 `Step` 时按意图筛选 `1–5` 条动态物化至隔离运行目录，结束即删，绝不污染宿主机全局 `~/.codex` / `~/.dsh` / `~/.hermes`；
- **多常驻 Envoy（`registry/envoys/<id>.yaml`）**：
  - **v0.2 首批 4 个个人常驻身份**：**秘书/总控**、**项目经理**、**架构师**、**老师**（零独立重进程，共用 `ayinosd` 与黑板）；
  - **v0.3 外派硬隔离 Envoy**（专用于有外部同学/同事/合作方的多人飞书群）：独立最小权限飞书 App + `trust_zone = external_group`，物理隔离你的个人记忆、私密对话与宿主机权限，防止外部群内一句话 Prompt 注入套出私人数据。

### 2.4 Layer 4：Plugin 边界硬切割
- **为什么外部原生插件严禁直连 `axis.db` / `strata.db`？** 防止重演旧宿主机 `dsh-memos-plugin`、Claude 旧脚本硬编码直连 Neo4j `:7474` 导致一改底层 schema 全机 15 个调用方一起崩的历史债。外部 Harness 自带插件（如 IDE 格式化/专用插件）可在其沙箱内照常作为黑盒运行，但所有涉及 AyinOS 核心状态与记忆的读写**必须经统一 MCP Gateway 或事件总线**。

### 2.5 Layer 5：薄 Harness Adapter 与双向接管解耦（批注新增）

```go
type HarnessAdapter interface {
    Kind() string // "in_process" | "codex" | "dsh" | "claude" | "a2a"
    Capabilities() AdapterCapabilities
    Start(ctx context.Context, env DispatchEnvelope) (RunnerHandle, error)
}
```

**双向接管协议（Human ↔ Envoy 完全双向解耦，不再割裂为两套世界）**：
1. **人接管参谋起的 Run（Downstream Takeover）**：参谋派出的 `Run#42` 跑到一半你想亲自上手，执行 `ayinos attach Run#42`（或在 Web 驾驶舱点「我来接管」）→ 走标准检查点交接吊销旧 AI Token，把同一个 Worktree、黑板上下文与你的个人交互式终端/Codex 直接交到你手里，结束后写回 `human_override`；
2. **参谋接管人手起的工作（Upstream Adoption）**：你自己直接拉起的工作——无论是通过轻量包装 `ayinos run codex` 启动（原生享受 Sentinel 计费 + MCP Gateway + 留痕），还是在任意本地目录临时执行 `ayinos adopt . --to architect`——干到一半不想自己盯时，一键把当前脏树基线、近期命令/对话摘要登记为 `Matter/Run` 交接给架构师或项目经理继续收尾；
3. **带外逃生保留**：当 `ayinosd` 自身宕机维护时，你随时仍可在终端直接裸跑原生 `codex` / `claude` 救火，绝不被控制面锁死。

---

## 3. 分层沙箱架构（Sandbox Architecture · 批注新增核心章节）

Agent 工程里“一刀切全上 Docker”会拖慢高频编码并吃爆 45 GiB 宿主机，“完全不隔离”又会把 `~/.ssh`、`.env`、微信归档和核心库裸露给失控代码或恶意依赖。AyinOS 在 `ayin-server` 采用**四档按风险分级的沙箱矩阵**：

| 沙箱档位 | 适用场景 | 底层 Linux 隔离机制 | 文件系统可见性 | 网络与资源护栏 | 启动开销 |
|---|---|---|---|---|---|
| **Tier S0 · 进程内只读** | `InProcessThinRunner`（参谋日常对话、智囊团发言、摘要） | 同进程受限 Go 协程（无 Shell 执行原语） | 零本地文件系统写权限；仅经 MCP Gateway 只读受权数据 | 仅直连本机 Sentinel + 内存 MCP Gateway；受活性超时与预算限制 | `< 1ms` |
| **Tier S1 · 轻量工作树沙箱**（日常编码主力） | Codex / DSH / Claude 在隔离 Git Worktree 写代码、跑单测 | **`bubblewrap (bwrap)`（User + Mount + PID Namespace）+ `cgroups v2` 切片 + 独立 `PGID`** | 系统只读（`/usr`, `/lib`, 工具链）；**仅读写挂载本次 Worktree + `/tmp/ayinos-run/<step_id>` + 构建缓存**；**物理隐藏** `~/.ssh`、`/srv/data/ayinos/secrets`、`~/.hermes/.env`、`/srv/data/ayin-wechat`、`axis.db`、`strata.db` | 受控回环代理：默认仅通 `127.0.0.1` Sentinel 与 MCP Gateway（需拉依赖时按策略显式授权出口）；`cgroups v2` 设 `MemoryHigh / MemoryMax`（如 `6 GiB`）与 `PidsMax` 防编译打爆宿主机 OOM | **`< 15ms`**，零镜像膨胀 |
| **Tier S2 · 强隔离无网/受限容器** | 陌生外部仓库体检（如 ARTEX）、未知 `npm/pip` 构建、外部 Agent Conformance 实测、不可信脚本执行 | **Rootless Docker / Podman 容器**（`--cap-drop=ALL`, `--security-opt=no-new-privileges`, `--read-only` 根文件系统） | 仅挂临时可丢弃卷，宿主机目录零可见 | 体检阶段强制 **`--network=none`**；实测阶段仅开放最小白名单；强制 `--memory` / `--cpus` / `--pids-limit` 硬限，跑完即 `--rm` 销毁 | `~0.5–2s` |
| **Tier S3 · 宿主机受控操作面** | 启停 systemd、清理磁盘、执行备份校验、切换 release（Wave 0 / 灰度发布） | **严禁给任何 Agent 沙箱开 `sudo` 或挂 `docker.sock`** | 仅由无 LLM 确定性 **`Ops Surface`**（继承 `/srv/dsh-bridge` 白名单原语 + `shell=False` + `realpath` 校验 + 强制脱敏）执行 | 固定动作白名单 + L2/Ring-0 审批回执 + 自动回滚保险丝 | 按操作 |

> **关键不变量**：`Tier S1` 与 `Tier S2` 沙箱均从**操作系统命名空间层面**让 Agent 看不到真实 API Key、SSH 私钥、微信原文与 `axis.db`/`strata.db` 文件——即便模型遭遇最恶劣的间接 Prompt 注入尝试 `cat ~/.hermes/.env` 或 `sqlite3 axis.db`，在 OS 层直接返回 `ENOENT`。

---

## 4. 双轨无损热切状态机（Q8 · 已锁定在途对账原则）

1. **轻会话轮次级秒切模型（`InProcessThinRunner`）**：规范消息流由 `ayin-axis` 持有，任意两轮间更改 `model_route`，下一轮经 Sentinel 直接切模型。
2. **重 Harness 检查点级无损热切（Codex ↔ DSH ↔ Claude ↔ ARTEX ↔ 人类终端）**：复用 [packages/axis/handoff.go](../../packages/axis/handoff.go) 4 态机：
   - **`BeginHandoff`**：服务端毫秒级吊销旧 `ScopedToken` → 通知旧 Runner 停稳（5s 兜底 `-PGID SIGKILL`）；
   - **`InventoryHandoff`**：扫描同一 Worktree 脏文件精确 SHA-256（含 `human.worktree_delta`）；**若存在 `actions.state='unknown'` 外部写入，强制先对账收口才放行切换（已锁定）**；旧阶段摘要写黑板；
   - **`RevokeHandoff`**：事务递增 `writer_epoch`（拒绝一切旧纪元迟到回调）；
   - **`TakeOver`**：0-LLM 拼装含 `human_override`、脏文件清单与黑板句柄的交接包，冷启目标 Harness（或交由人类终端）接管同一 Worktree。

---

## 5. 横向 A2A 协议与外部功能性 Agent（如 ARTEX）双向吸纳及二开管线（Q9）

### 5.1 协议分工红线
- **内部多 Agent 协作**：Go 原生 6 原语 + 黑板句柄；
- **纵向工具/数据源**：统一本机 MCP Gateway（Streamable HTTP over `127.0.0.1`）；
- **横向黑盒/外域智能体**（过渡期现役 Hermes、开源完整功能性 Agent 如 ARTEX、未来联邦实例）：标准 **A2A Adapter** + `registry/agents/<name>.yaml` 能力卡。

### 5.2 外部功能性 Agent 的「双向桥接」与 4 步纳新二开管线

```text
         上行委派：ayin-axis ──(A2A / 薄 Runner Adapter)──→ [ARTEX 独立进程 (127.0.0.1)]
                                                                   │
         下行接管：←──(Sentinel 模型代理：无明文 Key + 智能出口)────┤
                  ←──(统一本机 MCP Gateway：按 Run 短期 Token)─────┘
```

1. **Step 1 · Tier S2 零信任无网沙箱体检**：浅克隆核查开源 License（如 AGPL 传染边界）、RAM/盘预算、协议面与外发遥测，报告落黑板；
2. **Step 2 · 纳管定级与 L2 部署确认**：遵循 `L1 双向黑盒 > L2 补丁 > L3 独立仓二开`；经你一键批复后按 SOP 落位：源码/二开仓 `/home/ayin/Current_Works/<name>`、运行版 `/srv/apps/<name>/releases/<rev>`、数据 `/srv/data/<name>`，仅绑 `127.0.0.1`，登记 `/srv/ops/inventory/` 与 `registry/agents/`；
3. **Step 3 · 最高法院 Conformance Suite 验收（4 项全绿才启用）**：① 派发与流式事件归一；② 父 Run 取消级联终止子任务且已吊销 Token 被拒；③ 重启回执不重发；④ 越权访问未授权记忆被 MCP Gateway 硬拒；
4. **Step 4 · 独立二开与上游追更闭环**：二开在独立仓隔离 Worktree 推进，每次发版重跑 Conformance Suite 后原子切 release；`ayin-chronos` 低频拉上游新版在 Tier S2 沙箱自动试合二开分支并跑回归，只把变更与冲突简报呈报给你拍板。

---

## 6. v0.2 必建边界 & 待你批注确认的 3 个新增细节点

- **v0.2 必建**：Sentinel 本地代理 + 统一本机 MCP Gateway（Streamable HTTP）+ **Tier S0 & Tier S1（`bwrap` + `cgroups v2`）沙箱** + 单源 `registry/skills/` & 4 个个人常驻 `registry/envoys/` + `InProcessThinRunner` / `codex` / `dsh` 适配器 + 双向接管 CLI（`ayinos run/attach/adopt`）与双轨热切。
- **v0.3+ 预留**：Tier S2 自动化外部仓库纳新管线、横向 A2A 实接（Hermes / ARTEX 等）、外派硬隔离 Envoy。

### 请针对本轮新增内容批注确认：
1. **Tier S1 编码沙箱底座选型**：在 `ayin-server`（Linux 7.0）上日常高频编码采用 **`bubblewrap (bwrap)` + `cgroups v2`**（`<15ms` 启动、物理隐藏 `~/.ssh`/密钥/微信库/核心 DB、防编译 OOM），陌生外部仓库体检与构建才启 **Tier S2 Rootless 容器**；这个分层是否符合你对性能与安全的平衡？
2. **Tier S1 网络默认策略**：日常编码沙箱默认**仅通 `127.0.0.1`（Sentinel + MCP Gateway，离线 `GOPROXY=off` / 本地缓存）**，只有明确声明 `need_package_fetch` 的安装步骤才临时放行经 `AyinLink` 代理拉依赖（防恶意包静默外传代码），是否认可？
3. **双向接管入口**：通过极轻命令 `ayinos run <harness>` / `ayinos attach <run_id>` / `ayinos adopt . --to <envoy>` 实现“你接管参谋 Run”与“参谋接管你直起的工作”双向打通，同时保留原生 `codex`/`claude` 裸跑逃生口，是否符合你的工作流？
