# `ayin-forge` — ARTEX 风格双图施工编排核与 AGY MCP App

> 极薄开发期施工核心（归口 `ops/ayin-forge/`）：不持生产凭据、不触碰现役服务、不定义运行期发布权。

## 核心架构

- **[store.py](store.py)**：SQLite WAL + FTS5 双图账本（默认写入 `.local-state/forge.db`，不入 Git），维护 `D0–D5` 施工域实仓覆盖扫描、阶段摘要折叠（`digests`）、带优先级/父子派生的意图链（`M0–M5`）、压缩事实/提示账本、`autopilot_state` 与工蜂运行日志全文索引。
- **[planner.py](planner.py)**：ARTEX 风格无状态单次只读 LLM 规划器（`codex exec -s read-only --output-schema`），仅读取 <4 KB 压缩双图快照与触发事件，输出强 Schema 校验的图谱变更补丁（动态拆分/派生子意图、调整 `P1..P9` 优先级、挂载紫色 `提示` 节点）。
- **[autopilot.py](autopilot.py)**：无状态事件驱动自主编排守护进程——支持 `planner`（自组织规划 + 工蜂）与 `static`（确定性 DAG）双模式，自动并发派发隔离 Worktree 工蜂、注入上游压缩事实、执行脱敏与 `verify_cmd` 门禁、自动合入目标分支并清 Worktree、自动生成已完成阶段摘要并解锁下一波意图，同时暴露 `forge_submit_goal` 接口直接承接未来 AyinOS 带外自维护任务。
- **[worker.py](worker.py)**：隔离 Git Worktree 管理（`/home/ayin/Worktrees/AyinOS/<domain>-<intent>`）、`base_commit` 绑定与 `codex exec` / `dsh --profile headless` 后台派发器。
- **[server.py](server.py)**：FastMCP 服务端，提供 Planner 压缩工具、App-only 交互工具与 `ui://ayin-forge/board.html`（Antigravity `aux_pane` 右侧边栏 + `global` 左侧全局页）。
- **[ui/](ui/)**：基于 `@modelcontextprotocol/ext-apps` 与 `esbuild` 打包的单文件双图交互前端（无外部 CDN，100% 兼容默认 CSP）。

## 常用命令

```bash
# 运行单测
/home/ayin/miniconda3/bin/python3 -m unittest discover -s ops/ayin-forge/tests -v

# 初始化并查看压缩 Planner 简报
/home/ayin/miniconda3/bin/python3 ops/ayin-forge/cli.py brief

# 打包单文件 MCP App UI
cd ops/ayin-forge/ui && npm install && npm run build
```
