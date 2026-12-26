#!/usr/bin/env bash
# run.sh lines|script <file>: runs on the GitHub machine. lines: every line is its own command, all of them run, one failure makes the job red.
echo "@@BEGIN"
fail=0; n=0; sum="$RUNNER_TEMP/sum"; : > "$sum"
one() { # one <label> <command...>
  local t=$SECONDS log="$RUNNER_TEMP/one.log" rc
  echo "\$ $1"; shift
  "$@" > >(tee "$log") 2>&1; rc=$?; sleep 0.2
  n=$((n + 1)); [ $rc = 0 ] || fail=1
  local note=""; grep -q 'no tests to run' "$log" && note=" WARNING: a -run pattern matched no test in: $(grep 'no tests to run' "$log" | awk '{print $2}' | head -5 | tr '\n' ' ')"
  echo "$([ $rc = 0 ] && echo PASS || echo "FAIL($rc)") $((SECONDS - t))s ${LABEL}$note" >> "$sum"
}
if [ "$1" = script ]; then
  LABEL="script"; one "script" bash -eo pipefail "$2"
else
  while IFS= read -r l || [ -n "$l" ]; do
    case "$l" in ''|'#'*) continue;; esac
    if [ "$l" = "go vet ./..." ] && [ -f "$RUNNER_TEMP/lane/affected.py" ]; then   # the join and CI vet the whole tree
      python3 "$RUNNER_TEMP/lane/affected.py" "$(cat "$RUNNER_TEMP/lane/base")" > "$RUNNER_TEMP/vet.txt" 2> "$RUNNER_TEMP/vet.why"
      LABEL="go vet ./... (changed packages and all their users: $(head -1 "$RUNNER_TEMP/vet.why"))"; one "$LABEL" xargs go vet < "$RUNNER_TEMP/vet.txt"; continue
    fi
    LABEL="${l:0:220}"; one "$l" bash -eo pipefail -c "$l" < /dev/null
  done < "$2"
fi
echo "@@SUMMARY"; cat "$sum"; [ $n -gt 0 ] || { echo "nothing ran"; fail=1; }
echo "@@END"; exit $fail
