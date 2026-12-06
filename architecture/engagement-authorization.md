# Engagement Authorization：受控主动测试

> 状态：Phase A/B/C 已实现并完成 GET 演练。本地 loopback 的 GET/POST 与证据落盘、
> JLC 真实资产的 GET 均已跑通；真实 POST 与 finding/提交链路尚未演练。目标是
> **操作者签署的、限资产/限方法/限速率**的 engagement；模型不能自行扩大授权，
> 报告提交仍需单独的人工审批。`ACTIVE_HTTP` 默认仍是 `RequireHuman`。

## 1. 为什么需要新授权层

现有边界：

- `reliability.Authorization` 只有一个 `AssetID`，而真实 program scope 是资产列表；
- `ACTIVE_HTTP` 在 `DefaultMatrix` 中是 `RequireHuman`，loop/executor 没有逐请求
  的 `HumanApproval`；
- 每条 `HumanApproval` 绑定 `request_id + parameters_hash`，不能覆盖模型动态生成的
  多个请求；
- `REPORT_SUBMIT` 是 `HumanOnly`，AI 辅助的 VERIFIED 还需要 durable `HumanReview`。

因此需要一个新的、由操作者一次性签署的 **EngagementAuthorization**，它只授权
“在这个 program/这些资产/这些方法/这个预算内做主动测试”，不授权提交，不授权
登记录入、NDA、支付或银行操作。

## 2. Engagement 文件（操作者签署）

```json
{
  "id": "eng/jlc/2026-12-06/1",
  "operator": "Zn070515",
  "account_id": "vulbox/account",
  "program_id": "vulbox/jlc",
  "asset_ids": ["jlc-asset-1", "jlc-asset-2"],
  "allowed_actions": ["PASSIVE_ANALYSIS", "ACTIVE_HTTP"],
  "allowed_methods": ["GET", "POST"],
  "max_requests": 200,
  "max_rps": 0.5,
  "max_body_bytes": 65536,
  "expires_at": "2026-12-06T18:00:00Z",
  "notes": "JLC 授权范围内，无破坏性验证"
}
```

规则：

- `asset_ids` 必须全部来自程序 scope 的 `Include`，且 scope `Access=GRANTED`、
  `ContentsKnown=true`；空列表不是“全部资产”，而是拒绝。
- `allowed_actions` 不能包含 `REPORT_SUBMIT`、`PAYOUT`、`PROGRAM_SIGNUP`、
  `NDA_ACCEPT`、`COMPLIANCE_EXAM`、`PRACTICAL_CERTIFICATION`、`BANK_BINDING`；
  这些仍是独立的人工动作。
- `allowed_methods` 只接受 `GET`/`POST`；`DELETE/PUT/PATCH` 不进入首版。
- `max_requests` 是本次 engagement 的总硬上限；`max_rps` 必须 ≤ 1。它同时映射到
  持久化的 per-interface `HTTP` 日配额（`network_usage`），所以重复运行/重启不会
  重置计数；Egress broker 取 program 限制与 engagement 限制中更紧的一个。
- `expires_at` 必须晚于现在，最长不超过 24 小时。
- 文件内容哈希与 `id` 一起写入审计；修改文件即失效。

## 3. 授权判定

新增 `domain.EngagementAuthorization`，由 `cmd/bountygrid research -engagement` 或
`decide`/`harness` 显式加载；策略引擎在 `DecisionContext` 中看到它后：

1. 只对 `PASSIVE_ANALYSIS` / `ACTIVE_HTTP` 生效；
2. 校验 account、program、asset、method、动作、有效期；
3. 不能放宽 `FORBIDDEN` 的 platform automation，也不能放宽硬 `DENY`；
4. 允许把 `UNKNOWN`/`CONDITIONAL` 的 ActiveHTTP 在该 engagement 内视为可执行；
5. `AuthorizeWith` 重新读取 engagement 文件/哈希与 scope 新鲜度，过期即拒绝；
6. 每次使用写入 `engagement.used` 审计事件（asset、method、url hash、剩余预算），
   账本由 capability broker 持久计数。

**reliability 循环的资产授权也要改。** 现在 `reliability.Authorization` 只有一个
`AssetID`，`RankProposals` 只允许与该单一资产一致的提案。Phase A 需要把它扩展为
`AllowedAssets []domain.Asset`（或 `AllowedAssetIDs`），由 engagement 的
`asset_ids` 填充；`RankProposals` 对 `NeedsAsset()` 的动作检查提案资产是否在
allowlist 内，而不是相等。单资产调用仍兼容：只有一个资产时行为不变。没有这个
扩展，模型无法在不同 scope 资产之间选择。

