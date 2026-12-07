# 上游注册表与能力卡（Upstream Registry）

本目录是所有纳管开源 Harness、数据采集器与基础设施组件的**单一事实来源（Git 声明式）**。

规划子目录结构：
- `harnesses/` — 各 Harness 的 Feature Card（能力画像、支持模型、协议特性、实测基准）与 Upstream Spec（仓库地址、集成层级 `wrap|patch|fork`、锁定 Commit、巡检策略）
- `collectors/` — 外部/自研数据源采集器档案（如 `ayin-wechat`、`ayin-magic`、未来穿戴/桌面采集器）
- `infra/` — 关键上游基础设施依赖档案（如 `AyinLink` 生态、`paseo`、ACP 桥接组件等）

具体 YAML Schema 待在 `docs/specs/upstream-registry-schema.md` 冻结后启用校验。
