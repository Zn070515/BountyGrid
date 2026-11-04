# Hard suite design (2026-11-02)

The v2 coding tasks saturated: basic and enhanced groups were 100%, and the
real-task group mostly separated around termination rather than correctness.
This note records the benchmark-design research behind t28–t31 and the gaps
that remain.

## What the strong benchmarks do

| Benchmark | Design lesson we adopted |
|---|---|
| SWE-bench / SWE-bench Verified | FAIL_TO_PASS + PASS_TO_PASS; the agent never sees the tests; base commit freezes the pre-fix state; human validation filters underspecified prompts and unfair tests. |
| SWE-bench Pro | Long-horizon, multi-file tasks (average ~107 lines across 4 files); held-out repositories reduce contamination; frontier Pass@1 drops below 25%. |
| Terminal-Bench 2.0 | A task is instruction + environment + tests + oracle + time limit; tests check the final state, not the trajectory; a null agent must fail; adversarial audits hunt for test bypasses. |
| SWE-Lancer | Real, long-horizon work; models localize but often fail root cause; output is not the same as a shipped fix. |
| Aider Polyglot | Recalibrate difficulty until strong models land in a useful band instead of saturating; allow a bounded retry; report edit-format compliance and cost. |
| SWE-smith | Multi-site bugs (combining validated faults) create harder tasks; issue text should be symptom-level, not a patch description. |

## Mapping to t28–t31

| Task | Design choice | Why it is harder |
|---|---|---|
| `t28_inventory_multifile` | Two coupled layers (`store`, `report`) + 6 hidden cases | A local fix in one layer leaves the public and hidden behaviors inconsistent. |
| `t29_invoice_rounding` | Round once at the invoice layer, not per line + 4 hidden cases | The obvious fix at the wrong layer passes some cases and fails multi-line and negative invoices. |
| `t30_stats_feature` | Stub `stdev` + off-by-one rolling window across `core`/`window`/`report` + 6 hidden cases, 60 steps | Requires a multi-file feature, not a one-line patch; budget pressure is real. |
| `t31_concurrent_queue` | Capacity check plus a hidden 8-thread stress | A single-thread fix passes the visible tests; the hidden stress checks capacity, consumed items and errors. |
| `t32_fast_pairs` | Missed adjacent pairs plus a quadratic scan; hidden test file mounted only at acceptance | The visible tests catch the missing pairs; the hidden test requires the exact count for 30k values in under two seconds. |
| `t33_grouping_capability` | Real ArtFlow-Plus `fe97375` domain feature; hidden Vitest suite; Node 24 | The agent sees the real design spec and a smoke test, not the 11-case hidden suite; it must implement the capability, compiler, manifest and partition rules from scratch. |
| `t34_vote_ranking` | Real ArtFlow-Plus `ac8a7cb` publishing feature; hidden Vitest suite; Node 24 | The agent must add vote-result ranking with shared ranks, decouple publishing from competition, and extend the manifest; the hidden suite covers ranking, validation and composition. |

Controls for each task:

- **Oracle** applies the intended patch; public and hidden checks pass.
- **Mock** changes nothing; public or hidden checks fail.
- **Baseline gate** requires the fixture to fail the way the task declares.
- **Hidden probe** runs only in the acceptance container; the agent container
  never mounts `/probe`, and `expect` values never leave the host.

## Results (Strata IQ3_S, 2026-11-02)

| Task | on | off |
|---|---|---|
| t28_inventory_multifile | success, 14 steps / 55.7 s | success, 5 / 12.0 s |
| t29_invoice_rounding | success, 12 / 45.1 s | success, 5 / 10.7 s |
| t30_stats_feature | success, 7 / 18.4 s | success, 5 / 11.9 s |
| t31_concurrent_queue | success, 13 / 80.2 s | success, 28 / 49.4 s |
| t32_fast_pairs | success, 20 / 114.9 s | success, 29 / 46.8 s |

All 10 runs had `functional_pass`, `hidden.pass` and `STOPPED_NORMALLY`.
IQ3_S therefore still solves this tier; the suite is not yet discriminating
for this model. t31/t32 also show the off mode spending more steps than on.

`t33` and `t34` are the first real ArtFlow-Plus domain tasks and the first
Node/Vitest tasks. Their oracle/mock controls pass (hidden 1/1 vs 0/1), but
the IQ3_S runs are pending: with Strata at 128k context the GPU is at
23.2/24.5 GB and the long-context t33 runs returned model API errors
(`TOOL_ERROR`), not task results. Rerun them after the resource settings are
stable or with a 64k context.

## What is still missing

1. **Repository-level source hidden tests.** t32 and t33 mount hidden test
   files (`benchmark/hidden/<task>`) only in the acceptance container; t28–t31
   still use the pure-call probe. Wiring source tests into the multi-file tasks
   is the next step.
2. **Explicit PASS_TO_PASS sets.** Visible tests guard some regressions, but
   we do not name a P2P set in the task JSON.
3. **Long-horizon and performance tasks.** A 100+ line, four-file feature and
   a complexity-bound task are represented only indirectly (t30's 60 steps,
   t31's stress).
4. **Contamination and leakage checks.** Local tasks are synthetic, but the
   harness should still verify that the agent container cannot see hidden
   inputs, golden patches, git history or task metadata.
5. **Adversarial cheat audit.** Terminal-Bench-style "cheating agent" runs
   should try to special-case public tests or tamper with the acceptance path.
6. **Task calibration.** Four hard tasks are not enough to estimate pass
   rates; add more instances and run oracle/mock after every change.

## Sources

- SWE-bench Verified: <https://openai.com/index/introducing-swe-bench-verified/>
- SWE-bench Pro: <https://arxiv.org/abs/2509.16941>
- Terminal-Bench: <https://huggingface.co/papers/2601.11868>
- SWE-Lancer: <https://arxiv.org/abs/2502.12115>
- Aider Polyglot: <https://aider.chat/2024/12/21/polyglot.html>
- SWE-smith: <https://arxiv.org/abs/2504.21798>
