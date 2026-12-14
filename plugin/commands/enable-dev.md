---
description: Enable Ethos in this checkout
argument-hint: "[--scope project|local] [--clear-opt-out]"
allowed-tools: ["mcp__plugin_ethos-dev_self__enablement"]
---
<!-- markdownlint-disable MD041 -->

Call `mcp__plugin_ethos-dev_self__enablement` with `action: "enable"` and `scope` from `--scope` in $ARGUMENTS (default `local`).
Pass `clear_opt_out: true` only if explicitly requested with `--clear-opt-out` and `--scope project`.
Report the result, including the deciding file.
