# 外环可进化适配层（Adapters）

本目录承载面向外部生态的可插拔适配层，属于允许经由带外工蜂 + 一致性测试门禁持续演进的外环代码：

- `harnesses/` — 异构 Harness 适配器（优先 L1 黑盒包装 ACP/MCP/CLI，其次 L2 声明式补丁）
- `collectors/` — 全源数据采集器适配桥（对接 `ayin-wechat`、`ayin-magic` 等独立采集源到统一 `Ingestion Event Schema`）
- `channels/` — 人类触达与交互通道桥（飞书、微信、移动端卡片等，严格收敛为低噪统一通知与审批流）