`REPORT_SUBMIT` 完全不看 engagement；它仍要求单独的 `HumanApproval`。

## 4. `http_request` 工具

- `ToolSpec{Name:"http_request", RequiredAction:ActionActiveHTTP, NetworkEgress:true}`；
- 一个 step 只发一个请求；参数：
  `{"method":"GET|POST","path":"/...","headers":{...},"body":"..."}`；
- 请求 URL 只能由 **engagement 授权的资产** + `AssetTarget` 构造；模型不能指定
  host/scheme/port，只能给 path；
- Egress grant 绑定 canonical host/path/method，每次重定向重新校验；非公网 IP、
  环境代理、超时/响应体上限（64 KiB）沿用现有 Egress；
- 请求/响应正文经 `evidence.Prepare` 脱敏后写入本地 raw evidence，返回
  `evidence_ref`（短哈希）和状态码/长度；不把原始 Cookie/Token 写回模型；
- 失败分类：连接失败且未发送 → `ErrNotSent`（可重试）；发送后超时/断连 →
  `AMBIGUOUS`（人工对账）；
- 回执：每个 network 工具必须有 idempotency key（现有 harness 规则）。

模型生成的 PoC 只允许出现在 `path/headers/body`，且参数扫描拒绝明显破坏性/
批量化模式（例如批量用户名遍历、超长循环、并发标记）；真正的速率/总量限制由
broker 强制执行，提示词不是边界。

## 5. 从测试到提交

```text
Engagement (operator) → model proposes http_request
  → Policy/Gateway: engagement 覆盖 + ALLOW
  → Harness: Egress grant → one request → receipt/evidence
  → loop observation → candidate finding + evidence
  → verify.RuleVerifier (scope/repro/impact/data-minimized/duplicate)
  → human review (durable HumanReview; AI-assisted)
  → report.Build DRAFT → operator reviews fields/attachments
  → HumanApproval binds report_id + content_hash
  → REPORT_SUBMIT ALLOW + AuthorizeWith
  → submit.VulboxSubmitter (rehearsal first; real only with -real-submit)
```

关键点：engagement 只替代“逐请求主动测试审批”，**不替代 finding 验证和报告提交
的人审**。

## 6. 失败与停机

| 情形 | 行为 |
|---|---|
| engagement 过期/被修改 | 拒绝所有后续请求 |
| 达到 `max_requests`/RPS | 停止请求，session `PARKED` |
| scope 变化/资产移出范围 | 拒绝并重新同步 scope |
| 响应含敏感数据 | 证据脱敏；模型只拿短摘要 |
| 请求可能已发送 | `AMBIGUOUS` 回执，人工对账，不重试 |
| 模型提出批量/扫描/DoS | 参数扫描拒绝；broker/方法白名单兜底 |

## 7. 实施阶段

1. **Phase A（已完成）**：`domain.EngagementAuthorization` + 哈希 +
   `DecisionContext`/策略/`AuthorizeWith` 判定 + 审计 + reliability 多资产 allowlist。
2. **Phase B（已完成）**：`http_request` 工具 + Egress grant + 请求/响应证据存储 +
   engagement 请求/RPS/body 上限；单元测试覆盖 GET/POST、预算、header、超时/路径。
   本地真实 server 的 E2E 尚未跑（需要 `-allow-loopback` 测试开关或独立本地 harness）。
3. **Phase C（已完成 GET + 受限 POST 演练）**：research CLI 接入 engagement。
   本地 loopback server 上 GET/POST 均成功并落 Evidence；真实 JLC 上对
   `www.jlc.com/` 发出 1 次 GET，返回 200、响应按 64 KiB 截断并落 Evidence。
   真实 POST 使用 URL 形式资产 `https://www.jlc.com/robots.txt`（grant 路径前缀
   锁死）发出 1 次 `POST /robots.txt`，返回 **405 Method Not Allowed**，无状态
   变化。持久化 HTTP 日配额当时为 7/10。期间修复了裸主机资产被 `buildGrant`
   误当成路径前缀、以及 URL 形式资产在 sandbox allowlist 中未取 hostname 的
   两个真实 bug。
4. **Phase D**：finding/verification/human review 接线；`bountygrid submit
   -browser-submit` 先 rehearsal，再由操作者逐份 `-real-submit`。

## 8. 明确不做

- 不允许 engagement 覆盖 `REPORT_SUBMIT`、付款、报名、NDA、考试；
- 不允许 `DELETE/PUT/PATCH`、批量枚举、爆破、DoS、内网/横向；
- 不允许模型自行改 engagement 文件或生成新的 engagement；
- 不允许绕过 human review 把候选直接标成 `VERIFIED`。
