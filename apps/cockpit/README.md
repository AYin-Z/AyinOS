# AyinOS Cockpit

```sh
cd apps/cockpit
pnpm install
pnpm -r typecheck
pnpm --filter @ayinos/web-cockpit build
pnpm --filter @ayinos/ide-mcp-app build
```

Web Cockpit 采用同源 `/api/v1`，按哈希切换四个视图。Vite 从 Web App 目录写入仓库的 `packages/web/webdist/`。使用 `go build -tags cockpit_embed ./cmd/ayinosd` 将产物嵌入二进制。常规 Go 构建使用占位页，无需安装 Node。

## 服务端对接

| 能力 | 当前对接 |
| --- | --- |
| 事项、参谋、黑板与直操 | 请求和响应对齐当前 Go handler，包括事项 ID 数组、带 `persona` 和 `iam_projection` 的 Envoy，以及 snake_case 黑板字段。常规 Run 可用 `target_envoy` 指定人格。服务端根据模型配置选择实时聊天或 Envoy 默认路由。 |
| 浏览器授权 | 普通同源 GET 可省略 Origin。写请求和 WS 握手需要精确 Origin。宿主负责签发会话。 |
| Run 事件、PTY | WS 按用途申请单次票据，事件连接失败时尝试同源 SSE，继而轮询事项树与黑板。撤权关闭连接。PTY 写入支持宿主注入 sink。 |
| 事项树、审批、进化日报、Lens、资产及 Trace | daemon 提供 RFC 路由，按 SpaceACL、目的地和运行输入来源清关。资产页当前报告本机 daemon。 |
| 预览决策 | 父页面可采纳或丢弃活跃注册。采纳在黑板留下人工记录，丢弃会取消对应 Run 的预览。导航使用独立 HTTPS 预览源。 |
| Forge Board | 进化日报提供已清关摘要及独立 HTTPS 链接。IDE 宿主提供完整候选 SHA。审批在 Forge 页面完成。 |

## v0.2.1 实时聊天与生产入口

`ayinosd --providers-env <path>` 读取权限恰为 `0600` 的普通文件。以每行一个 `名称=值` 设置 `DEEPSEEK_API_KEY`，可选设 `DEEPSEEK_MODEL`（默认 `deepseek-chat`）。该选项适用于 `prod` 和 `eval`。飞书沿用原 `--feishu-env`。未配置模型时使用原工作流。

生产浏览器入口使用以下参数，域名和邮箱应替换为实际部署值。

```text
--profile prod --listen 127.0.0.1:8780
--cockpit-origin https://cockpit.example.test
--preview-domain example.test
--trusted-access-email owner@example.test
```

`--preview-domain` 对应 `<preview_id>.preview.<domain>`。本机测试可省略入口参数，Cockpit 源默认为实际监听地址，预览域默认为 `localhost`。

**会话签发依赖上游身份验证。** 只有在回环源站对不可信本机进程隔离、请求经受信 cloudflared 转发、邮箱由 Access 断言的身份确定时才启用 `--trusted-access-email`。隧道规则须启用 `originRequest.access.required` 并绑定正确的 `teamName` 和应用 `audTag`，同时向源站保留公开 Cockpit Host。守护进程检查精确 Host、单值邮箱和断言头；JWT 签名与受众校验由 cloudflared 完成。浏览器从首页取得八小时的主机专属 Cookie，原有 Origin、Fetch Metadata、单次流票据和 Axis 检查继续生效。[Cloudflare 源站参数](https://developers.cloudflare.com/tunnel/reference/origin-parameters/)

## IDE MCP App

构建输出 `apps/ide-mcp-app/dist/index.html`，含内联的 JS 和 CSS。使用 MCP Apps 协议的宿主可以将其注册为 `text/html;profile=mcp-app` UI 资源。初次调用结果和侧栏刷新的只读 `cockpit_summary` 工具返回 `structuredContent`，其中 `matters` 为 Cockpit 的 `GET /api/v1/matters` 投影，`active_matter_id` 和清关后的 `forge_board` 可选。工具及认证连接由宿主注册。直接从 Cockpit 源用浏览器打开该产物时，侧栏通过同源会话读取上游 `:8780`。
