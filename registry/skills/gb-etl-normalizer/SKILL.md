---
id: gb-etl-normalizer
lifecycle: active
required_mcp_tools: [extprod.apply.upsert_batch]
triggers: [gb-data-normalization, resumable-production-import]
egress_floor: 1
---

# GB 级业务归一与分块导入

1. 使用独立 Business Staging。若预计根分区达到 83% 或 `/srv/vol1` 达到 78%，拒绝落盘。跨机大包通过 AyinLink R10 传输并双端核验 SHA-256。
2. 用确定性探针扫描编码、表头和行数。仅将前 100 行经脱敏的样本送入黑板。在 S1 编写流式确定性 ETL 和边界测试，使用同一份代码处理全量数据。
3. Dry-run 输出规范化 Parquet/CSV，异常行送入 `dead_letter.jsonl`。按错因计数和聚类，只用清关后的典型样例调整脚本。核对输入行数与成功、拒绝行数。
4. 生产导入取得 `external_prod_write` L2 批准。无 LLM Broker 按不可变数据批、固定 `batch_id` 和 schema 版本参数化 upsert。仅在确认回执后推进 `import_checkpoint.json`，重启先对账未确认批次。
5. 验收后归档脚本和对账回执，临时原始大包按默认 72 小时 TTL 回收。
