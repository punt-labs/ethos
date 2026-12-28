# Files

- [Identities, attributes and resolution](identity-and-resolution.md) - The identity record shared by humans and agents, the markdown attribute files it references, tool-scoped extensions with local overlays, layered loading, and the four-step chain that decides which identity the caller is.
- [Layered stores, roles, teams, bundles and vendoring](layered-stores-bundles-vendor.md) - How ethos resolves identities, attributes, roles and teams across repository, bundle and global layers; what repo-only resolution changes; how team bundles are activated; and how vendoring copies a complete, self-standing identity set into a repository.
- [Sessions](sessions.md) - How ethos models a session as a locked roster of human and agent participants with personas, how a session is started explicitly or by Claude Code hooks, how every command resolves which session it is in, and how stale sessions are purged without losing unsealed audit lines.
