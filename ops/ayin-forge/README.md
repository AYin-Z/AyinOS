# `ayin-forge` — ARTEX 风格双图施工编排核与 AGY MCP App

> 极薄开发期施工核心（归口 `ops/ayin-forge/`）：不持生产凭据、不触碰现役服务、不定义运行期发布权。

## 核心架构

- **[store.py](store.py)**：SQLite WAL + FTS5 双图账本（默认写入 `.local-state/forge.db`，不入 Git），维护 `D0–D5` 施工域覆盖图、无环意图推进链（`M0–M5`）、压缩 Verified Facts、`autopilot_state` 与工蜂运行日志全文索引。
- **[autopilot.py](autopilot.py)**：ARTEX 风格无状态事件驱动自主编排守护进程——自动按依赖 DAG 并发派发隔离 Worktree 工蜂、注入上游压缩事实、自动执行脱敏与 `verify_cmd` 门禁、自动提交合入目标分支并清理 Worktree、失败自动重试超限挂起、完成后自动解锁推进下一波意图（与 UI 顶栏「▶ 自动推进 / ⏸ 暂停」联动）。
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
