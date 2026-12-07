# 2026 社区与商业竞品调研沉淀

> **调研日期**：2026-12-07
> **核心结论**：截至 2026 年底，市场呈现“六条赛道各自狂奔、彼此割裂”格局——尚无产品同时覆盖 AyinOS 的完整交集，但六个正交平面均已有成熟的标杆或开放标准可直接借鉴与黑盒复用。

---

## 1. 六大赛道代表项目与借鉴点

### 1.1 商业云端主动式个人 Agent
- **OpenAI Dots**：非死板 cron，模型自主判断暂停与回查；后台自主调研强制只读（Read-only），写操作受规则约束。冲突：锁死云端沙箱与单一模型生态。
- **Anthropic Claude Duet**：极强注意力保护（非必要静默），外发/付款/删除强制审批门禁。冲突：封闭生态，不可审计运行态。
- **Meta Muse**：**高价值安全模式——Sentinel 替身凭据边界**（Agent 运行在独立容器内仅持替身 Token，宿主机侧守门进程核准后在网络边界替换为真实凭据）。教训：即使如此仍出现越权读取与隐私泄露事故，证明最小作用域与硬拦截不可或缺。
- **Grok Bot / Manus Cue**：群聊式多专业 Bot 委派交互。冲突：云端黑盒，无个人设备网与底层可进化权。

### 1.2 开源个人常驻助手
- **OpenClaw**：Gateway + Node + Channel 架构及克制的五层明文文件记忆体系（指令 → 审核晋升 `MEMORY.md` → 每日日志 → SQLite Standing Intents → 离线 Dreaming）。**严重警示**：单点权限集中叠加未隔离社区 Skill 导致大量关联 CVE，是“私有数据 + 不可信输入 + 外部执行权限”致命三角的反面教材。
- **Hermes Agent**（本机已深度使用）：内置 Skill 沉淀、个人事务持久化 SQLite Ledger、防重放幂等执行与精确参数级授权；短板在于单一运行时中心、Windows 支持偏弱且缺少多 Harness 编排与带外维护面。

### 1.3 多 Harness 编排器与协议标准
- **ACP（Agent Client Protocol）**（JetBrains & Zed 联合推动）：AI Agent 时代的 LSP，标准化客户端与本地 stdio / 远程 HTTP-WS Harness 的双向通信，主流 Coding Harness 正快速接入。
- **Agent Orchestrator / Bernstein / Emdash / agent-swarm / Agora**：验证了多 Harness + Git Worktree + 独立 Reviewer + CI 自愈闭环；空白在于局限于写代码，缺少生活上下文与全局注意力调度。

### 1.4 个人设备网与 Agent 网格
- **Google Agent Mesh（`google/agentmesh`）**：跨 NAT 私有网格、默认零可达（权限绑服务名非 IP）、短周期离线可验凭据、单节点兼具 LLM 网关与 MCP/A2A 能力发布器。
- **Solo.io Agent Mesh / agentgateway**：统一治理 Agent→LLM/MCP/A2A 流量并检测工具描述语义漂移（防工具投毒）。
- **与 `AyinLink` 差异**：海外网格均不解决国内复杂网络下的严格锁区防漏（`SG-Agent-Pool + REJECT`）及校园/企业 VPN 共存，印证 `AyinLink` 独立底座的不可替代性。

### 1.5 全源感知与主动记忆
- **Screenpipe**：成熟的本地全屏（无障碍 API + OCR 降级）与系统/麦克风音频采集底座，暴露 REST/SQL/MCP/CLI。
- **Omi**：开源硬件穿戴 + 手机 + 桌面线下对话采集栈，适合作为未来智能眼镜/穿戴接入参照。
- **MemU**：Markdown 人类可审计核心记忆 + PG/pgvector + Temporal 主动预载工作流。

### 1.6 Harness 层自进化（Harness RSI）
- 2026 学术与前沿开源方向（综述索引如 `Harness-RSI`；代表方法 `HarnessBank`、`AHE`、`HarnessFix`、`HarnessX`）收敛到三条与 AyinOS 完全一致的工程铁律：
  1. **评测核不可变（Immutable Evaluator Kernel）**：防止进化流程篡改裁判作弊；
  2. **证据驱动局部补丁 + 文件级回滚**：验证集严格无退化且有提升才放行；
  3. **契约驱动准入检查**：合入前强制类型、单例约束与冒烟/一致性测试。

---

## 2. 对 AyinOS 的四条直接架构反哺

1. **优先兼容开放标准**：`ayin-vessel` 将 **ACP + MCP + A2A** 作为一等公民接入协议，显著压降新 Harness 纳新成本。
2. **直接固化已验证安全模式**：
   - `ayin-vessel` 落地宿主机边界 **Sentinel 替身凭据代换**；
   - `ayin-strata` 落地写时溯源门禁、不可变原始档与可审计明文核心记忆晋升；
   - `ayin-chronos` 落地精确参数授权与防重放幂等账本。
3. **成熟通用采集走 L1 黑盒纳管**：未来若需全屏与系统音频感知，优先黑盒纳管 `Screenpipe` 等成熟工具，把自研精力留给其未覆盖的本土闭环（微信、国产录音笔、飞书、校内系统）。
4. **编排策略保持可插拔**：顺应长程强模型趋势，不将重型多 Sub-agent 拓扑写死在微内核，使单 Agent 强 Harness 与三柱制衡等编排策略按需共存。
