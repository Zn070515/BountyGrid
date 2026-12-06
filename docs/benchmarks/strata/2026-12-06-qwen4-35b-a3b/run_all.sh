#!/usr/bin/env bash
# Rerun every Strata deployment benchmark against the model currently served
# at 127.0.0.1:8080. Logs stay in raw/ next to the JSONL each script writes.
set -u
cd "$(dirname "$0")"
PY="D:/Dev/Strata/terminal/current/python/python.exe"
export PYTHONIOENCODING=utf-8
export NO_PROXY='127.0.0.1,localhost'
mkdir -p raw

run() {
  name="$1"; shift
  echo "START $name $(date -Is)"
  "$PY" -I -X utf8 "$@" > "raw/$name.log" 2>&1
  echo "END   $name exit=$? $(date -Is)"
}

run probe_thinking scripts/probe_thinking.py
run initial        scripts/run_test.py
run long32k        scripts/run_long32k.py
run fair           scripts/run_fair.py
run matrix         scripts/run_matrix.py
run thinking       scripts/run_thinking.py
echo "ALL DONE $(date -Is)"
