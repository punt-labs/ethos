#!/usr/bin/env bash
set -euo pipefail

parallel=$1
packages=$(go list -race -f '{{.ImportPath}} {{.Module.Path}}' \
  ./internal/mission ./plugin/hooks ./internal/provenance ./test ./internal/gitenv ./...)
remaining=()
while read -r package module; do
  case "${package#"$module"/}" in
    cmd/ethos|internal/hook) ;;
    *) remaining+=("$package") ;;
  esac
done <<< "$packages"

flags=(-race -count=1 -timeout 30m)
pids=()
set -m
# cleanup runs from the EXIT trap; older shellcheck reports that as SC2317, newer as SC2329.
# shellcheck disable=SC2317,SC2329
cleanup() {
  local pid
  for pid in "${pids[@]+"${pids[@]}"}"; do
    kill -TERM -- "-$pid" 2>/dev/null || true
  done
  wait
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

partition() {
  local package=$1 selector=$2 mode
  for mode in -run -skip; do
    go test "${flags[@]}" -p 1 "$mode" "$selector" "$package" &
    pids+=("$!")
  done
}

partition ./cmd/ethos '^Test(CLI|Mission)'
partition ./internal/hook '^TestGeneratedPostEditShell'
go test "${flags[@]}" -p "$parallel" "${remaining[@]}" &
pids+=("$!")

status=0
for index in "${!pids[@]}"; do
  wait "${pids[index]}" || status=$?
  unset 'pids[index]'
done
exit "$status"
