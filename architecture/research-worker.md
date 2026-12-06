# Research Worker 最小装配设计

> 状态：M1/M2/M3 已实现。`internal/research` 提供装配库，`bountygrid research`
> 提供单次运行 CLI，`-promotion` 把已存在的 VERIFIED 验证接到
> `VERIFIED_FACT`。仍不新增自主调度、不新增真实扫描工具、不改变
> Policy/Verification 的权威边界。M2 的 session 持久化使用
> `reliability.FileSessionStore`（单机、原子、0600）；PostgreSQL session store
> 仍是后续工作。

## 1. 目标与非目标

**目标**

- 一次 `Run` 只推进一个有界 session：加载 → 规划 → 一次执行 → 观察 → checkpoint，
  直到 `COMPLETED / STALLED / PARKED / MAX_STEPS`。
- 模型只产生 `ActionProposal`；执行必须经过 Action Gateway 的
  `Evaluate → ALLOW → Authorize → Execute`。
- 模型 proposer 的 token 计入 session budget；执行回执与 idempotency key 仍由
  harness 负责。

**非目标**

- 不做任务自动领取、多 worker 调度、长时间后台 daemon。
- 不让模型或 Executor 产生 `Finding`、`VERIFIED` 或 `FactRecord`；验证由
  `verify.RuleVerifier` 与独立的 promotion 步骤完成。
- 不新增 `ACTIVE_HTTP`/扫描/提交工具；本仓库仍禁止真实测试。

## 2. 包布局

新增 `internal/research/`（装配层，允许同时依赖 `reliability` 与 `harness`）：

| 文件 | 职责 |
|---|---|
| `worker.go` | `Config`、`RunInput`、`Worker`、`Run`：组装 `Loop` 与 checkpoint；`GoalReached` 默认 `VerifiedFactGoal()` |
| `executor.go` | `HarnessExecutor`：`ActionProposal` → `harness.Execute` → `Observation` |
| `promote.go` | `PromotingExecutor`：把已存在的 `domain.Verification` + durable receipts 转成 `VERIFIED_FACT` 附加到 observation；不自行验证 |
| `evidence_tool.go` | `EvidenceTool`：读取 `sync` 已抓取、已脱敏、且在当前 program allowlist 内的 Evidence；路径限制在 raw root，内容再次脱敏并截断；输出短哈希 `evidence_ref` 而非原始 ID（原始 ID 在 `ToolResult.Evidence`，避免 Observation 整体脱敏把 19 位时间戳替换掉） |
| `asset_tool.go` | `ProgramAssetTool`：把 `Program.Scope.Include` 的真实 in-scope 资产列给规划器；不发网络请求，只读 scope 快照 |
| `worker_test.go` | `MaxSteps`、`GoalReached`、无效配置、nil session 的循环测试 |
| `executor_test.go` | ALLOW、DENY、未知工具、idempotency key 的单测 |
| `promote_test.go` | VERIFIED/非 VERIFIED、source 拒绝、回执缺失、执行错误的单测 |

`internal/reliability` 不 import `harness`；装配依赖只出现在 `internal/research`。

## 3. 时序

```text
SessionStore.Load(sessionID)
  └─ lease Claim (Loop.Run 内部)
       └─ ContextCompiler.Compile (reliability)
            └─ ModelProposer.ProposeWithUsage
                 └─ Model Router → local model (PLAN, temp 0, ThinkingOff, 32K band)
                      └─ 1..3 ActionProposal
                           └─ RankProposals / authorization / budget filters (Loop)
                                └─ HarnessExecutor.Execute
                                     ├─ domain.ActionRequest
                                     ├─ gateway.EvaluateInput
                                     └─ harness.Execute(toolName, in)
                                          └─ Evaluate → ALLOW → Authorize → Tool
                                               └─ ActionDecision + ToolResult
                                                    └─ Observation (+ Evidence IDs)
                                                         └─ LoopDetector
                                                              └─ checkpoint
```

验证与事实提升是循环之外的下一步：`verify.RuleVerifier` 产生 `VERIFIED`，
promotion 产生 `VERIFIED_FACT`；`GoalReached: VerifiedFactGoal()` 看到该事实后让
循环以 `COMPLETED` 停止。

## 4. 配置与调用

