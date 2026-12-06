# Qwen4-35B-A3B：模型画像与针对性措施（2026-12-06）

> 依据：本机 Strata 0.2.28 实测（`docs/benchmarks/strata/2026-12-06-qwen4-35b-a3b/`、
> `docs/benchmarks/agent/runs/*-qwen4*`）+ 官方模型卡 / vLLM recipe / 已知 issue。
> 这是模型与部署的证据记录，不是 BountyGrid 的领域规则。

## 1. 模型事实

| 项 | 值 |
|---|---|
| 发布 | 2026-12-04，Apache 2.0，Qwen4 系列首个开放权重模型 |
| 参数 | 35B 总参数，约 3B 激活/token；另有约 20B n-gram embedding 与 2B MTP |
| 结构 | 40 层 = 10 组（3× Gated DeltaNet + 1× Qwen Sparse Attention），每组后接 MoE；256 routed experts（top-8）+ 1 shared |
| 上下文 | 原生 1,048,576；本机 Strata 部署为 **131,072** |
| 模态 | 原生文本/图像/视频；本机服务 `images:false`，仅文本 |
| 思考 | `reasoning_effort` = `xhigh` / `high`（默认）/ `low` / `none`；模板内部用 `<think>…</think>` |
| 工具调用 | XML `<tool_call><function=…><parameter=…>`；vLLM 需 `--tool-call-parser qwen4 --reasoning-parser qwen4` |
| 多轮 | 模板默认 `preserve_thinking=true`；官方建议把上一轮 `reasoning_content` 回传给下一轮 |
| 官方采样 | thinking：temp 1.0 / top_p 0.95 / top_k 20；non-thinking：temp 0.7 / top_p 0.8 / top_k 20 / presence_penalty 1.5 / min_p 0 |

### 已知坑（直接影响 agent）

vLLM issue #72149：`reasoning_effort=low|high` 的多轮工具调用会在前几轮后把
`reasoning_tokens` 掉到 0，然后无限循环调用工具；`reasoning_effort="none"`
（不是 `"off"`）可以稳定完成（17–45 轮 vs 160–250 轮后触顶）。该 issue 针对
vLLM + `--reasoning-parser qwen4`，Strata 的实现不同，但“默认给多轮工具循环关思考、
或至少设置显式 effort”仍是低风险策略。

## 2. 本机实测（Qwen4-35B-A3B，Strata 0.2.28，RTX 4090 24 GB）

### 2.1 吞吐与长上下文

| 指标 | 旧模型 Qwen3.8-Flash-Next IQ3_S | Qwen4-35B-A3B |
|---|---:|---:|
| 短输出解码（64–256 tok） | 112–121 tok/s | **201–229 tok/s** |
| 1024–2048 输出 | 98–106 tok/s | **226–245 tok/s** |
| structured / code / prose | 108 / 88 / 88 tok/s | **235 / 205 / 161 tok/s** |
| prefill（≥8K） | ~3.3K tok/s | ~3.1–3.3K tok/s |
| TTFT 16K / 32K / 64K | 4.9 / 9.7 / 19.5 s | 4.9 / 10.0 / **20.6 s** |
| 128K TTFT | — | **42.6 s**（multi-needle 2/2） |
| 峰值 VRAM / 功耗 / 温度 | 23.5 GB / 330 W / 79 °C | **24.0 GB / 397 W / 91 °C** |

结论：解码约翻倍；prefill 与 TTFT 基本不变，长上下文仍是 prefill 主导；热与
显存余量更紧（约 0.5 GB 余量）。

### 2.2 正确性与代理行为

