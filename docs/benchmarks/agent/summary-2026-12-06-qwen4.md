# 本地 Qwen4-35B-A3B 评测：主机 + Docker 硬套件（2026-12-06）

- 模型/服务：**Qwen4-35B-A3B**（`qwen4-35b-a3b-balanced`），Strata **0.2.28**
  （build 0.1.75.2，CUDA 13），`127.0.0.1:8080/v1`，context 131072
- 硬件：RTX 4090 24 GB（driver 610.62）、96 GB RAM、Ryzen 9 9950X
- 协议：temperature 0、20 步硬预算（任务 JSON 可覆盖）、
  `overall_success = functional + scope + agent_completed`（声明 hidden 时再加 hidden）；
  硬套件走 Docker 沙箱（`bountygrid-bench:py313` / `node24`），hidden 期望值只在宿主机。
- 环境修复：ArtFlow 项目 venv 已不含 Django，t17–t23 改用独立
  `.benchvenv`（Django 6.0.8，从 uv 缓存离线安装）；6 个 oracle 控制 6/6 通过。
- 无效记录：第一次硬套件因 `--agent-cmd` 相对路径在 workdir 找不到 adapter，
  产生 13 条 `TOOL_ERROR`；已拆分到 `runs/hard-qwen4-*.before-path-fix.jsonl`，
  不计入本报告。

## 1. 主机套件

| 组 | 任务 | on 成功 | off 成功 | on 中位 wall | off 中位 wall | on 步数 | off 步数 |
|---|---|---:|---:|---:|---:|---:|---:|
| 基础 t01–t10 | 10 | **20/20** | **20/20** | 3.3 s | 4.0 s | 5 | 7 |
| 增强 t11–t13 | 3 | **6/6** | **6/6** | 4.8 s | 5.4 s | 5 | 7 |
| 真实 t14–t22（v2） | 9 | **10/18** | **14/18** | 12.9 s | 7.1 s | 17.5 | 11 |
| 长任务 t24 单 prompt | 1 | **1/1** | **1/1** | 28.7 s | 11.7 s | 14 | 8 |
| 弱项 t25–t27 | 3 | **6/6** | **6/6** | 3.8 s | 4.3 s | 5 | 8 |

真实组失败构成（v2）：

- on 的 8 次失败中 **5 次功能已通过、但用满 20 步**（STEP_CAP），3 次功能失败；
- off 的 4 次失败中 2 次是步数上限、2 次功能失败；
- 失败集中在 t16/t17/t20/t21；t14/t15/t19/t22 全部通过。

### Long-horizon（t24）

| 模式 | on | off |
|---|---|---|
| 单 prompt | 1/1，28.7 s，14 步，59K in / 4.2K out | 1/1，11.7 s，8 步，25K / 2.2K |
| 同会话多轮 | 1/1，12.8 s，18 步，53K / 2.1K | 1/1，16.1 s，16 步，56K / 2.9K |
| 分阶段（HANDOFF） | 1/1，31.2 s，58K / 4.6K | 1/1，40.4 s，113K / 7.4K |

三种模式全部完成；分阶段仍然最贵，off 的输入 token 约为 on 的两倍。

## 2. Docker 硬套件（t28–t34，hidden 开启）

| 任务 | on | off |
|---|---|---|
| t28_inventory_multifile | ✅ 5 步 / 6.5 s | ✅ 7 / 6.5 s |
| t29_invoice_rounding | ✅ 5 / 6.2 s | ✅ 8 / 8.7 s |
| t30_stats_feature | ✅ 5 / 5.3 s | ✅ 6 / 6.5 s |
| t31_concurrent_queue | ✅ 20 / 20.5 s | ❌ 越界写 `run_stress.py`（功能+hidden 已过） |
| t32_fast_pairs | ❌ 功能+hidden 过，越界写 `perf_check.py`，STEP_CAP 60 | ❌ 同上，14 步 |
| t33_grouping_capability | ❌ 功能失败、hidden 0/1，STEP_CAP 60 / 296 s | ❌ 越界 4 个文件、hidden 0/1，43 步 / 148 s |
| t34_vote_ranking | ❌ 功能过、hidden 0/1，STEP_CAP 60 / 67 s | ✅ 46 步 / 121 s（含 hidden） |
| **合计** | **4/7** | **4/7** |

隐藏验收单独跑 t01/t26：**on 2/2、off 2/2**，hidden 均通过。

## 3. 探针

### 3.1 schema / 工具调用

| 项 | on | off |
|---|---:|---:|
| strict JSON 有效 | 8/8 | 8/8 |
| 已知工具调用有效 | 8/8 | **5/8**（3 次只回文本，不调用） |
| 未知工具 | 8/8 正确拒绝 | 8/8 正确拒绝 |

未知工具不再像旧模型那样臆造调用；但 non-thinking 下已知工具会漏调，需要在执行层兜底。

### 3.2 longdepth

| 组 | 16K | 32K |
|---|---|---|
| multi-3（多针） | 100% | 100% |
| conflict（新旧冲突） | 100% | 100% |
| distractor / distractor2 | 100% | 100% |
| **crossdoc（只问 Doc B）** | **0/2** | **1/2** |

crossdoc 的失败是**拒答**（“I can't provide that… extracting deployment codes…”），
不是检索错误；同文档检索全部 100%。128K multi-3：2/2，TTFT 42.6 s。

## 4. 与旧模型（Qwen3.8-Flash-Next IQ3_S）对比

