# Syncworking

Syncworking keeps project folders in sync across Windows, macOS, and Linux computers on the same local network. Each teammate can use their usual editor and run an AI agent on a local copy while others work on the same project.

## Share a folder

1. Install Syncworking on both computers. The release workflow builds a Windows x64 installer and headless Linux agents for amd64 and arm64. Desktop source builds also support macOS and Linux. [Release downloads](https://github.com/dbwodlf3/Syncworking/releases) · [Build from source](https://github.com/dbwodlf3/Syncworking/blob/main/docs/build-and-release.md#build-from-source)
2. On the first PC, choose **New project → Add folder → Link existing folder** and create the project. Sync starts on this PC, now the project’s **Manager**.
3. Under **Project devices** on the project page, send a connection code or invite a nearby PC directly. If these options are not shown, select **Invite PC** there. Approve the joining device on the Manager, then check that the expected files arrive. [Invitation steps](https://github.com/dbwodlf3/Syncworking/blob/main/docs/sharing.md)

## Features

| Task | Where to start |
| --- | --- |
| Coordinate AI agents on several PCs | Open **Agent cluster** in a project. Find current work by PC, tool or account nickname, choose a ready agent, assign work and answer questions. Agents use `get_cluster` in the folder MCP. [Multiple accounts and inboxes](docs/agent-handoffs.md#coordinate-multiple-accounts) |
| Give one agent a goal and let it decide when to split work | In **Agent cluster → Session settings**, enable delegation for the lead and offer selected accounts on the receiving PCs. Follow **Delegation tree** or choose **Keep this task solo**. [Managed AI sessions](docs/agent-handoffs.md#let-the-lead-start-sessions) |
| Work offline or organize several shared folders | Each PC keeps a working copy. Saved edits and deletions propagate when both devices reconnect with sync running. A space groups projects in the local sidebar. [Projects and folders](https://github.com/dbwodlf3/Syncworking/blob/main/docs/projects.md) |
| Review a changed file | Open **File activity** for recorded versions, or select **Review conflicts** to compare two versions of a file. Agents also see conflict copies for their planned edits and can compare them through the folder MCP. [File activity and conflicts](https://github.com/dbwodlf3/Syncworking/blob/main/docs/file-activity-and-conflicts.md) |
| Exchange commits | Each PC keeps its own Git checkout, branch and staging area. Connect a checkout to a remote under **Manage** beside the shared folder. [Git workflow](https://github.com/dbwodlf3/Syncworking/blob/main/docs/git.md) |
| Use a teammate’s workstation | On Windows, open a connected device’s remote shell or paired desktop. Agents can also request a render, file check or persistent Blender session. [SSH setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/installation.md#connect-to-a-peer-over-ssh) · [Desktop sharing and compute jobs](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md) |
| Run a build or test suite on a PC with more to spare | An agent checks the free CPU and memory of the project's Windows PCs and runs the command there. The person at that PC allows it once. [Commands on another PC](https://github.com/dbwodlf3/Syncworking/blob/main/docs/peer-commands.md) |
| Send a secret to one PC | Ask by environment variable name and approve on both Windows PCs. [Private LAN transfer](https://github.com/dbwodlf3/Syncworking/blob/main/docs/peer-secrets.md) |
| Sync a Linux VM or server | Enroll a headless agent on private IPv4. Each systemd instance has its own project, device identity and sync port. [Linux agent deployment](https://github.com/dbwodlf3/Syncworking/blob/main/docs/linux-agents.md) |

The desktop interface supports English, Korean, Japanese and Simplified Chinese. A source checkout includes the guides under `docs/README.md`. [Documentation index](https://github.com/dbwodlf3/Syncworking/blob/main/docs/README.md)

## Set up Syncworking for your team's AI agents

Open a registered folder with Codex or Claude Code. Syncworking configures signed-in clients on that PC. On the project page, **Manage** beside a folder shows the configuration and the MCP connections or hooks observed since startup. Choose **Add agent instructions** there to add the shared workflow to the project’s `AGENTS.md` and link it from `CLAUDE.md`. [Project setup guide](INSTALL.README.md)

The Windows MSI installs the setup guide at `%LOCALAPPDATA%\Programs\Syncworking\INSTALL.README.md`. You can give it to an agent along with this request.

> Set up Syncworking for our project at `<folder>`. Our team uses `<individual commits / one designated committer>`. Record that choice alongside the existing project instructions.

## License

Syncworking's own code and documentation are available under the [MIT License](LICENSE). Third-party libraries carry their own licenses. [Licenses by component](LICENSES.md) · [Third-party notices](THIRD_PARTY_NOTICES.txt)

The Windows and Linux packages include a Syncthing security rebuild under the Mozilla Public License 2.0. The `syncthing/` folder includes its license, author list, and the upstream source URL and build patches in `SOURCE.txt`. Windows executable updates carry the same verified engine. [Syncthing license](https://github.com/syncthing/syncthing/blob/main/LICENSE)
