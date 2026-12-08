---
id: lazy-memory-harvest
lifecycle: active
required_mcp_tools: [strata.ingest]
triggers: [external-agent-history-request, p4-idle-sweep]
egress_floor: 3
---

# 上线后外部 Agent 历史懒采集

1. 在 v0.25 或后续环境具备采集能力时启用。按用户请求选择单个外部来源及时间窗，或由 Axis 触发可选 P4 空闲增量扫描。宿主机资源吃紧或有前台重任务时暂停，无独立常驻进程。
2. 原件先在本机执行 RFC-0006 Stage 1 无 LLM 密钥、PII 和 `#local-only` 预检。定级前保持本机隔离，按不超过 8,000 字符切片。仅将洁净且已确认空间授权的切片交给写入器，保留来源、时间和证据引用。
3. 使用 `strata.ingest` 提交 Envelope v2，幂等键取 `(source_instance, source_key, source_version)`，固定 `authority_rank = 40`。保留原有高权威核验和人类纠错版本，等待入库回执后推进来源水位。
