---
id: external-prod-deploy
lifecycle: active
required_mcp_tools: [extprod.read.health, extprod.read.logs, extprod.apply.static_bundle]
triggers: [external-prod-static-deploy]
egress_floor: 1
---

# 外部受托生产静态发布

1. 在 S1 中构建并校验不可变静态包，记录 SHA-256。确认服务端登记的 `target_id`、目标目录与允许动词，拒绝包内可执行文件、链接和钩子。准备并验证可用的 `rollback_rev`，用 Broker 的登记探针记录发布前健康基线。
2. 提交 RFC-0005 §5 的 `external_prod_write` L2 审批，绑定 `approval_id`、`action_digest`、目标主机/路径及回退方案。展示变更、预检结果、工件 SHA-256 和回退版本。任一绑定输入改变或审批过期均重新申请。
3. 由无 LLM Broker 调用 `extprod.apply.static_bundle`，使用同一份已批字节。生产凭据只在 Broker 外围受控环境使用。按 release ID 查询回执，结果未知时先对账。
4. 对照基线核验健康和清关日志。失败时按已获授权的回退路径执行并复测，保存发布、回退和复测回执。
