# Strata / Qwen4-35B-A3B — deployment benchmark rerun

- Date: 2026-12-06
- Deployment: **Strata 0.2.28** (build 0.1.75.2, CUDA 13), model **Qwen4-35B-A3B**
  (`qwen4-35b-a3b-balanced`), chat template packaged by Strata, context
  **131,072**, `127.0.0.1:8080`
- Defaults reported by `/props`: temperature 1.0, top_p 0.95, top_k 20, one slot
- Hardware: RTX 4090 24 GB (driver 610.62), 96 GB RAM, Ryzen 9 9950X,
  Windows 11 Pro for Workstations 26200
- This record reruns every pass in
  [`../2026-11-01-matrix`](../2026-11-01-matrix/summary.md) (initial, fair,
  matrix, thinking on/off, thinking-knob probe) against the new model. Scripts
  are copies with only the model id changed; raw JSONL and stdout logs sit in
  `raw/`.
- All prompts carry a unique nonce; `cached_tokens` was 0 in every measured run.
  Streaming is used; the server `timings` block is authoritative.

## 1. Initial pass (`scripts/run_test.py`, `run_long32k.py`)

| Test | Prompt tok | Output tok | Wall | Decode tok/s | Result |
|---|---:|---:|---:|---:|---|
| short-generation (2048) | 88 | 2048 | 12.31 s | 166.4 | complete, 2,290 content chars |
| code-review (2048) | 686 | 2048 | 11.95 s | 171.3 | complete, 1,773 content chars |
| long-context-16k | 12,548 | 56 | 4.16 s | 13.5 | `ZX-4471 @ section 137` |
| long-context-32k | 31,448 | 33 | 9.75 s | 3.4 | `` `ZX-4471 @ section 137` `` |

Both the 16K and 32K needles were answered correctly. The very low decode rate
on the long-context rows is an artifact of 33–56 output tokens; prefill and TTFT
are the meaningful numbers there.

## 2. Fair pass (`scripts/run_fair.py`)

3 runs per point, fixed budgets, cold prompts.

| Point | Output | TTFT | Prefill tok/s | Decode tok/s | Draft accept |
|---|---:|---:|---:|---:|---:|
| decode-256 | 256 | 0.2 s | 380.0 | 228.8 | 83.7% |
| decode-1024 | 1024 | 0.1 s | 174.5 | **245.3** | 93.4% |
| prefill-1k | ~30–101 | 0.4 s | 2,554.6 | 194.6 | 71.8% |
| prefill-4k | 30 | 1.2 s | 3,535.4 | 200.9 | 81.7% |
| prefill-16k | 79 | 4.9 s | 3,304.0 | 185.5 | 72.8% |
| prefill-32k | 33 | 10.1 s | 3,188.1 | 203.8 | 84.1% |

## 3. Thinking on: throughput matrix (`scripts/run_matrix.py`)

| Point | Prompt | Output | TTFT | Prefill tok/s | Decode tok/s | Draft |
|---|---:|---:|---:|---:|---:|---:|
| decode-64 | 55 | 64 | 0.2 s | 361.8 | 201.1 | 77.9% |
| decode-256 | 56 | 256 | 0.2 s | 372.7 | 206.0 | 79.1% |
| decode-1024 | 57 | 1024 | 0.2 s | 173.6 | 229.6 | 92.0% |
| decode-2048 | 57 | 2048 | 0.2 s | 95.5 | 225.7 | 88.0% |
| content-structured | 55 | 1024 | 0.1 s | 175.1 | 234.8 | 91.9% |
| content-prose | 60 | 1024 | 0.2 s | 244.8 | 161.4 | 56.8% |
| content-code | 61 | 1024 | 0.0 s | 279.9 | 204.6 | 79.1% |
| prefill-1k | 1,056 | 30 | 0.4 s | 2,509.6 | 167.8 | 64.1% |
| prefill-4k | 4,039 | 54 | 1.2 s | 3,423.2 | 215.1 | 81.6% |
| prefill-8k | 8,021 | 31 | 2.4 s | 3,327.7 | 201.5 | 84.7% |
| prefill-16k | 15,976 | 33 | 4.9 s | 3,272.4 | 210.3 | 86.4% |
| prefill-32k | 32,006 | 83 | 10.0 s | 3,198.1 | 194.7 | 77.2% |
| prefill-64k | 64,016 | 57 | 20.6 s | 3,127.2 | 179.4 | 80.1% |
| json-validity | 89 | 214 | 0.1 s | 1,885.6 | 167.3 | 64.3% |

- Decode stays in a **161–235 tok/s** band and no longer falls with output
  length: 201 at 64 tokens, 230 at 1024, 226 at 2048.
