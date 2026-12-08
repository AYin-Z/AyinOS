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
| 事项、参谋、黑板与直操 | 请求和响应对齐当前 Go handler，包括事项 ID 数组、带 `persona` 和 `iam_projection` 的 Envoy，以及 Go 导出的黑板字段名。常规 Run 从选中的 Envoy 取默认模型路由；工作树纳入将 `target_envoy` 传给服务端。 |
| 浏览器授权 | 当前 `GET /envoys` 和 `GET /matters/{id}/blackboard` 也要求 `Origin`，浏览器通常不为普通同源 GET 附带该头。这两个读接口需要服务端按 RFC 调整读路径的校验。会话签发由 Cockpit 宿主负责。 |
| Run 事件、PTY | 客户端按用途申请单次票据，事件连接失败时尝试同源 SSE，继而轮询事项树与黑板。当前事件 WS 在握手后关闭。PTY handler 可校验输入，终端输出和默认输入 sink 尚待接入。 |
| 事项树、审批、进化日报、Lens、资产及 Trace | 客户端按 RFC 路径请求并处理 404。响应投影集中在 `packages/ui-shared/src/models.ts`，待相应路由上线时联调。事项树缺失时可从创建回执、黑板生产者或手工输入选择 Run。 |
| 预览决策 | 等待候选接口 `GET /api/v1/previews` 和父框架决策接口 `POST /api/v1/runs/{id}/preview/decide` 落地。候选提供已授权的 `navigation_url`，主机名与 Run ID 或后端分配的 `preview_id` 匹配。浏览器使用独立 HTTPS 预览源。 |
| Forge Board | 进化日报或 IDE 宿主提供清关后的 `forge_board` 投影，含摘要、完整候选 SHA 和独立 HTTPS 链接。审批在 Forge 页面完成。 |

## IDE MCP App

构建输出 `apps/ide-mcp-app/dist/index.html`，含内联的 JS 和 CSS。使用 MCP Apps 协议的宿主可以将其注册为 `text/html;profile=mcp-app` UI 资源。初次调用结果和侧栏刷新的只读 `cockpit_summary` 工具返回 `structuredContent`，其中 `matters` 为 Cockpit 的 `GET /api/v1/matters` 投影，`active_matter_id` 和清关后的 `forge_board` 可选。工具及认证连接由宿主注册。直接从 Cockpit 源用浏览器打开该产物时，侧栏通过同源会话读取上游 `:8780`。
