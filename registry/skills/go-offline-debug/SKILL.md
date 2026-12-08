---
id: go-offline-debug
lifecycle: active
required_mcp_tools: []
triggers: [go-test-failure, go-race-report, offline-go-build]
egress_floor: 1
---

# Go 离线调试

1. 定位故障所在的 `go.mod`，确认本机 Go 版本，并选用独立且可写的 `GOCACHE`。全程保持 `GOPROXY=off` 和 `GOTOOLCHAIN=local`。依赖缺失时报告模块与版本，保留离线边界。
2. 先运行 `go -C <module> test -count=1 -run '<test>' ./<package>` 复现。涉及并发时启用 CGO，使用 `-race -count=1`，定位报告中的双方访问及同步边界。
3. 缩小复现并修复根因。对目标模块执行 `go vet ./...`、`go test -race -count=1 ./...`，再按仓库要求执行全模块检查。对要求纯 Go 的运行物另做 `CGO_ENABLED=0 go build ./...`。
4. 记录 Go 版本、失败用例、复现命令和复跑结果。日志沿用输入数据的最高出境分级。
