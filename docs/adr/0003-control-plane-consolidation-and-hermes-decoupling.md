# ADR 0003: 控制面重构自研路线与 Hermes 功能解耦前置

- **状态**：Accepted
- **决策日期**：2026-12-07
- **关联决策**：收口 `OD-01`

## 1. 背景与问题

`ayin-server` 当前并存四套重叠的控制与入口体系：`ayin-paseo`、`hermes-gateway`（多 Profile + Web UI/Dashboard）、`ayin-control-core / ayin-autoloop` 与 `wemux`（另有 `dsh-web`、`cloudcli`、`ayin-portal`）。实操体验高度割裂且不符合 AyinOS 的单入口低注意力预期；其中 `Hermes` 已积重难返，大量个人业务、定时任务、通道桥接与记忆接入耦合在其运行时之上，无法直接判断去留或安全切换。

## 2. 决策内容

1. **拒绝“薄壳套在现有控制面上”的妥协路线**：不以 `ayin-paseo` 或 `Hermes` 作为 AyinOS 的长期顶层外壳，而是**复用现役项目经验证的可用组件与设计模式，定制化二开 / 自研 AyinOS 统一控制面与单入口架构**。
2. **明确各历史系统的复用取向**：
   - 从 `ayin-control-core` / `ayin-autoloop` 优先抽取已验证的确定性原语（事务级任务状态机、预算预留锁、`awaiting_acceptance` 门禁、防重放账本、隔离审查流程）；
   - `ayin-paseo`、`dsh`、`codex`、`antigravity`、`claude` 等评估其可用组件复用或收编为标准 Harness / 执行引擎适配器；
   - `wemux` 及分散 Web 面板纳入逐项核验后的收敛/退役清单。
3. **Hermes 强制先解耦、再审视去留（禁止直接一刀切或带病继承）**：
   - 启动专项 **Audit-1（Hermes 与存量控制面解耦盘点）**，将“Hermes 本体运行时”与“附着在 Hermes 上的所有功能（8 个 Profile、飞书/微信/TG/Napcat 通道、Magic 定时任务、Restic/夸克备份运维任务、MCP 注入、Langfuse 观测、Relay 关联等）”彻底拆清依赖账；
   - 拆清后，对 Hermes 本体与每一项附着能力独立裁决：**保留为独立 Harness 适配器 / 抽离重构进 AyinOS 模块 / 降级留作只读或备用 / 正式退役**。

## 3. 备选方案与取舍理由

- **备选方案（未采纳）**：以 `ayin-paseo` 为默认统一前端外壳，仅在其外包一层旁路秘书与通道桥。
- **未采纳原因**：现有 `Paseo` 与 `Hermes` 实际使用均不顺手，且受限于上游工程假设与交互范式，强行外包容易产生更重的胶水层并偏离 AyinOS“个人操作系统”的长期演进路线。

## 4. 影响与后续动作

- 立即排入 **Audit-1（Hermes 与存量控制面解耦盘点）**，产出完整依赖清单与逐项处置草案后再启动新控制面编码与旧服务切流。
- 在 Audit-1 完成并获用户逐项批准前，**不停止、不修改任何现役 `hermes-*`、`ayin-paseo`、`ayin-control` 或 `wemux` 生产服务**。