```go
type Config struct {
    Store        reliability.SessionStore
    Proposer     reliability.Proposer       // 通常是 *reliability.ModelProposer
    Executor     reliability.Executor       // HarnessExecutor 或 PromotingExecutor
    Compiler     *reliability.ContextCompiler
    MaxSteps     int
    Detector     *reliability.LoopDetector
    GoalReached  func(*reliability.ResearchSession, reliability.ExecutedStep) bool
    AllowEphemeral       bool
    RequireProposerUsage bool
    Now                  func() time.Time
}

type RunInput struct {
    Session       *reliability.ResearchSession
    Authorization reliability.Authorization   // 每次 Run 重新提供
    Evidence      []reliability.EvidenceView  // 每次 Run 重新策展
    ContextBudget reliability.ContextBudget
}

func New(cfg Config) (*Worker, error)
func (w *Worker) Run(ctx context.Context, in RunInput) (reliability.LoopResult, error)
```

### 4.1 CLI

```powershell
bountygrid research `
  -authz docs/advices/research-authz.json `
  -task task-1 -program prog-1 -objective "inspect scope" `
  -endpoint http://127.0.0.1:8080/v1 -provider-model qwen4-35b-a3b-balanced `
  -max-steps 5 -session-tokens 200000 `
  [-session sess/... ] [-evidence ev-1,ev-2] [-promotion verify.json]
```

- `-authz` 是必填的操作者授权文件：`account_id`、`program_id`、
  `allowed_actions`，以及 `expires_in_seconds`/`expires_at`。它只是
  Authorization ceiling；`gateway.Evaluate/Authorize` 仍独立执行。
- 不带 `-session` 时用 `-task`/`-program` 新建；checkpoint 写入
  `-sessions`（默认 `.research-sessions/`，已 gitignore）。带 `-session` 时从
  文件恢复。
- `-evidence` 从 PostgreSQL 读取 Evidence 并生成 `EvidenceView`。真实只读工具
  `read_scope`/`view_rules` 使用同一批 Evidence：只接受 program/`-evidence`
  allowlist 内的 ID，从 `-raw-dir`（默认 `.evidence`）读取已脱敏内容，再次脱敏
  并截断；路径必须位于 raw root 内。**sidecar 不在 harness 内**：真实页面由
  `sync` 在 harness 之外抓取并落 Evidence，工具只读已存证据。
- `list_assets` 在 loop 启动前由 CLI 通过 `Harness.Execute` 预取一次（READ_SCOPE，
  正常走 Action Gateway/审计）；ALLOW 时把真实资产列表作为 observation 放进
  session，DENY 不致命。模型仍不能自行发起网络请求。
- `-promotion` 与 `bountygrid verify -file` 使用同一个 JSON 形状：命令先运行
  verifier（要求 Finding 已存在、receipt 与 AI-assisted human review 齐全），
  把 `Verification` 持久化，然后在**第一个成功步骤**后附加一次
  `VERIFIED_FACT`。没有通过 `VERIFIED` 的验证不会 promotion。
- 输出是 `{session_id,state,stop,steps,tokens_used,revision}`。
- `bountygrid recon -program <id> -engagement <file> -paths /robots.txt,...` 是一个
  **固定路径集**的画像工具：对 engagement 内的资产逐个 GET，走完整的
  Policy/Gateway/Egress/回执/Evidence 链，抽取 status、security headers、title、
  generator、links、script hosts 和 forms；不做目录爆破、不跟随重定向。显式
  `-asset` + `-method POST` + `-body` + `-header` 可发单个、固定路径的 POST 探针，
  engagement 必须允许 POST；预算由持久化 HTTP 配额强制。
- `bountygrid analyze -program <id> -evidence <ids> -raw-dir .evidence` 是只读候选
  分析：读取已捕获的 Evidence（可同时给 scope/rules 证据）和真实 scope 资产，
  调用本地模型产出 `candidates[]` 假设（title/asset_id/evidence_ref/hypothesis/
  severity/confidence/missing_evidence），**不发任何新请求，也不产生 finding**。
  它只用于人审前的线索整理。输出前会做 grounding：候选必须提到具体 host，
  host 必须在 program scope 内，且 `asset_id` 必须对应提到的 host；否则进入
  `rejected[]` 并写明原因。HTTP Evidence 现在保存脱敏后的 response headers。
```

`Authorization`、`Evidence`、`AccountID` 不冻结在 `Config` 里：它们有有效期和
新鲜度，必须由调用方在每次 `Run` 时提供。

## 5. `HarnessExecutor`

```go
type HarnessExecutor struct {
    Harness   *harness.Harness
    Actor     domain.ActorRef
    AccountID domain.AccountID
    ProgramID domain.ProgramID
    Purpose   string
    Now       func() time.Time
}

