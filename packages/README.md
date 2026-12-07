# 核心子模块代码入口（Packages）

本目录承载 AyinOS 的不可变微内核与核心抽象包（具体语言栈待 `OD-05` 拍板、散落组件归拢及 `docs/specs/` 冻结后，按 [work-domains-and-scaffolding.md](../docs/engineering/work-domains-and-scaffolding.md) 中的施工域 `D2–D4` 分域落码）：

- `ayin-gate` — 统一入口鉴权、意图路由、隐私分级（Tier-0/Tier-1）与作用域裁剪
- `ayin-axis` — 规范会话线程（热切 Model/Harness）、事务级任务状态机、预算锁与可插拔多 Agent 策略（含三柱制衡）
- `ayin-chronos` — 时间流引擎（静默窗/节律/DDL/漂移 + 前沿情报雷达）与 L0–L2 动作幂等账本
- `ayin-vessel` — Harness 隔离容器、ACP/MCP 统一环境底座、跨机能力路由与宿主机边界替身凭据代换
- `ayin-strata` — 通用感知事件湖、多模态资产/时空索引、版本绑定纠错与双时态记忆接口
- `ayin-lens` — 全局状态面（`env.system.*`）、OTel 溯源账本与不可变评测裁决核

红线：微内核状态机、安全护栏与评测裁决核禁止由带外 RSI 自动改写；带外维护编排基座 `ayin-forge` 归口 `ops/`，与本目录保持物理故障域隔离。
