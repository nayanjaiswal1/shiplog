#!/bin/bash
# Runs after every Write/Edit tool call: vets the edited Go package, or
# typechecks the frontend and lints the edited file, so mistakes surface at once.
# Output is deduped and trimmed so a noisy tool doesn't burn tokens.

input=$(cat)
file=$(echo "$input" | python3 -c "
import sys, json
try:
    d = json.load(sys.stdin)
    print(d.get('tool_input', {}).get('file_path', ''))
except Exception:
    print('')
" 2>/dev/null)

[[ -z "$file" ]] && exit 0

export GOMAXPROCS="${SHIPLOG_CPUS:-2}"
BACKEND_DIR="$(dirname "$0")/../../backend"
FRONTEND_DIR="$(dirname "$0")/../../frontend"

condense() { awk '!seen[$0]++' | head -30; }

# Full diagnostics for the edited file only; the rest collapse into one count line.
scoped() {
  local base out other
  base=$(basename "$file")
  out=$(cat)
  printf '%s\n' "$out" | grep -F "$base" | condense
  other=$(printf '%s\n' "$out" | grep -E '\.(go|tsx?):[0-9]+' | grep -vcF "$base")
  if [[ "$other" -gt 0 ]]; then echo "(+$other diagnostics in other files, not shown)"; fi
}

if [[ "$file" == *.go ]]; then
  cd "$BACKEND_DIR" 2>/dev/null || exit 0
  # pwd -W gives the C:/ form on Git Bash so it matches the tool's Windows path.
  root=$(pwd -W 2>/dev/null || pwd)
  pkg=$(dirname "$(printf '%s' "$file" | tr '\134' /)"); pkg="${pkg#"$root"/}"
  { gofmt -l "$file"; go vet -p "$GOMAXPROCS" "./$pkg" 2>&1; } | scoped
elif [[ "$file" == *.ts ]] || [[ "$file" == *.tsx ]]; then
  cd "$FRONTEND_DIR" 2>/dev/null || exit 0
  bun x tsc --noEmit 2>&1 | scoped
  bun x vp lint "$file" 2>&1 | condense
fi
