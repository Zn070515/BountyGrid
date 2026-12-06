# Research Worker 最小装配设计

> 状态：M1 已实现（`internal/research` 库 + 测试，无 CLI）。目标是把已经存在的
> `reliability.Loop`、`reliability.ModelProposer` 和 `harness.Harness` 装成一个
> 可运行的研究会话，不新增自主调度、不新增真实扫描工具、不改变
> Policy/Verification 的权威边界。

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
| `worker_test.go` | `MaxSteps`、`GoalReached`、无效配置、nil session 的循环测试 |
| `executor_test.go` | ALLOW、DENY、未知工具、idempotency key 的单测 |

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
    Store    reliability.SessionStore
    Proposer reliability.Proposer       // 通常是 *reliability.ModelProposer
    Harness  *harness.Harness
    Actor    domain.ActorRef
    ProgramID domain.ProgramID
    Purpose   string
    MaxSteps  int
    Detector  *reliability.LoopDetector
    GoalReached func(*reliability.ResearchSession, reliability.ExecutedStep) bool
}

type RunInput struct {
    Session       *reliability.ResearchSession
    AccountID     domain.AccountID
    Authorization reliability.Authorization   // 每次 Run 重新提供
    Evidence      []reliability.EvidenceView  // 每次 Run 重新策展
    ContextBudget reliability.ContextBudget
}

func New(cfg Config) (*Worker, error)
func (w *Worker) Run(ctx context.Context, in RunInput) (reliability.LoopResult, error)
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
2. **M2**：`bountygrid research -run` CLI：DB session store、Authorization/Evidence
   来源、单次 Run、显式 `-max-steps` 与超时。
3. **M3**：验证步骤与 promotion 接线，真正产生 `VERIFIED_FACT` 并让
   `VerifiedFactGoal` 生效；之后才考虑多 session 调度。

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
