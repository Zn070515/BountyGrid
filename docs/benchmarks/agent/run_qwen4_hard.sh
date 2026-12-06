#!/usr/bin/env bash
# Docker-sandbox hard suite + hidden-check runs for qwen4-35b-a3b-balanced.
# Requires bountygrid-bench:py313 and bountygrid-bench:node24.
set -u
cd "$(dirname "$0")"
PY="D:/Dev/Strata/terminal/current/python/python.exe"
export PYTHONIOENCODING=utf-8
export NO_PROXY='127.0.0.1,localhost'
export CGO_ENABLED=1
mkdir -p runs

TASKS="t28_inventory_multifile t29_invoice_rounding t30_stats_feature t31_concurrent_queue t32_fast_pairs t33_grouping_capability t34_vote_ranking"
ADAPTER="python -I -X utf8 C:/Users/16275/Desktop/BountyGrid/docs/benchmarks/agent/runner/agent_openai_tools.py --workdir {workdir} --prompt-env BENCH_PROMPT --base-url http://127.0.0.1:8080/v1 --model qwen4-35b-a3b-balanced --max-steps 60 --allowed-files {allowed_files}"

run() {
  name="$1"; shift
  echo "START $name $(date -Is)"
  "$@" > "runs/$name.log" 2>&1
  echo "END   $name exit=$? $(date -Is)"
}

run hard-on "$PY" -I -X utf8 runner/run_task.py --tasks $TASKS --arm external \
  --sandbox docker --agent-backend adapter --agent-cmd "$ADAPTER" \
  --out runs/hard-qwen4-on.jsonl
run hard-off "$PY" -I -X utf8 runner/run_task.py --tasks $TASKS --arm external \
  --sandbox docker --agent-backend adapter --agent-cmd "$ADAPTER --no-thinking" \
  --out runs/hard-qwen4-off.jsonl

# Hidden probes for the two tasks that already had sandbox_image before the hard suite.
run hidden-on "$PY" -I -X utf8 runner/run_task.py --tasks t01_calc_fix t26_money_rounding \
  --arm external --sandbox docker --agent-backend adapter --agent-cmd "$ADAPTER" \
  --out runs/hidden-qwen4-on.jsonl
run hidden-off "$PY" -I -X utf8 runner/run_task.py --tasks t01_calc_fix t26_money_rounding \
  --arm external --sandbox docker --agent-backend adapter --agent-cmd "$ADAPTER --no-thinking" \
  --out runs/hidden-qwen4-off.jsonl

echo "ALL HARD SUITES DONE $(date -Is)"