func (e *HarnessExecutor) Execute(ctx context.Context, p reliability.ActionProposal) (reliability.ExecutionResult, error)
```

映射规则：

1. `domain.ActionRequest{ID, Actor, AccountID, ProgramID, AssetID: p.AssetID,
   Action: p.Action, Parameters: p.Parameters, Purpose, RequestedAt,
   IdempotencyKey}`。
2. `IdempotencyKey` 只对 `RequiresReceipt()` 的工具生成（harness 新增
   `RequiresReceipt(toolName)`），使用
   `StableID("idem", p.ID, action, tool, HashArgs(params))`。重放同一提案必须
   命中同一回执；只读工具不创建回执。
3. 调用 `Harness.Execute(ctx, p.Tool, gateway.EvaluateInput{Request, Now})`。
4. `decision.Decision != ALLOW` → 返回 `FailureSignature{ErrorClass: "POLICY_DENIED"}`
   和 observation；不能把 DENY 当作工具错误重试。
5. 工具错误：`domain.ErrNotSent` 类可重试；其余按 harness 的
   `AMBIGUOUS` 语义保留回执，等待人工对账。
6. 成功时只返回 `Observation{Content, Evidence}`；**不构造 `FactRecord`**。

## 6. 安全不变量

- 模型的输出不是授权：`Harness.Execute` 内的 `Evaluate/Authorize` 是唯一执行门。
- 模型不能自带 asset/action：`AssetID` 必须来自 `Authorization`/proposal 的权威
  资产；`Proposal.Validate` 与 `RankProposals` 仍然过滤。
- 数据类默认 `model.DataSensitive`；本地 provider 优先；远程升级仍需
  `PolicyResolver` 的显式 escalation。
- 工具写入仍受 `ToolSpec.WritePaths`/`MaxWriteBytes` 与执行前 allowlist 约束。
- 浏览器 sidecar 不进入 harness/模型边界：真实页面只由 `sync` 在外部抓取为
  Evidence；`EvidenceTool` 只读 allowlist 内、已脱敏、raw-root 内的证据。
- `VERIFIED_FACT` 只能由既有 promotion 产生；Executor 无权写入事实或验证。

## 7. 失败与停止

| 情形 | 结果 |
|---|---|
| proposer 拒答/非法 JSON/空答案 | proposer error；已计费 usage 先 checkpoint；Run 返回错误 |
| 无提案 | `NO_PROPOSALS` |
| 无授权/无预算提案 | `NO_ALLOWED_PROPOSALS` |
| 工具 DENY | `FailureSignature(POLICY_DENIED)` → 下一轮上下文 |
| 重复/无进展 | `STALLED` + `DetectorAction` |
| 预算耗尽 | `BUDGET_EXHAUSTED` → `PARKED` |
| `VERIFIED_FACT` 出现 | `COMPLETED`，checkpoint 后不再 resume |

## 8. 测试计划

- `HarnessExecutor`：fake `Gate`/registry 下验证 ALLOW/DENY、idempotency key
  只对副作用工具生成、DENY 映射为 `POLICY_DENIED`、工具结果映射为 observation。
- `Worker`：fake proposer + fake executor 的 Loop 集成；`MaxSteps`、`STALLED`、
  `COMPLETED` 三条路径；store checkpoint 与 Lease。
- 真实模型：opt-in `BOUNTYGRID_LIVE_MODEL=1`，只使用只读/合成工具，不触网。
- 回归：现有 `go test ./...`、`go vet ./...`、`go build ./...`。

## 9. 分阶段

1. **M1（已完成）**：`internal/research` 库 + 测试，无 CLI、无后台循环。
2. **M2（已完成）**：`bountygrid research` CLI，单次 Run、显式 `-max-steps`、
   操作者 authz、Evidence 加载与 file session checkpoint。PostgreSQL session
   store 未实现（FileSessionStore 已是单机原子持久化）。
3. **M3（已完成）**：`PromotingExecutor` + `-promotion`：先由 verifier 产生并
   持久化 `VERIFIED`，再把 durable receipts 转成 `VERIFIED_FACT`，由
   `VerifiedFactGoal` 触发 `COMPLETED`。真实验证输入仍由操作者提供；生产化的
   verification/promotion 自动触发和多 session 调度仍待后续设计。

## 10. 开放问题

- `Authorization`/`Evidence` 的生产来源（store/authz）与刷新频率。
- 多 finding 会话是否应在首个 `VERIFIED_FACT` 后停止；当前 `VerifiedFactGoal`
  是单目标语义，多目标需要显式的 goal predicate。
- 模型调用预算（session token budget）与 `ModelCall` 货币预算的关系。
- 哪些只读工具可以在没有真实 program 的 dry-run 中使用。

## 11. 关联

- [`reliability.md`](reliability.md)：Session/Loop/ModelProposer/GoalReached。
- [`harness-model-router.md`](harness-model-router.md)：Harness 与 Action Gateway。
- [`model-audit.md`](model-audit.md)：Router、数据类、上下文与审计。
- [`authz.md`](authz.md)：授权与 fresh state 的复验。
