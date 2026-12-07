# 核心协议与数据结构规范（Specs）

M2-1 冻结以下四组 v1.0 结构骨架；Schema 使用 JSON Schema Draft 2020-12。规范中的跨记录、事务、权限与时序约束不能仅凭 Schema 验证。

1. [授权与动作账本](01-auth-and-action-ledger.md) · [Schema](01-auth-and-action-ledger.schema.json)
2. [会话交接](02-session-handoff.md) · [Schema](02-session-handoff.schema.json)
3. [感知信封与记忆](03-sensory-envelope-and-memory.md) · [Schema](03-sensory-envelope-and-memory.schema.json)
4. [分库与恢复清单](04-storage-and-recovery-manifest.md) · [Schema](04-storage-and-recovery-manifest.schema.json)

其他参谋交互、适配器、节点能力、带外操作面与上游注册表协议仍待后续按施工域冻结；本索引不代表运行实现已交付。