| 探针 | 结果 |
|---|---|
| 16K/32K 单针检索 | 100%（off 18/18，on 12/12） |
| strict JSON | 100%（off 10/10，on 5/5） |
| tool-known / tool-unknown | on 8/8 / 8/8；**off 5/8 tool-known（3 次只回文本不调工具）**；unknown 工具 100% 正确拒绝（旧模型会臆造工具） |
| longdepth 多针/冲突/干扰 | 100% |
| **cross-doc（只问 Doc B）** | **16K 0/2，32K 1/2，均为拒答（非答错）** |
| 基础 t01–t10 | on 20/20，off 20/20；中位 3.3 s / 5 步（on）vs 4.0 s / 7 步（off） |
| 增强 t11–t13 | on/off 均 6/6；4.8 s / 5.4 s |
| 长任务 t24 单 prompt | on 28.7 s、14 步；off 11.7 s、8 步（均通过） |
| 多轮 t24 | on 12.8 s、18 步；off 16.1 s、16 步（均通过） |
| 分阶段 t24 | on 31.2 s / 58K in；off 40.4 s / 113K in（均通过） |
| 弱项 t25–t27 | 12/12 |
| 硬套件 t28–t34（Docker+hidden） | on 4/7，off 4/7；t31/t32 越界写 helper 脚本，t32/t34 功能完成后步数耗尽；t34 仅 off 完成 |

关键行为变化：

1. **thinking off 不再总是更省。** 基础/增强/弱项组 off 反而步数更多（7 vs 5）、
   输入 token 更多；多轮任务 off 也更慢。旧模型“off 永远更便宜”的经验不能直接沿用。
2. **cross-doc 的失败是拒答，不是检索错误。** 16K 两次、32K 一次的 `answer` 是
   “I can't provide that… extracting deployment codes…”，即模型把“从文档里找
   deployment code”判成了泄密并拒绝；同文档多针、冲突、干扰组都是 100%。因此
   这不是上下文能力弱，而是**敏感措辞触发的拒答**。产品提示应使用中性的
   evidence ID/字段名，避免“deployment code”“secret”等词；reliability 层要把
   refusal 单独分类，不要当成错误答案重试。
3. **non-thinking 下工具调用有 3/8 漏调。** 需要在执行层做一次强制校验/重试，而不是只靠提示词。
   硬套件进一步显示两类执行问题：**越界写**（t31/t32 写 `run_stress.py`/`perf_check.py`，
   t33 写 4 个文件）和**功能完成后继续验证到步数上限**（t32/t34）。前者应继续由
   执行前 allowlist 拦截，后者需要预算感知的 wrap-up。
4. **真实任务组首轮结果无效**：ArtFlow 的 `.venv` 已丢失 Django，t17/t18/t20/t21
   的验收是 ImportError 而非模型失败。已建独立 `.benchvenv`（Django 6.0.8）并重跑。
5. **官方 non-thinking 采样不适合工具/JSON。** 8 次/格 A/B：temperature 0 对
   tool-known/off 是 5/8，官方 0.7/0.8/1.5 是 3/8；未知工具正确拒绝 100% vs 75%；
   json/on 8/8 vs 7/8。工具、JSON、结构化调用保持 temperature 0，`qwen4` 档位只
   用于一般对话/散文。
   修复后：**on 10/18、off 14/18**。on 的 8 次失败中 **5 次功能已通过但用满 20 步**，
   3 次功能失败；off 的 4 次失败中 2 次是步数上限、2 次功能失败。
   Qwen4 的主要问题从“改不对”变成“改对了但不会停”——需要终止/循环检测，
   而不是更大的步数预算。

## 3. 针对性措施

### 3.1 已实施（BountyGrid）

- `internal/model/openai` 新增 `SamplingProfile`（`generic`/`qwen4`）：
  - thinking：temperature 1.0 / top_p 0.95 / top_k 20；
  - non-thinking：temperature 0.7 / top_p 0.8 / top_k 20 / presence_penalty 1.5，
    并发送 `reasoning_effort:"none"`；
  - 显式 `-temperature` 优先；默认 `generic` 不改变现有 provider 行为。
- CLI 新增 `-sampling-profile` / `BOUNTYGRID_MODEL_SAMPLING_PROFILE`，并在
  `architecture/model-audit.md` 记录。
- 响应分类 `ANSWERED/REFUSED/EMPTY/TRUNCATED`，解析 `reasoning_content` 与
  `reasoning_tokens`；`-context-band interactive|batch` 把交互式调用限制在 32K。
- 文本拒答识别：`LooksLikeRefusal()`（短答案 + 明确拒答短语，中英文）把
  `I can't provide…` 这类回答归为 `REFUSED`，不计入 `Usable()`；它只是分类启发式。
