# Files

- [Doctor, ADRs and diagnostics](doctor-and-diagnostics.md) - The `ethos doctor` health checks shared by the CLI and the MCP doctor tool and how they degrade when the repository cannot be located, typed architecture decision records, and the private diagnostic logging every ethos process writes.
- [Provenance, publication and export](provenance-and-publication.md) - How ethos keeps the link between code lines and the missions and delegations that wrote them across a GitHub squash merge — commit trailers, `mission publish` snapshots and provenance manifests, `provenance message` and `provenance verify`, the `provenance check` gate on pull requests — and how `mission export` and `--full` differ from publication in what they share.
