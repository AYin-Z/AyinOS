# 核心协议与数据结构规范（Specs）

本目录沉淀 AyinOS 的强契约规范——**先定死协议契约，再编写具体代码**。

计划在 `OD-01 ~ OD-04` 拍板后依次起草：

1. `harness-adapter-protocol.md` — `ayin-vessel` 双向事件流、HITL 挂起恢复、替身凭据边界及 ACP/MCP/A2A 映射规范
2. `node-capability-manifest.md` — 节点能力声明与 `ayinlink inspect --json` 网络能力片合并契约
3. `ingestion-event-schema.md` — 全源不可变事件信封、隐私分级标签、版本绑定用户纠错与去重契约
4. `ops-surface-primitives.md` — 无 LLM 可维护操作面的只读/受控写入原语、回滚保险丝与权限模型
5. `upstream-registry-schema.md` — 上游组件档案（Feature Card + Watch Policy）与协议一致性测试门禁规范
6. `chronos-ledger-schema.md` — 时间流触发信号、L0–L2 自治权限与动作防重放幂等账本规范
