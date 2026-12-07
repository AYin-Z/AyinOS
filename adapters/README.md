# 外环可进化适配层（Adapters）

本目录承载面向外部生态的可插拔适配层，属于允许经由带外工蜂 + 一致性测试门禁持续演进的外环代码：

- `harnesses/` — 异构 Harness 适配器（优先 L1 黑盒包装 ACP/MCP/CLI，其次 L2 声明式补丁）
- `collectors/` — 全源感知采集器适配桥（对接 `ayin-wechat`、`ayin-magic` 等独立采集源与未来传感器到统一 `Universal Sensory Envelope`）
- `channels/` — 人类触达与交互通道桥（一期主力聚焦飞书 Card 2.0/话题/日历与移动端；个人微信双向接入列为远期研究、不入一期）
