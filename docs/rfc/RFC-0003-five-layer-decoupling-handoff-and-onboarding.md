# RFC-0003：五层正交解耦、统一 MCP Gateway、双轨热切与外部 Agent 双向纳新

- **状态**：`Draft`（Phase 1.5 详细架构设计冻结 · 待系统主人批注）
- **日期**：2026-12-08
- **关联共识**：`Q4`（双物理执行形态）、`Q7`（五层解耦 + 统一本机 MCP Gateway + 单源声明式 Skill）、`Q8`（双轨热切 + Token 吊销）、`Q9`（纵向 MCP × 横向 A2A）、ARTEX 实战压测（双向桥接 + 供应链纳新管线）
- **前置依赖**：[RFC-0001](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002](RFC-0002-multi-orchestration-and-self-evolution.md)

---

## 1. 设计目标：把一切异构模型、工具与 Agent 降级为可热换外设

当前宿主机最核心的架构债是**配置、凭据与状态多点复制**：Codex、DSH、Claude Code、Hermes、Paseo 各自维护一份 MCP 列表、技能目录、明文 API Key 和私有会话文件（导致 5 个 stdio MCP 被重复拉起吃 308 MiB、换工具就重开上下文、229 个本地脏补丁无法升级）。

本 RFC 在 `ayin-vessel` 层确立**五层正交解耦模型**，同时规范 **双轨无损热切** 与 **外部功能性 Agent（如 ARTEX）双向吸纳与二开管线**。

---