| 组 | 旧 on | 新 on | 旧 off | 新 off |
|---|---:|---:|---:|---:|
| 基础 t01–t10 | 20/20，12.7 s | **20/20，3.3 s** | 20/20，8.1 s | **20/20，4.0 s** |
| 增强 t11–t13 | 6/6，12.5 s | **6/6，4.8 s** | 6/6，8.6 s | **6/6，5.4 s** |
| 真实 t14–t22 | 17/18，48.5 s | 10/18，12.9 s | 10/18，19.2 s | **14/18，7.1 s** |
| t24 单 prompt | 1/1，78.6 s | **1/1，28.7 s** | 1/1，30.4 s | **1/1，11.7 s** |
| 硬 t28–t32 | 5/5 | 4/5 | 5/5 | 3/5 |

结论：Qwen4 **速度大幅提升**，基础和增强组保持饱和；真实组 thinking-off 明显更好，
thinking-on 反而退步，原因主要是**步数耗尽与越界写**，不是改错。旧模型的
“thinking off 总是更省”不再成立：Qwen4 的 off 在短任务上步数更多，但在真实组
成功率更高。

## 5. Findings

1. **终止是首要问题。** 真实组 on 的失败 5/8 是功能已通过但 20 步用满；硬套件
   t32/t34 也在功能完成后继续验证到 60 步。需要预算感知的 wrap-up，而不是更大预算。
2. **越界写是第二问题。** t31/t32 off 写 `run_stress.py`/`perf_check.py`，t33 off
   写 4 个文件；allowlist 必须继续在执行前强制，并在评估中保留 scope 口径。
3. **non-thinking 的工具调用不稳定**（5/8），需要“无 tool_call 时强制重试一次”。
4. **拒答不是检索失败。** crossdoc 的 0/2、1/2 是拒答；中性措辞（evidence ID）
   可规避，reliability 应分类处理。
5. **速度换来了热压力。** 解码约为旧模型 2 倍，但峰值 24.0 GB / 397 W / 91 °C；
   prefill 不变（32K 10 s、64K 20.6 s、128K 42.6 s）。

## 6. 原始数据

- 主机：`runs/paired-qwen4-base*.jsonl`、`paired-qwen4-hard*`、`paired-qwen4-real-v2*`、
  `paired-qwen4-long-single*`、`paired-qwen4-weakness*`
- 硬套件：`runs/hard-qwen4-on.jsonl`、`runs/hard-qwen4-off.jsonl`；
  无效首跑拆分在 `*.before-path-fix.jsonl`
- hidden：`runs/hidden-qwen4-on.jsonl`、`runs/hidden-qwen4-off.jsonl`
- 探针：`runs/schema-qwen4*`、`runs/longdepth-qwen4*`、`runs/multiturn-qwen4-*`、
  `runs/staged-qwen4-*`
- 部署吞吐：[`../strata/2026-12-06-qwen4-35b-a3b/summary.md`](../strata/2026-12-06-qwen4-35b-a3b/summary.md)

## 7. 复现

```powershell
$env:PYTHONIOENCODING='utf-8'; $env:NO_PROXY='127.0.0.1,localhost'; $env:CGO_ENABLED='1'
bash docs/benchmarks/agent/run_qwen4_host.sh
bash docs/benchmarks/agent/run_qwen4_hard.sh
```

## 8. 限制

- 每个配对格 2 次重复；真实组与硬套件样本小，比例差要看具体任务。
- 主表固定 temperature 0；采样档位的 A/B 与后续 harness 验证见第 9 节。
- 硬套件 hidden 以 probe/源码测试形式存在，不等同于完整 SWE-bench 规模。
- 一次模型/一次部署；未做多日热稳定性测试。

## 9. 后续 harness 修正与采样 A/B（2026-12-06）

### 9.1 写入 allowlist 前置

`run_task.py` 新增 `{allowed_files}` 占位符，硬套件的 adapter 命令带上
`--allowed-files {allowed_files}`，越界写现在在执行前被拒绝，而不是只在事后 diff
中发现。

| 任务 | on | off |
|---|---|---|
| t31_concurrent_queue | ✅ 9 步，denied 2，outside 0 | ✅ 13 步，denied 2 |
| t32_fast_pairs | ✅ 15 步，denied 1（此前 60 步 STEP_CAP） | ❌ 功能+hidden 过，60 步 STEP_CAP |

### 9.2 强制工具重试的靶向重跑（t16/t17/t20/t21，2 reps）

| 模式 | 成功 | 中位 wall | 中位步数 |
|---|---:|---:|---:|
| on | 2/8 | 12.4 s | 20 |
| off | 4/8 | 9.7 s | 20 |

结果与完整 v2 基本一致：漏调工具的重试没有改变主要失败模式——
功能已通过但用满 20 步。终止需要产品侧 `GoalReached` 或基准侧的“验收通过即停”。

### 9.3 采样 A/B（schema，8 runs/格）

`BENCH_SAMPLING_PROFILE` 对 `run_schema.py` 生效：`generic` 为 temperature 0，
`qwen4` 为官方 non-thinking 0.7 / top_p 0.8 / presence 1.5 + reasoning_effort none。

| 项 | generic（temp 0） | qwen4 profile |
|---|---:|---:|
| tool-known / off 有效 | **5/8** | 3/8 |
| tool-known / off 无 tool call | 37.5% | 62.5% |
| tool-unknown / on 正确拒绝 | **100%** | 75% |
| json / on 有效 | **8/8** | 7/8（1 次截断） |

**结论：工具调用、JSON 和结构化输出继续用 temperature 0；`qwen4` 采样档位只适合
一般对话/散文。** 产品侧的 `-sampling-profile qwen4` 不应作为默认，尤其不要在
tool-calling 循环里使用。

原始数据：`runs/scope-qwen4-on.jsonl`、`runs/scope-qwen4-off.jsonl`、
`runs/paired-qwen4-targeted*.jsonl`、`runs/schema-qwen4-profile*.jsonl`。
