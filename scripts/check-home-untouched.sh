#!/usr/bin/env bash
# Fail when a test run wrote anything ethos keeps into the real home.
#
# CI runs this after its test steps. The runner's home is a real account home
# that no ethos session uses, so anything under ~/.punt-labs/ethos came from a
# test (PL-2221): logs, usage records, their lock and journal files, hook error
# logs, sessions. Test tooling only: it is not shipped.
set -euo pipefail

home=${HOME:?HOME is not set}
dir="$home/.punt-labs/ethos"
if [[ -e "$dir" || -L "$dir" ]]; then
	echo "A test wrote into the real home: $dir" >&2
	ls -laR "$dir" >&2
	echo "A test must give every ethos process a home inside the temporary directory." >&2
	exit 1
fi
echo "Real home has no ethos state."
