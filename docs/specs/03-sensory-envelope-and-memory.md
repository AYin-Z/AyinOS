# 03 通用感知信封与记忆 v1.0

本契约落实 [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md) 的八条不可逆不变量；[JSON Schema](03-sensory-envelope-and-memory.schema.json) 根对象为事件，并提供 blob、derived、query_coverage、deletion 定义。字段格式只约束结构，时序、权威性和授权需实现验证。

1. **身份与时序**：事件身份为 `(space_id, event_id UUIDv7)`；重放键为 `(source_instance, reset_epoch, source_key, source_version)`。发生、接收、提交时间各自保存，不用物理位置充当身份；重复键按权威内容对账，冲突不得静默覆盖。
2. **可变分区**：按空间和接收窗可重分区，位置由[版本化清单](04-storage-and-recovery-manifest.md)权威定址；迁移或格式变化不更改事件身份，旧新权威范围不得重叠。
3. **原件与回执**：`blob_id`、字节校验、各介质副本位置分离。回执依次为 `reference_received`（仅收到引用）、`bytes_verified`（字节校验）、`local_durable`（本地持久）、`independent_replica_verified`（独立故障域副本验真）；高档须有相应证据，不能把引用当原件或独立副本。
4. **历史发布**：每个历史段只有一个发布者和一个可见提交点；段及去重映射、索引验明后，通过清单原子切换范围权威，未提交段不可见。
5. **派生谱系**：转写、摘要、图边、向量等均绑定输入版本与模型配方；查询声明覆盖窗和模型代次，不跨模型裸距离混排。读取前复核权威版本、墓碑和权限；声明覆盖窗内队列排空后逐 ID/版本对账，差集归零。
6. **独立分辨率留存**：原始流、有界片段、关键帧与转写、情景摘要、语义事实各自留存和管理；派生层不能替代原件，删除或过期策略各自声明。
7. **纠错、权限与遗忘**：原始归档不可变，纠错绑定目标版本，摘要或上游更新不得静默覆盖；源限制传递给派生物并在最后接收方复核。删除进度如实区分 `read_blocked`、`online_copies_cleared`、`keys_or_media_disposed`、`backups_expired`，不得提前宣称完成。独立于历史快照保存最新撤销水位，旧备份恢复时先应用，防止复活。
8. **恢复与副本证明**：恢复清单绑定水位、对象与段摘要、缺失原件、派生覆盖、密钥版本及撤销水位，记录独立故障域副本及最近验真；恢复依[恢复协议](04-storage-and-recovery-manifest.md)先验后开放。

`env.user.*` 与 `env.system.*` 物理分库；信封承载模态、隐私级别、可选跨度及原件引用，不规定各模态正文。影子迁移每类记录每批次唯一权威写者，新侧仅单向投影，不回写旧库或派生用户动作。
