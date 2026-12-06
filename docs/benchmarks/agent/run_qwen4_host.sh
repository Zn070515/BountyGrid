#!/usr/bin/env bash
# Rerun every host-mode agent benchmark against the model served at
# 127.0.0.1:8080 (qwen4-35b-a3b-balanced). Each suite writes its own
# runs/*-qwen4* JSONL/summary plus a .log of stdout.
set -u
cd "$(dirname "$0")"
PY="D:/Dev/Strata/terminal/current/python/python.exe"
export PYTHONIOENCODING=utf-8
export NO_PROXY='127.0.0.1,localhost'
export CGO_ENABLED=1
mkdir -p runs

run() {
  name="$1"; shift
  echo "START $name $(date -Is)"
  "$@" > "runs/$name.log" 2>&1
  echo "END   $name exit=$? $(date -Is)"
}

# 1. paired base t01-t10 (+ t04/t10 scope A/B inside the runner)
BENCH_TASKS='t01_calc_fix,t02_textutil_fix,t03_inventory_restock,t04_inventory_refactor,t05_gocalc_bugfix,t06_counter_race,t07_window_bugfix,t08_paging_feature,t09_ringbuf_feature,t10_reporting_refactor' \
BENCH_REPS=2 BENCH_OUT=runs/paired-qwen4-base.jsonl BENCH_SUMMARY=runs/paired-qwen4-base-summary.json \
run paired-base "$PY" -I -X utf8 runner/run_paired.py

# 2. paired enhanced t11-t13
BENCH_TASKS='t11_shapes_interface,t12_billing_cycle,t13_tickets_state' \
BENCH_REPS=2 BENCH_OUT=runs/paired-qwen4-hard.jsonl BENCH_SUMMARY=runs/paired-qwen4-hard-summary.json \
run paired-enhanced "$PY" -I -X utf8 runner/run_paired.py

# 3. paired real project slices t14-t22
BENCH_TASKS='t14_cadipy_units,t15_offipy_aesthetic,t16_chemrealm_math,t17_artflow_business_rules,t18_artflow_core_policies,t19_artflow_file_policies,t20_artflow_authority,t21_artflow_delivery,t22_artflow_private_package' \
BENCH_REPS=2 BENCH_OUT=runs/paired-qwen4-real.jsonl BENCH_SUMMARY=runs/paired-qwen4-real-summary.json \
run paired-real "$PY" -I -X utf8 runner/run_paired.py

# 4. paired long single-prompt t24
BENCH_TASKS='t24_longlib_full' \
BENCH_REPS=1 BENCH_OUT=runs/paired-qwen4-long-single.jsonl BENCH_SUMMARY=runs/paired-qwen4-long-single-summary.json \
run paired-long-single "$PY" -I -X utf8 runner/run_paired.py

# 5. weakness suite t25-t27
BENCH_TASKS='t25_ledger_termination,t26_money_rounding,t27_config_concurrency' \
BENCH_REPS=2 BENCH_OUT=runs/paired-qwen4-weakness.jsonl BENCH_SUMMARY=runs/paired-qwen4-weakness-summary.json \
run paired-weakness "$PY" -I -X utf8 runner/run_paired.py

# 6. long-context depth probe
BENCH_DEPTH_OUT=runs/longdepth-qwen4.jsonl BENCH_DEPTH_SUMMARY=runs/longdepth-qwen4-summary.json \
run longdepth "$PY" -I -X utf8 runner/run_longdepth.py

# 7. long-horizon task t24: same-session multi-turn and staged handoff
run multiturn-on "$PY" -I -X utf8 runner/run_multiturn.py \
  --out runs/multiturn-qwen4-on.jsonl --summary runs/multiturn-qwen4-on-summary.json
run multiturn-off "$PY" -I -X utf8 runner/run_multiturn.py --no-thinking \
  --out runs/multiturn-qwen4-off.jsonl --summary runs/multiturn-qwen4-off-summary.json
run staged-on "$PY" -I -X utf8 runner/run_staged.py --reps 1 \
  --out runs/staged-qwen4-on.jsonl --summary runs/staged-qwen4-on-summary.json
run staged-off "$PY" -I -X utf8 runner/run_staged.py --no-thinking --reps 1 \
  --out runs/staged-qwen4-off.jsonl --summary runs/staged-qwen4-off-summary.json

echo "ALL HOST SUITES DONE $(date -Is)"
