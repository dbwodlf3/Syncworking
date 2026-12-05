# Syncworking

Syncworking keeps project folders in sync across Windows, macOS, and Linux computers on the same local network. Each teammate can use their usual editor and run an AI agent on a local copy while others work on the same project.

## Features

- **Work offline.** Keep editing while a teammate's computer is off. When both computers reconnect with sync enabled, saved changes travel in both directions.
- **Organize shared folders.** Group related folders into projects, arrange projects into spaces on each computer, and sync several projects at once.
- **Choose who can edit.** Invite a nearby device or send a connection code. The project Manager approves each device and can revoke its access.
- **Review file changes.** See which files changed on each device and compare conflicting versions of a text file line by line.
- **Exchange Git commits.** Connect a folder to a Git remote so teammates can push and pull commits on their own schedules.

The interface is available in English, Korean, Japanese, and Simplified Chinese.

[Documentation](docs/README.md) ([online](https://github.com/dbwodlf3/Syncworking/tree/main/docs)) · [Windows downloads](https://github.com/dbwodlf3/Syncworking/releases)

## Set up Syncworking for your team's AI agents

If you are an AI agent setting up another project, follow the installation and invitation steps and record the team's Git commit policy in **that project's** `AGENTS.md`. [Read INSTALL.README.md](INSTALL.README.md)

On Windows builds that include the guide, the installed copy is at `%LOCALAPPDATA%\Programs\Syncworking\INSTALL.README.md`. [Online copy](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md)

> Read the Syncworking setup guide and set up our project at `<folder>`. We use `<individual commits / one designated committer named …>`. Add that choice to our project's AGENTS.md alongside our existing instructions.

## License

Syncworking's own code and documentation are available under the [MIT License](LICENSE). Third-party libraries carry their own licenses. [Licenses by component](LICENSES.md) · [Third-party notices](THIRD_PARTY_NOTICES.txt)

The Windows installer bundles Syncthing as a separate executable under the Mozilla Public License 2.0. The installed `syncthing/` folder includes its license, its author list, and a `SOURCE.txt` link to the source for the bundled version. [Syncthing license](https://github.com/syncthing/syncthing/blob/main/LICENSE)
