# 离线业务状态页

`OpenStatus` 返回一个只读 HTTP handler。向它请求 `GET /status?action=<业务动作键>`，即可查看任务状态、引用事件与版本、审批人、模拟回执及验收人。页面根据 axis 已提交的决策与交付记录渲染，并用动作摘要核对 lens 保存的引用。

从仓库根目录执行 `python3 ops/scripts/run_go_tests.py --module packages/web` 可重放完整示例。测试在临时目录内建立账本和 CAS，用进程内 HTTP 请求读取页面。模拟租户按 UTC 自然月给每条新消息预留一次最终回复额度；额度耗尽后保留本地消息，ACK 的 ReplyReserved 为 false。离线测试中的已核验身份由夹具提供。

示例先按 L1 白名单授权限定空间、查询与事件的本地检索，再将返回的纠错版本绑定到 L2 动作。模拟提供方按业务键持久保存回执，执行成功后由独立的验收调用登记结果。
