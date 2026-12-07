# 核心协议与数据结构规范（Specs）

本目录沉淀 AyinOS 的强契约规范——**先定死协议契约，再编写具体代码**。

计划在 `OD-02 / OD-05` 拍板及散落组件归拢后按施工域依次冻结：

1. `envoy-council-schema.md` — 参谋交互层（`Envoy` 身份、记忆/项目 Scope、`owner_id/space_id/trust_zone` 与飞书话题/卡片协议）
2. `harness-adapter-protocol.md` — `ayin-vessel` 规范会话热切、双向事件流、HITL 挂起恢复、替身凭据边界、跨机远程工具及 ACP/MCP/A2A 映射规范
3. `node-capability-manifest.md` — 节点能力声明、`Personal Asset Graph` 编译投影与 `ayinlink inspect --json` 网络能力片合并契约
4. `universal-sensory-envelope.md` — “感知用户的感知”模态无关事件信封（`env.user.*` 与 `env.system.*` 分域）、隐私分级标签、多模态时空跨度与版本绑定纠错契约
5. `ops-surface-and-forge.md` — 无 LLM 可维护操作面原语、回滚保险丝与统一 `ayin-forge`（开发脚手架 + 带外蜂群）意图链规范
6. `upstream-registry-schema.md` — 上游组件档案（Feature Card + Watch Policy）、前沿研究提案卡与协议一致性测试门禁规范
7. `chronos-ledger-schema.md` — 时间流触发信号、L0–L2 自治权限与动作防重放幂等账本规范
