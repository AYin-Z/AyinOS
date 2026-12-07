# 带外可维护操作面与蜂群编排基座（Ops Surface & `ayin-forge`）

本目录承载与主运行面**物理故障域隔离**的带外运维与自进化基础设施，包含两个正交层：

1. **下层 · 无 LLM 可维护操作面（Ops Surface）**：确定性、幂等、可审计的运维与发布原语（CLI / MCP 接口），直接承接 `/srv/ops` 事实盘点、`/srv/dsh-bridge` 只读白名单策略与 `AyinLink` 原子切换/看门狗回滚范式，供运维驾驶舱（Ops Console）与带外蜂群消费。
2. **上层 · 统一蜂群编排基座（[`ayin-forge/`](ayin-forge/README.md)）**：借鉴 [ARTEX](file:///home/ayin/Current_Works/ARTEX/README.md) 的双图意图链架构（共享域真值图 × 推进意图图 + 无状态事件驱动 Planner + 单意图 Worktree Worker + 跨 Worker Trace 检索），**同一套极简引擎同时服务于“开发期检查点自治施工脚手架”与“运行期带外工蜂自维护（Worker Bee Swarm）”**（践行 Canonical Implementation，不整仓 Fork AGPL-3.0 渗透测试平台）。当前 `v0.1 M0` 已交付开发期纯核与 Antigravity 双图侧边栏 MCP App 插件（`~/.gemini/config/plugins/ayin-forge/`）。

硬红线：只读巡检原语与写入/发布/回滚原语严格分权；本目录严禁反向依赖主运行面的模型、记忆或通道服务，且 `ayin-forge` 与 `Ops Surface` 自身禁止被自动自修改。
