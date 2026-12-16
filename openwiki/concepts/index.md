# Files

- [Identities, attributes and resolution](identity-and-resolution.md) - The identity record shared by humans and agents, the markdown attribute files it references, tool-scoped extensions with local overlays, layered loading, and the four-step chain that decides which identity the caller is.
- [Layered stores, roles, teams, bundles and vendoring](layered-stores-bundles-vendor.md) - How ethos resolves identities, attributes, roles and teams across repository, bundle and global layers; what repo-only resolution changes; how team bundles are activated; and how vendoring copies a complete, self-standing identity set into a repository.
- [Session rosters and persona declaration](sessions.md) - How ethos identifies the Claude Code process that owns a call, keeps a locked per-session roster of human and agent participants with personas, points each Claude process at its session, and purges stale sessions without losing unsealed audit lines.