## 2. 五层正交解耦架构（Q7）

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ Layer 1 · Model & Sentinel 代理层（本机 127.0.0.1，零明文密钥下发）          │
│   逻辑路由名 → 真实 Provider/Model + 流动民主权重 + GPU 租约 + AyinLink 出口 │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 2 · 统一本机 MCP Gateway（纵向能力单一总线，消灭重复 stdio MCP）       │
│   聚合 strata / blackboard / ops / win1-desktop / feishu / calendar        │
│   按单次 Step 短期 ScopedToken(jti) 服务端动态过滤可见工具与数据作用域       │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 3 · 声明式知识与身份层（registry/ 单源托管，Ring-2 可进化）            │
│   • registry/skills/*.md   纯声明式 SOP + 触发元信息 + 依赖 MCP 声明        │
│   • registry/envoys/*.yaml 多常驻参谋身份（秘书/项目经理/架构师/老师/外派）  │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 4 · Plugin 扩展边界（严格切割两类，禁止越界写核心库）                  │
│   • 平台扩展：Strategy / 频道 Adapter / 记忆投影器（走强类型内部接口）        │
│   • 外部原生插件：降级为 L1 黑盒，严禁直连 axis.db / strata.db               │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 5 · 薄 Harness & A2A Adapter 层（无状态可替换执行壳）                  │
│   • 本地轻循环：InProcessThinRunner（Go 协程直调 L1 + L2）                   │
│   • 本地重 Harness：Codex / DSH / Claude / Hermes-ACP 薄包装                 │
│   • 横向黑盒 Agent：A2A Adapter（ARTEX / 开源专业 Agent / 未来联邦实例）     │
└────────────────────────────────────────────────────────────────────────────┘
```

### 2.1 Layer 1：Sentinel 本地模型与凭据代理
- 监听 `127.0.0.1`（或 Unix Domain Socket），暴露标准 OpenAI Responses/Chat Completions 与 Anthropic Messages 兼容接口；
- **零明文密钥铁律**：真实 API Key 仅存宿主机受限目录 `/srv/data/ayinos/secrets/`（`0600`）并只加载进 Sentinel 内存；任何子进程（Codex / DSH / ARTEX）只拿到短期 `ScopedToken`（绑定 `step_id + run_id + budget_limit + model_route`）；
- **出口与计费收口**：所有海外模型请求强制经 `AyinLink` 的 `SG-Agent-Pool`（fail-closed）；每次响应实时扣减 `matters.budget_spent` 并向 `lens.db` 写 token/latency 遥测；本地大模型请求前先向 `axis` 申请 `gpu:vram0` 独占租约。

### 2.2 Layer 2：统一本机 MCP Gateway（按 Run 短期 Token 鉴权过滤）
- 取代“每个 Harness 各自配 10 个 stdio MCP”的旧模式——全宿主机内部能力统一注册到 `ayinosd` 内嵌的 **MCP Gateway**（Streamable HTTP / SSE over `127.0.0.1`）：
  - `blackboard.*`（`read` / `write_summary`）
  - `strata.*`（`search` / `get_event` / `correct`，强制按 `TrustZone` 隔离）
  - `axis.*`（只读前台仅见 `spawn_run` / `status`，直操或编排器按需开放）
  - `ops.*`（对接 `/srv/dsh-bridge` 同款 L1 白名单只读诊断原语）
  - `desktop.*`（经 L1 包装后的 `Hermesrelay` / 未来 `ayin-node` 调 `ayin-win1`）
- **服务端强制裁剪（防 Prompt 注入越权）**：外部 Harness 启动时只需配置 **这 1 个本地 MCP URL + `Authorization: Bearer <ScopedToken>`**。客户端调用 `tools/list` 时，Gateway 根据 Token 绑定的 `PolicyFloor.AllowedMCPTools` 只返回允许的工具子集；调用 `tools/call` 时二次校验参数作用域与 `Token` 是否已吊销（吊销后毫秒级返回 `401`）。

### 2.3 Layer 3：声明式 Skill 与多常驻 Envoy 单源物化
- **Skill 规范（`registry/skills/<id>/SKILL.md`）**：纯 Markdown + YAML Frontmatter（`id`, `triggers`, `required_mcp_tools`, `ring: ring2`, `version`），与任何特定 Harness 语法解耦；
- **启动期按需物化**：`SubprocessHarnessRunner` 拉起某个 `Step` 前，创建临时运行目录 `/tmp/ayinos-run/<step_id>/`，按意图筛选 `1–5` 条相关 Skill 渲染为目标 Harness 原生可读的指令文件（如 Codex 的 `AGENTS.md` / DSH 的系统指令 / Claude 的 `CLAUDE.md`），连同只含 1 个本地 MCP 端点的临时配置一起挂载；**Step 结束立即销毁临时目录，绝不污染宿主机 `~/.codex` / `~/.dsh` / `~/.hermes` 全局配置**；
- **多常驻 Envoy 配置（`registry/envoys/<id>.yaml`）**：每份仅几十行声明式 YAML（`id`, `role_name`, `feishu_app_ref`, `system_persona`, `default_model_route`, `default_skills`, `trust_zone`, `memory_spaces`），供秘书、项目经理、架构师、老师、外派隔离个体共用同一内核。

### 2.4 Layer 4：Plugin 边界硬切割
- **平台内扩展点（First-Class）**：仅开放 4 个受控接口——`OrchestrationStrategy`（RFC-0002）、`IngressChannel`（飞书/Web）、`HarnessAdapter`（Codex/DSH/A2A）、`MemoryProjector`（WeChat/Magic）；
- **外部 Harness 自带插件（Untrusted Blackbox）**：如外部工具自带插件体系，仅允许在其沙箱内运行，**物理禁止直接读写 `axis.db` / `strata.db` / `lens.db`**，所有状态必须经 MCP Gateway 或 `ExecutionEvent` 走正规契约。

### 2.5 Layer 5：薄 Harness Adapter 统一接口

```go
type HarnessAdapter interface {
    Kind() string // "in_process" | "codex" | "dsh" | "claude" | "a2a"
    Capabilities() AdapterCapabilities // 支持流式、工作树、交互审批、取消等
    Start(ctx context.Context, env DispatchEnvelope) (RunnerHandle, error)
}

type RunnerHandle interface {
    Events() <-chan ExecutionEvent // 归一化 7 种 NDJSON 事件 (RFC-0001 §6.2)
    Cancel(ctx context.Context, reason string) error
    Wait() (TerminalResult, error)
}
```

---

## 3. 双轨热切协议状态机（Q8 · 绝不逆向翻译厂商私有 Session）

### 3.1 轨道 A：轻会话轮次级秒切模型（`InProcessThinRunner`）
- 适用于参谋层日常对话与智囊团讨论；规范消息历史直接归 `ayin-axis` 持有；
- 任意两轮之间更改 `model_route`（由人类在驾驶舱/命令切换，或由流动民主权重/故障升格自动切换），下一轮发往 Sentinel 即刻切至新模型/供应商，零冷启动、零历史格式转换。

### 3.2 轨道 B：重 Harness 检查点级无损热切（Codex ↔ DSH ↔ Claude ↔ ARTEX）

直接复用既有 [packages/axis/handoff.go](../../packages/axis/handoff.go) 的 4 态机，并绑定 Token 吊销与工作树校验：

```text
[RUNNING on Codex (epoch=1)]
     │  触发：人类驾驶舱点“热切到 DSH” / 连续失败 2 次自动升格 / 预算或模型限流
     ▼
1. BeginHandoff(run_id, from="codex", to="dsh")
     │  • 立即在服务端吊销旧 Step 的 ScopedToken(jti)（防旧进程幽灵写入！）
     │  • 通知旧 RunnerHandle.Cancel()（优雅停稳在途工具 → 5s 兜底 -PGID SIGKILL）
     ▼
2. InventoryHandoff(dirty_files_sha256, open_actions, last_checkpoint_summary)
     │  • 扫描同一 Worktree 的 git status 与脏文件精确 SHA-256（含人类手改 human.worktree_delta）
     │  • 检查 actions WHERE state='unknown'：若有未决外部副作用，先完成对账才放行交接
     │  • 把旧 Harness 的最后阶段摘要写入黑板（<=800字 + 完整日志句柄）
     ▼
3. RevokeHandoff(revocation_receipt) & writer_epoch += 1 (epoch=2)
     │  • 在 axis.db 事务化写死新纪元 epoch=2（旧 epoch=1 的一切迟到回调全部硬拒）
     ▼
4. TakeOver → DispatchStep(runner="dsh", same_worktree, fresh_scoped_token, ContextPack[Tier1..3])
     │  • 0-LLM 拼装交接包（含目标 + human_override + 脏文件清单 + 黑板摘要与句柄）
     │  • 冷启新 Harness 接管同一 Worktree 续跑
```

> **为什么绝不做“厂商私有 Session 翻译器”？** 各家 CLI 的私有 transcript、工具调用 JSON 与加密推理块（reasoning/thought signatures）每次升级都会破坏翻译器；基于黑板句柄 + 工作树精确哈希 + Token 吊销的检查点交接对任何现役和未来 Harness 100% 通用且永不双写。

---

## 4. 横向 A2A 协议与外部功能性 Agent（如 ARTEX）双向吸纳及二开管线（Q9）

### 4.1 协议分工红线
- **内部多 Agent 协作**：走 Go 原生 6 原语 + 黑板句柄（强事务、零 HTTP 税）；
- **纵向工具/数据源**：走统一本机 MCP Gateway；
- **横向黑盒/外域智能体**（过渡期现役 Hermes、开源完整功能性 Agent 如 ARTEX、未来跨 AyinOS 实例联邦）：走标准 **A2A（Agent-to-Agent）Adapter**，其 `Agent Card` 直接沉淀为 `registry/agents/<name>.yaml` 能力卡。

### 4.2 外部功能性 Agent 的「双向桥接」架构（避免吸纳成信息孤岛）

把一个外部开源 Agent（如 ARTEX）真正吸纳为 AyinOS 的“手脚”，不能只做单向调用，必须打通**双向桥接**：

```text
         上行委派：ayin-axis ──(A2A / 薄 Runner Adapter)──→ [ARTEX 独立进程 (127.0.0.1)]
                                                                   │
         下行接管：←──(Sentinel 模型代理：无明文 Key + SG 出口)────┤
                  ←──(统一本机 MCP Gateway：按 Run 短期 Token)─────┘
```

- **上行控制**：AyinOS 像调度 Codex/DSH 一样，通过能力卡发现并把适配的长任务委派给它，归一接收流式进度与产物句柄；同时在重工作驾驶舱支持人类直接操盘该 Agent 并把操作回流到黑板；
- **下行接管**：把外部 Agent 的 LLM Endpoint 指向本机 Sentinel、工具面指向本机 MCP Gateway，使其**零重复配置密钥与工具、费用全入 `lens` 账本、数据视野受单次 `Run` 权限硬约束**。

### 4.3 外部仓库供应链纳新与二开标准管线（4 步固化）

当你发来一个外部 Agent 仓库链接希望“部署 + 使用 + 吸纳为手脚 + 持续二开”时，系统按固定 4 步推进：

1. **Step 1 · 零信任沙箱只读体检**：无真实凭据、无个人记忆、断私网环境下浅克隆，自动核查：① **开源 License**（如 AGPL 传染边界 → 强制独立进程黑盒调用，禁源码并入 AyinOS）；② **常驻内存/磁盘预算**（对照宿主机 45 GiB RAM / 62 GiB 控制盘硬预留）；③ **原生协议面**（MCP / A2A / HTTP / CLI）与外发遥测风险；报告落黑板。
2. **Step 2 · 纳管定级与 L2 部署确认**：遵循 **`L1 黑盒双向桥接 > L2 补丁 > L3 独立仓二开`** 原则呈报决策卡；因涉及宿主机新增常驻服务/占盘，经你一键确认 L2 后按 AyinServer SOP 落位：二开源码仓 `/home/ayin/Current_Works/<name>`、发布运行版 `/srv/apps/<name>/releases/<rev>`、数据 `/srv/data/<name>`，**仅监听 `127.0.0.1`**，同步登记 `/srv/ops/inventory/` 与 `registry/agents/<name>.yaml`。
3. **Step 3 · 协议一致性验收（Conformance Suite，最高法院准入）**：在零凭据沙箱必须全部跑通 4 项硬测试才允许启用能力卡：① 正常派发与流式事件归一；② 父 `Run` 取消时级联终止子任务并验证已吊销 Token 被拒；③ 崩溃重启后外部动作回执不重发；④ 试图读取未授权记忆空间被 MCP Gateway 物理拦截。
4. **Step 4 · 独立二开与上游追更闭环**：二开一律在独立仓库的隔离 Worktree 进行（可由 `ayin-forge` 派 Sol 施工 + Astra 审计），每次发版重跑 Conformance Suite 后原子切 release；`ayin-chronos` 定期盯住上游新版本，在沙箱自动试合二开分支并跑回归，仅将变更与冲突简报呈报给你拍板，彻底杜绝类似 `hermes-agent` 229 个脏文件无法升级的历史重演。

---

## 5. v0.2 必建范围 vs v0.3+ 预留位

| 能力项 | v0.2（单机极瘦开机可用） | v0.3+（按实证扩容） |
|---|---|---|
| Sentinel 本地模型/凭据代理（OpenAI/Anthropic 兼容 + 计费入 `lens`） | **必建** | 多供应商自动故障切换 + 本地 GPU 租约联动 |
| 统一本机 MCP Gateway + 短期 `ScopedToken` 动态工具过滤 | **必建**（先挂 `blackboard` / `strata` / `axis`） | 接入 `ops`（`/srv/dsh-bridge`）、`win1-desktop`、`calendar` |
| 单源声明式 `registry/skills/` + `registry/envoys/` 动态物化 | **必建**（支持 Ring-2 自进化闭环） | 丰富多参谋身份与外派隔离 Envoy |
| 薄 Harness Adapter（`InProcessThinRunner` + `codex` + `dsh`）+ 双轨热切 | **必建** | `claude` / `hermes-acp` 适配器 |
| 横向 A2A Adapter + 外部 Agent 双向桥接与 Conformance Suite | **接口与 Schema 预留** | 实接过渡期 Hermes 或首个外部开源 Agent（如 ARTEX） |

---

## 6. 待你批注确认的 4 个细节点

1. **Sentinel 代理层范围**：v0.2 统一让所有 AyinOS 托管的 Runner（轻循环 + Codex + DSH）走本机 Sentinel 代理（集中管 Key、计费与新加坡出口）；但你在终端**手动独立打开**的个人 Codex/Claude 会话保持原样不动，互不干扰，是否认可？
2. **统一本机 MCP Gateway 传输协议**：优先采用 MCP 官方标准的 **Streamable HTTP over `127.0.0.1`**（带 `Bearer <ScopedToken>`），对仅支持 stdio 的老旧外部客户端再包一层 20 行极轻 stdio-to-HTTP 转发器，是否认可？
3. **重 Harness 热切时的“在途未决动作”处理**：若切换瞬间存在 `state='unknown'` 的外部写入（比如刚调完外部 API 但没收到回执），默认**必须先对账收口再切换新 Harness**（不强行带悬案交接），是否认可？
4. **首批常驻 Envoy 身份清单**：v0.2 先内置 4 个个人常驻声明式身份（**秘书/总控、项目经理、架构师、老师**），外派硬隔离 Envoy 留 v0.3 配合飞书外部群认证一起开，这个组合是否贴合你的日常习惯？
