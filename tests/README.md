# 一致性测试集与回归评测集（Tests & Evals）

本目录承载 AyinOS 的确定性裁判层：

- `conformance/` — Harness 协议一致性黑盒测试套（验证事件流、流式输出、HITL 中断、超时强杀、权限拦截与成本统计），作为开源纳新与上游自动追更的唯一硬裁判
- `unit/` & `integration/` — 离线合成输入单元测试与受控集成测试（严禁在测试中触碰真实生产凭据或私密数据）
- `evals/` — 回归评测集（Eval Suite），用于 Evolution Gate 校验候选变更是否无退化
