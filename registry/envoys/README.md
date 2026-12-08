# v0.2 个人常驻 Envoy

四个个人身份共用 `ayinosd` 和黑板。装配层按 `id` 将 Ring-2 人格与独立 Ring-0 声明组合。

| 输入 | 字段与裁决 |
| --- | --- |
| Persona | 本目录仅声明 `id`、`display_name`、`role_prompt`、`default_model_route`、`preferred_skills` 和 `response_style`。装载时使用字段白名单，出现授权键即拒绝。模型路由和 Skill 是偏好，仍须通过 Sentinel 与工具授权。 |
| SurfaceCap | Ring-0 文件的 `iam_projection` 提供交互面硬顶、初始空间范围、额外出境上限和工具白名单。空间范围中的 `*` 是初始化选择器，装配时解析成具体空间。 |
| SpaceACL | `axis.db` 的有效 grants 才是运行时授权。每次交付同时核对空间 grant、目的地清关和 SurfaceCap，并受实际污点约束。 |

Ring-0 声明见 [IAM 投影](../iam/envoys.yaml)。Forge 已在独立保护清单中登记该路径。守护进程启动时核验人格与 IAM 的一一对应、首选 Skill 及其所需工具；Cockpit 只读展示投影，空间访问仍由实时 grants 裁决。飞书出站仍需按具体 App、收件空间和内容复核，`T0_LOCAL_ONLY` 只留本机。

v0.3 外部群 PM 可复用项目经理的人格。独立最小权限飞书 App 的 SurfaceCap 固定为 `T2_SHAREABLE`，SpaceACL 仅授对应的 `external:<slug>`。外部 PM 与 `owner:personal`、`social:friend:*` 和其他项目空间隔离，无个人记忆、日历或宿主机权限。跨空间发布必须由人类 L2 签发脱敏新事件。

依据 [RFC-0003 §2.3](../../docs/rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)、[RFC-0005](../../docs/rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md) 和 [ADR-0008](../../docs/adr/0008-tier0-egress-split-and-space-acl.md)。