- Content type still drives MTP acceptance: structured 234.8 tok/s (draft 91.9%),
  code 204.6 (79.1%), prose 161.4 (56.8%).
- Prefill saturates at **~3.1–3.3K tok/s from 8K**; TTFT 4.9 s at 16K,
  10.0 s at 32K, 20.6 s at 64K — the same curve as the previous model.
- Strict JSON: **5/5 valid** with thinking on.

## 4. Thinking on/off (`scripts/run_thinking.py`)

### 4.1 Retrieval (16K/32K, needle at 10/50/90%)

| Pass | Runs | Accuracy | Output tokens |
|---|---:|---:|---:|
| thinking off, max_tokens 64 | 18 | **100%** (18/18) | 12–14 |
| thinking on, max_tokens 512 | 12 | **100%** (12/12) | 41–89 |

TTFT unchanged by mode: 4.9 s at 16K, 10.0 s at 32K.

### 4.2 Strict JSON

| Pass | Runs | Valid | Output tokens |
|---|---:|---:|---:|
| thinking off, max_tokens 256 | 10 | **100%** (10/10) | median 60 |
| thinking on, max_tokens 512 | 5 | **100%** (5/5) | median 214 |

### 4.3 Content decode with thinking off

| Content | Decode tok/s | Draft accept |
|---|---:|---:|
| structured (numbers) | **247.2** | 97.4% |
| code | 218.2 | 82.7% |
| prose | 169.9 | 60.5% |

### 4.4 Thinking-off latency probe (`scripts/probe_thinking.py`)

| Variant | Output | Wall | Result |
|---|---:|---:|---|
| baseline (thinking on) | 96 | 0.88 s | 351 reasoning chars, content empty at 96-token budget |
| `chat_template_kwargs.enable_thinking=false` | 15 | 0.22 s | no reasoning |
| `reasoning_effort:"none"` | 14 | 0.20 s | no reasoning |
| `reasoning_effort:"low"` | 36 | 0.32 s | 91 reasoning chars |
| top-level `enable_thinking=false` | 96 | 0.64 s | ignored; still reasons |

The same knobs work as on the previous model: use
`chat_template_kwargs.enable_thinking=false`, not the top-level field.

## 5. Peak resources

| Metric | This run | 2026-11-01 (Qwen3.8 IQ3_S) |
|---|---:|---:|
| VRAM | **24,009 MiB** max (of 24,564) | 23,500 MiB |
| Power | **396.6 W** | 330 W |
| GPU temperature | **91 °C** | 79 °C |
| RAM | 39.6% (~38 GB) | — |

The model leaves roughly **0.5 GB VRAM headroom** and runs hotter and closer to
the power limit than the previous quantization. Do not co-schedule another CUDA
workload.

## 6. Findings vs the previous model

1. **Decode roughly doubled.** 98–121 tok/s before, 161–235 tok/s now; the gain
   is largest on code and structured output. Prefill and TTFT are unchanged
   (~3.2K tok/s, 20.6 s at 64K), so long-context latency is still prefill-bound.
2. **Structured output is now 100% valid in both thinking modes** (previously
   thinking on was 4/5). Thinking off remains much cheaper (60 vs 214 output
   tokens on the JSON probe).
3. **Retrieval remains 100%** at 16K/32K in both modes.
4. **Thermals moved the other way.** The A3B model sustains higher throughput at
   the cost of 91 °C and ~397 W peak; monitor sustained runs.

## 7. Limitations

- One model/deployment/machine; 2–3 runs per throughput point.
- Prompt-cache benefit was deliberately excluded (nonces), so these are cold
  numbers.
- Short-answer decode rates are noisy; prefill/TTFT are the stable metrics for
  long-context points.
- Server version is the operator-reported **0.2.28**; the HTTP API does not
  expose a version endpoint.

## 8. Reproduce

```powershell
$env:PYTHONIOENCODING='utf-8'
bash docs/benchmarks/strata/2026-12-06-qwen4-35b-a3b/run_all.sh
```

Individual scripts:

```powershell
& 'D:\Dev\Strata\terminal\current\python\python.exe' .\docs\benchmarks\strata\2026-12-06-qwen4-35b-a3b\scripts\run_matrix.py
& 'D:\Dev\Strata\terminal\current\python\python.exe' .\docs\benchmarks\strata\2026-12-06-qwen4-35b-a3b\scripts\run_thinking.py
& 'D:\Dev\Strata\terminal\current\python\python.exe' .\docs\benchmarks\strata\2026-12-06-qwen4-35b-a3b\scripts\probe_thinking.py
```
