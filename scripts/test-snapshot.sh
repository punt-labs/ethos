#!/usr/bin/env bash
set -euo pipefail

mode=$1
shift
root=$(git rev-parse --show-toplevel)
scratch=$(mktemp -d)
scratch=$(cd "$scratch" && pwd -P)
snapshot=$scratch/checkout
git_env=$(git rev-parse --local-env-vars)
added=
cleanup() {
  local status=$? failed=
  # Leave the snapshot before deleting it: a command started from a deleted
  # working directory (an sh-based rm wrapper, for one) fails or warns.
  cd / || failed=1
  if [[ -n "$added" ]]; then
    git -C "$root" worktree remove --force "$snapshot" || failed=1
  fi
  # Keep the scratch directory when the snapshot could not be removed, so
  # the path reported below still exists.
  if [[ -z "$failed" ]]; then
    rm -rf "$scratch" || failed=1
  fi
  if [[ -n "$failed" ]]; then
    printf 'test-snapshot: cleanup incomplete; check %s and git worktree list\n' "$scratch" >&2
    if ((status == 0)); then
      exit 1
    fi
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

case "$mode" in
  staged)
    git diff --cached --check
    git diff --cached --name-only --no-renames -z > "$scratch/paths"
    export ETHOS_STAGED_PATHS="$scratch/paths"
    tree=$(git write-tree)
    parent=()
    if head=$(git rev-parse --verify HEAD 2>/dev/null); then
      parent=(-p "$head")
    fi
    commit=$(GIT_AUTHOR_NAME=Ethos GIT_AUTHOR_EMAIL=ethos@example.invalid \
      GIT_COMMITTER_NAME=Ethos GIT_COMMITTER_EMAIL=ethos@example.invalid \
      git -c commit.gpgSign=false commit-tree "$tree" ${parent[@]+"${parent[@]}"} -m 'Ethos staged test snapshot')
    ;;
  commit)
    commit=$1
    shift
    ;;
  *)
    printf 'Unknown test snapshot mode: %s\n' "$mode" >&2
    exit 2
    ;;
esac

while IFS= read -r name; do
  unset "$name"
done <<< "$git_env"

git -C "$root" -c core.hooksPath=/dev/null worktree add --quiet --detach "$snapshot" "$commit"
added=1
cd "$snapshot"
GOWORK=off "$@"
