# Syncworking documentation

## Set up a project

| Task | Guide |
| --- | --- |
| Install a desktop app or update the Windows app | [Installation and updates](installation.md) |
| Enroll a Linux VM, server or container | [Headless Linux agents](linux-agents.md) |
| Create a project, link a folder, or disconnect a copy | [Projects and folders](projects.md) |
| Invite a PC, verify its identity, revoke access, or replace the Manager | [Sharing and LAN ports](sharing.md) |
| Connect Codex or Claude Code and choose who commits | [Project setup for AI agents](../INSTALL.README.md) |

## Work together

| Task | Guide |
| --- | --- |
| Inspect a changed file or compare two conflict copies | [File activity and conflicts](file-activity-and-conflicts.md) |
| See who is working, assign a task or receive work on another account | [Agent cluster and inboxes](agent-handoffs.md#coordinate-multiple-accounts) |
| Let a lead agent start sessions when useful, set call limits and trace delegated work | [Managed AI sessions](agent-handoffs.md#let-the-lead-start-sessions) |
| Send one secret, such as an access token, to another Windows PC | [Private LAN transfer](peer-secrets.md) |
| Receive a teammate’s commits alongside synced edits | [Git on each PC](git.md) |
| Use the CPU and memory of another Windows PC for builds and tests | [Commands on another PC](peer-commands.md) |
| Open a terminal or inspect Git status on a Windows peer | [SSH pairing and sign-in](installation.md#connect-to-a-peer-over-ssh) |
| View a paired desktop, delegate a batch job, or verify a result | [Desktop sharing and compute handoffs](agent-handoffs.md) |

## Development

- [Project state and recovery](recovery.md) covers folder ownership, partial failures, session locks and restart behavior.
- [Local agent API](agent-api.md) covers credentials, folder and project scope, HTTP routes and MCP tools.
- [Build and release](build-and-release.md) covers the module layout, test commands, Windows installer and Linux agent archives.