- `internal/reliability` 新增 `LoopConfig.GoalReached`：一步执行后若目标已满足，
  立即以 `COMPLETED` 停止并 checkpoint，针对“功能通过后继续验证到步数上限”。
  `VerifiedFactGoal()` 直接以 `VERIFIED_FACT`（含完成回执与 VERIFIED 验证）为完成条件。
- 基准 adapter 新增“无 tool call 强制重试一次”，并记录 `forced_tool_retries`；
  runner 修复相对路径与依赖错误 baseline。
- 新增 `reliability.ModelProposer`：通过 Model Router 生成 1–3 个提案，
  固定 PLAN/temperature 0/ThinkingOff/INTERACTIVE，默认 SENSITIVE；拒答、
  空答案、截断或非法 JSON 直接失败并保留已计费用量。真实 Qwen4 smoke：291 in /
  105 out，0.87 s，返回合法 `READ_SCOPE`。
- `run_task.py` 新增 `{allowed_files}` 占位符；硬套件把 allowlist 传给 adapter，
  越界写在执行前被拒绝。t31/t32 重跑后 on 2/2、off 1/2（t32 off 仍 STEP_CAP）。

### 3.2 建议的下一批（按优先级）

1. **单飞（single-flight）本地 provider。** Strata 只有 1 个 slot；BountyGrid 的
   worker 并发会排队并放大 TTFT。给本地 provider 加默认并发 1（可配置），模型调用
   串行化，超时按队列等待计入。
2. **上下文档位。** 交互式规划/分析上限 32K（TTFT ≤10 s）；64K 需显式选择；
   128K 只用于批处理/离线（TTFT ~43 s）。ProviderInfo 已能表达上限，补一个策略层。
3. **空答案判定。** Qwen4 的 reasoning 可能吃满 `max_tokens`（finish=length）。
   现有 `Usable()` 已判空/截断；再把“reasoning 非空、content 为空”作为可诊断失败
   写进 trace/attempt，而不是当作正常 COMPLETED。
4. **cross-doc 证据锚定与拒答处理（部分完成）。** 拒答已能分类；下一步是在
   reliability 的 evidence context 给每份文档加稳定 `doc_id/section`，问题里要求
   输出 doc_id，并在 `REFUSED` 时用中性措辞重述一次。
5. **工具调用校验。** 对 non-thinking 的工具步骤，若返回无 tool_call，做一次
   “必须调用 read_file/inspect”重试；未知工具仍按 deny 处理。
6. **部署侧。** 单卡 24 GB 余量约 0.5 GB，避免与 Docker/CUDA 任务并发；91 °C
   可考虑 `nvidia-smi -pl ~330` 或提高风扇；128K 保持不变（再大会 OOM）。
   产品侧使用稳定前缀（system + evidence）以命中 prefix cache；基准里用 nonce 是
   为了测冷启动，不代表产品应如此。

## 4. 验收方式

- 新代码：`go test ./internal/model/openai ./cmd/bountygrid`；再用真实 Strata 跑
  `bountygrid model -call -thinking off -sampling-profile qwen4`，确认请求体带
  `top_p/top_k/presence_penalty/reasoning_effort`。
- 行为：用 t01/t10/t16/t21 各 2 次，比较 `-sampling-profile qwen4` 与 `generic`
  的步数、工具漏调与成功率；cross-doc 用 `run_longdepth.py` 的 crossdoc 组复测。

## 5. 来源

- [Qwen4-35B-A3B model card](https://huggingface.co/Qwen/Qwen4-35B-A3B)
- [vLLM recipe for Qwen4-35B-A3B](https://recipes.vllm.ai/Qwen/Qwen4-35B-A3B)
- [vLLM issue #72149 — reasoning_effort low/high tool loop](https://github.com/vllm-project/vllm/issues/72149)
- [Strata PR #7782 — Qwen4 template/effort/XML tool parsing](https://github.com/Niko1221/Strata/pull/7782)
- [Raschka architecture gallery — Qwen4 35B-A3B](https://sebastianraschka.com/llm-architecture-gallery/models/qwen4-35b-a3b/)
- [llm-stats — Qwen4-35B-A3B](https://llm-stats.com/models/qwen4-35b-a3b)
- 本机记录：[Strata 2026-12-06](../strata/2026-12-06-qwen4-35b-a3b/summary.md) ·
  [agent 2026-12-06](README.md)
