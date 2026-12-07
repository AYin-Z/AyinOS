# 核心子模块代码入口（Packages）

本目录承载 AyinOS 的不可变微内核与核心抽象包（具体语言栈与模块拆分待 `OD-01 ~ OD-04` 拍板及 `docs/specs/` 冻结后落码）：

- `ayin-gate` — 统一入口鉴权、意图路由、隐私分级（Tier-0/Tier-1）与上下文裁剪
- `ayin-axis` — 编排内核、事务级任务状态机、预算锁与可插拔多 Agent 策略（含三柱制衡）
- `ayin-chronos` — 时间流引擎（静默窗/节律/DDL/漂移）与 L0–L2 动作幂等账本
- `ayin-vessel` — Harness 隔离容器、ACP/MCP 适配核心与宿主机边界替身凭据代换
- `ayin-strata` — 不可变事件湖接入抽象、版本绑定纠错与分层记忆接口
- `ayin-lens` — 全链路 Trace 关联与不可变评测裁决核

红线：微内核状态机、安全护栏与评测裁决核禁止由带外 RSI 自动改写。
