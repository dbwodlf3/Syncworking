# Syncworking

Syncworking keeps project folders in sync across Windows, macOS, and Linux computers on the same local network. Each teammate can use their usual editor and run an AI agent on a local copy while others work on the same project.

## Features

- **Work offline.** Keep editing while a teammate's computer is off. When both computers reconnect with sync enabled, saved changes travel in both directions.
- **Organize shared folders.** Group related folders into projects, arrange projects into spaces on each computer, and sync several projects at once.
- **Choose who can edit.** Invite a nearby device or send a connection code. The project Manager approves each device and can revoke its access.
- **Review file changes.** See which files changed on each device and compare conflicting versions of a text file line by line.
- **Exchange Git commits.** Connect a folder to a Git remote so teammates can push and pull commits on their own schedules.

The interface is available in English, Korean, Japanese, and Simplified Chinese.

[Documentation](docs/README.md) ([online](https://github.com/dbwodlf3/Syncworking/tree/main/docs)) · [Release downloads](https://github.com/dbwodlf3/Syncworking/releases)

For cloud VMs and Linux servers, the headless agent can join a desktop Manager over private IPv4 and resume syncing at boot. The systemd template supports independent workspaces and device identities on the same machine. [Run Linux agents on a private network](docs/linux-agents.md)

On Windows, choose **Open remote screen** beside a connected project device to see its current desktop. An agent with screen capture and mouse and keyboard control can open installed apps, inspect errors, and continue in the same Moonlight window. Pair the PCs once using Sunshine and Moonlight. [Set up desktop sharing](docs/agent-handoffs.md#work-in-another-pcs-desktop)

An agent can run a render or another batch program on a teammate's workstation and receive the result in its own project folder. The workstation runs Syncworking and starts its installed program on demand, using its local CPU, RAM and supported GPU. [Register a program on the receiving PC](docs/agent-handoffs.md#run-an-installed-program-on-another-pc)

An agent can also keep Blender open on that workstation, write short scripts to adjust the scene, inspect each preview or error and continue from the same scene. Other installed programs can expose named actions in a persistent working directory. [Set up an app session](docs/agent-handoffs.md#keep-an-app-session-open)

## Set up Syncworking for your team's AI agents

After a PC joins and registers its folder, Syncworking finds signed-in Codex and Claude Code CLIs on that PC and configures the folder's MCP server and task hooks. **Project settings → Project folders** shows each client's setup and whether its MCP connection and a hook have run. Open the folder in a new agent session and accept any trust prompts in the client. **Add agent instructions** adds the shared workflow to that project's `AGENTS.md` and connects `CLAUDE.md`. Agents can report work, ask the originating PC about a task and request verified results from another workstation. [Installation and MCP setup](INSTALL.README.md) · [Compute handoffs](docs/agent-handoffs.md)

On Windows builds that include the guide, the installed copy is at `%LOCALAPPDATA%\Programs\Syncworking\INSTALL.README.md`. [Online copy](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md)

> Read the Syncworking setup guide and set up our project at `<folder>`. We use `<individual commits / one designated committer named …>`. Add that choice to our project's AGENTS.md alongside our existing instructions.

## License

Syncworking's own code and documentation are available under the [MIT License](LICENSE). Third-party libraries carry their own licenses. [Licenses by component](LICENSES.md) · [Third-party notices](THIRD_PARTY_NOTICES.txt)

The Windows and Linux packages include a Syncthing security rebuild under the Mozilla Public License 2.0. The `syncthing/` folder includes its license, author list, and the upstream source URL and dependency patch in `SOURCE.txt`. Windows executable updates carry the same verified engine. [Syncthing license](https://github.com/syncthing/syncthing/blob/main/LICENSE)
