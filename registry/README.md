# 统一声明式注册表（Registry）

本目录是所有纳管开源组件、能力卡与个人资产拓扑的**单一事实来源（Git 声明式，严格脱敏）**。

规划子目录结构：
- `assets/` — **Personal Asset Graph（个人资产图）**：跨域节点、网络出口、存储/备份、GPU/模型、数据源与有向关系边（通过 `ops_ref` / `ayinlink_ref` 外键引用 `/srv/ops/inventory/` 与 `AyinLink`，绝不双写）
- `harnesses/` — 各 Harness 的 Feature Card（能力画像、支持模型、协议特性、实测基准）与 Upstream Spec（仓库地址、集成层级 `wrap|patch|fork`、锁定 Commit、巡检策略）
- `collectors/` — 外部/自研感知采集器档案（如 `ayin-wechat`、`ayin-magic`、未来桌面/穿戴传感器）
- `infra/` — 关键上游基础设施依赖档案（如 `AyinLink` 生态、`paseo`、ACP 桥接组件、轻量观测组件等）

具体 Schema 待在 `docs/specs/` 冻结后启用 CI 自动校验与脱敏 Linter。
