# 第一期施工计划：Checkpoint v0.1 自治交付蓝图

- **状态**：`Direction Approved · Pending GPTAstra Audit`（大方向已拍板，工程方案正交由 GPTAstra 复审）
- **起草日期**：2026-12-07
- **施工原则**：**全程隔离构建、离线/合成/影子验证，零触碰现役生产服务**；所有需要用户手工操作或确认的事项（飞书后台建应用/填凭据、Wave 0 生产清理停服）统一留到检查点收尾，附完整傻瓜式操作手册交付。

---

## 1. Checkpoint v0.1 终态验收定义（Definition of Done）

到达 `Checkpoint v0.1` 时，系统必须交付以下**可运行、可实测、可审查**的垂直闭环：

1. **开发环境与可视编排脚手架已跑通**：`ayin-forge`（SQLite 意图图 + Worktree `codex exec`/`dsh` 并行调度 + Antigravity MCP App 侧边栏双图可视化插件）可运行，完整记录本检查点全部施工域、Intent、Commit 与测试证据；
2. **前项目散落组件归拢台账已完结**（履行 `AGENTS.md 1.1`）：对 `ayin-control-core`、`ayin-autoloop`、`ayin-paseo` 补丁、`ayin-portal`、`~/.hermes/scripts/` 非 Hermes 脚本、`hermes-memory-rot-test`、`dsh-bridge`、`wemux` 等形成逐项收纳/对接/冻结/退役执行清册；
3. **核心协议与机器防回归门禁已上线**：`docs/specs/` 核心契约冻结，CI/本地脚本自动执行脱敏检查、链接检查、Schema 校验、文档新鲜度校验与各施工域单测；
4. **AyinOS V0.1 可运行垂直核心闭环（隔离运行，不抢占现役端口）**：
   - `D1`：`ayin-ops` 只读白名单原语 CLI/MCP + `Personal Asset Graph` 编译器与漂移检查器（直接基于真实只读宿主机数据跑出 `node-capability-manifest.json` 与 `drift-report.json`）；
   - `D2`：Go 微内核（`ayin-gate` + `ayin-axis` 规范会话线程、Model/Harness 热切状态机、CAS 任务与预算锁、`awaiting_acceptance` 门禁 + `ayin-chronos` 幂等账本骨架），附崩溃恢复与并发幂等单测；
   - `D3`：`ayin-vessel`（ACP 一等接入 + `codex`/`dsh` 适配 + 宿主机 Sentinel 替身凭据边界原型 + 跨机 `ayin-node` 远程能力路由原型 + 协议一致性黑盒测试套 `tests/conformance/`）；
   - `D4`：`ayin-strata`（“感知用户的感知”通用事件信封湖 + 多模态 `media_assets/media_spans` + 双时态图谱 + 版本绑定纠错账本 + Qdrant 0 幽灵向量对账器 + 50 条脱敏个人黄金评测集框架）+ `ayin-lens`（OTel 接收器 + SQLite 溯源账本 + `env.system.*` 全局状态面）；
   - `D5`：飞书适配器完整实现（WebSocket 长连接 + CardKit v1 流式卡 + 话题路由 + 混合多身份出站 + `[Ayin 拟定]` 日历 v4 冲突检测，**离线仿真测试全绿**）+ 统一 Web 工作台与**多维架构/资产透视驾驶舱 V0.1**；
5. **检查点人类交付包就绪**：
   - 《飞书开发者后台 15 分钟配置、实名认证、权限勾选与凭据注入操作手册》（含可直接复制的权限 JSON 清单与验证命令）；
   - 《Wave 0 安全止血与内存/磁盘减熵一键确认单》（逐项列清影响面与回退命令，由用户勾选批准后再执行）。

---

## 2. 分阶段并行里程碑与依赖 DAG

```mermaid
flowchart LR
    M0["M0: 拍板 ADR-0005/06/07 + GPTAstra 对抗复审"] --> M1["M1: 搭通 ayin-forge (SQLite意图图 + AGY MCP App可视化插件)"]
    M1 --> M2["M2: 散落组件归拢台账 + 冻结 docs/specs/ + 自动化门禁脚本"]
    M2 --> D1["M3-D1: ayin-ops 只读原语 + Asset Graph 编译器"]
    M2 --> D2["M3-D2: Go 微内核 (gate/axis/chronos + 崩溃模拟测试)"]
    M2 --> D3["M3-D3: ayin-vessel (ACP/Sentinel/ayin-node + 一致性测试)"]
    M2 --> D4["M3-D4: ayin-strata 多模态事件湖/双时态图 + ayin-lens OTel"]
    D1 --> M4["M4-D5: 飞书适配器(离线仿真全绿) + Web 工作台与多维透视驾驶舱"]
    D2 --> M4
    D3 --> M4
    D4 --> M4
    M4 --> M5["M5: 集成冒烟测试 + 独立审查 + 生成飞书接入与Wave0人类交付包"]
```

---

## 3. 全自动并行施工运行纪律（检查点之间无需人工干预）

1. **角色与并发边界**：
   - **Planner / 架构裁判**：Antigravity（主控 Planner），只消费 `forge.db` 压缩后的结构化 Fact 与关键 Diff，按依赖 DAG 派发原子 Intent 并做最终合并把关；
   - **Workers**：本机 `codex exec`（主力 Go/TS/测试/代码审计）与 `dsh`（轻量 Schema/文档/调研/小模块），每条 Intent 独占 1 个隔离 Git Worktree（`/home/ayin/Worktrees/AyinOS/<domain>-<slug>`），最多并行 3–4 个独立施工域 Worker，绝不同时改同一文件；
   - **过程可视化**：你在 Antigravity 右侧边栏打开 `Ayin Forge` 面板即可实时看到双图进展（施工域覆盖图 × 意图推进链），点击任意节点查 Commit Diff、测试日志与 Worker Trace。
2. **自动停顿与人工升级红线**（遇到以下情形自动挂起该分支并继续推进其他独立分支，绝不蛮干）：
   - 需要修改已冻结 ADR 或跨施工域公共契约；
   - 任何涉及触碰现役运行服务、数据库、生产凭据或外部账号的操作；
   - 同一 Intent 连续 2 次独立修复仍无法通过真实测试门禁（防止死循环空转烧额度）。
3. **质量与防退化硬门槛**：
   - 每条 Intent 合并到检查点集成分支前必须 100% 通过：语言级类型检查/编译（`go vet`/`go test`、`tsc --noEmit`、`pytest`/`mypy`）+ 脱敏 Linter + 链接与文档新鲜度检查；
   - 最终交付前由独立审查 Worker 对全量 Diff 做一次系统级代码与安全审计。

---

## 4. 启动前唯一前置清单（今日收口）

1. ~~用户拍板 `ADR-0005`、`ADR-0006`、`ADR-0007` 核心方向~~（✅ 已完成，同步确立 `Human View` vs `Agent View` 双视图文档拓扑）；
2. 调用 **GPTAstra** 对整套底层工程方案（`overview.md` + `ADR-0001~0007` + `checkpoint-v0.1-plan.md` + `work-domains-and-scaffolding.md` + `feishu-platform-capabilities-2026.md` + `audit-1~3`）执行**“前期遗漏致后期灾难”专项对抗式架构复审**，吸收修复所有高危工程盲区；
3. 正式进入 `M1`，搭通 `ayin-forge` 插件后进入全自动并行施工直至 `Checkpoint v0.1`。
