# Use Syncworking in your project

Use this guide to set up Syncworking for a team working on the same project from several computers. When an AI agent does the setup, give it the path to **the project the team wants to share**. That is where its project instructions belong.

## Install on each computer

The release workflow publishes a Windows x64 MSI and Linux headless agent archives. If you use another package, check which assets the chosen release includes. [Syncworking releases](https://github.com/dbwodlf3/Syncworking/releases)

| Package | Install and launch |
| --- | --- |
| Windows x64 MSI | Run the MSI as the current user, or use `msiexec.exe /i "C:\path\to\downloaded.msi"` with the actual path. Open **Syncworking** from Start. The installer includes Syncthing. |
| Windows portable ZIP (when provided) | Extract the whole archive and run `Syncworking.exe`. |
| macOS disk image (when provided) | Open the image, copy `Syncworking.app` to Applications, and launch it there. |
| Ubuntu package or Linux desktop archive (when provided) | On Ubuntu, install the downloaded `.deb` with the package manager and launch Syncworking. For a portable archive, extract it and run `./syncworking` in a desktop session with the `syncthing/` directory beside it. |
| Linux headless agent (amd64 or arm64) | Extract the `Syncworking-agent` archive and follow its README to install the bundled systemd user unit or run the agent in the foreground. [Linux VM and container setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/linux-agents.md) |

For a source build on macOS or Linux, install the Go and Wails dependencies and supply Syncthing 2.x. [Build instructions](https://github.com/dbwodlf3/Syncworking/blob/main/docs/build-and-release.md#build-from-source)

## Connect the shared folder

1. Open Syncworking on the same IPv4 LAN. On the first computer, choose **New project → Add folder → Link existing folder**, select the team's working folder and create the project. Sync starts automatically. For an existing project, open it on its Manager and select **Start sync** if it is stopped.
2. On the Manager, open **Project settings → Project devices → Invite PC**, expand **Invite with a connection code** and select **Create connection code**. On the joining computer, select **Join with a code**, enter the code, and choose **Request to join**. The Manager checks the joining device ID and selects **Approve editing access**. [Invitation guide](https://github.com/dbwodlf3/Syncworking/blob/main/docs/sharing.md)
3. With sync running, check that the devices are connected and the expected files have arrived. Point each agent at that computer's local project folder. Later saves and deletions propagate to peers. If two devices edit the same file offline, open the project's conflict count and select **Compare** to review both versions. Agents can also inspect conflict copies and read the project's shared task list. [Local agent API](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md)

## Connect over SSH

Select **Open remote shell → Request connection** beside the connected Windows device. On the receiving PC choose **Review SSH request**. After approval the app verifies a native SSH login and reuses it for terminals and agents. From a registered shared folder, `Syncworking.exe ssh git-status "Device name"` requests first-time pairing and returns the remote Git output and exit code. [SSH setup and Windows account options](https://github.com/dbwodlf3/Syncworking/blob/main/docs/installation.md#connect-to-a-peer-over-ssh)

## Connect Codex or Claude Code on each computer

For work directed by one chat, open your AI client on the requesting PC. Leave Syncworking running on the approved project peer. The current chat can run portable builds, tests and file conversions there, or operate a detected Blender installation. After Moonlight and Sunshine are paired once, a chat with local computer-use access can also open the remote desktop itself. [Working from one chat](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md)

Run this version of Syncworking on each participating PC under the OS account that uses the AI client. Once the invitation is approved and the local project folder is registered, Syncworking checks for signed-in Codex and Claude Code CLIs. It configures each available client and checks again after a later installation or login. No provider credentials are copied between PCs.

Open the registered folder in a fresh agent session. Accept the client's project trust prompt if shown. In Codex, use `/hooks` to review and enable the Syncworking commands. **Project settings → Project folders** shows what has been configured on this PC and when the app has seen an MCP connection or a task hook since startup. The client can also list its MCP servers with `/mcp`. [Codex hook trust](https://developers.openai.com/codex/hooks/#review-and-trust-hooks) · [Claude Code project settings](https://code.claude.com/docs/en/settings)

Codex uses `.codex/config.toml` and `.codex/hooks.json`. Claude Code uses its own local-scope MCP registration and `.claude/settings.local.json`. Keep the directory containing Claude’s per-user `.claude.json` outside all registered shares, including when the directory is accessed through a link. For Claude in a Git repository, register the main checkout's root as the shared folder. Syncworking reports a scope conflict if Claude would register the server for a larger checkout.

The default Syncthing rules exclude both clients' local settings directories. In a Git checkout, automatic setup writes machine-specific settings only to files Git ignores. Tracked or unignored settings show a configuration conflict. Existing entries with conflicting commands or disabled hooks are shown in project settings for review.

On connection, the folder MCP tells the agent how to register an assignment, check overlapping edits and report a verified result. If this PC has a Syncthing conflict copy for a planned edit, the agent can compare it with the original before editing. The connector includes SSH and remote desktop instructions when those tools are available. The task hook checks the local folder inbox when you submit a prompt and points the agent to pending questions or handoffs. These instructions also reach sessions in projects with custom `AGENTS.md` files.

### Manual MCP configuration

Use the following examples for clients you configure by hand. A folder marked as configured already has its local settings. A recorded MCP connection or hook confirms that the client used those settings.

**Codex.** In the trusted shared project, add the following entry to its local `.codex/config.toml`. Substitute the absolute executable path on this PC. The single quotes in TOML preserve Windows backslashes. On Linux or macOS use the installed executable's absolute path. The default sync rules keep `.codex` local.

```toml
[mcp_servers.syncworking]
command = 'C:\Users\YOUR_NAME\AppData\Local\Programs\Syncworking\Syncworking.exe'
args = ["mcp"]
env_vars = ["APPDATA", "XDG_CONFIG_HOME"]
```

Open a fresh Codex session in that project and check `/mcp`. The MCP process binds its starting directory to one registered share. In a client that starts tool processes in a different directory, set `cwd` under this project-specific entry to the absolute path of the shared folder on this PC. Automatic setup also supplies `-folder-id` with the share’s registered ID. On a supported Windows desktop, that pinned connection can expose the peer tools once it loads the management credential. When verifying large artifacts, set `tool_timeout_sec` here to allow enough time to read the declared files. [Codex MCP configuration](https://developers.openai.com/codex/mcp/)

**Claude Code.** From the shared project root, register a local-scope server. In Windows PowerShell, use the installed path below or set `$syncworking` to your portable executable. On Linux and macOS, substitute the corresponding absolute executable path for the command. Claude Code supplies this project's root through `CLAUDE_PROJECT_DIR`.

```powershell
$syncworking = Join-Path $env:LOCALAPPDATA 'Programs\Syncworking\Syncworking.exe'
claude mcp add --transport stdio --scope local syncworking -- "$syncworking" mcp -claude-project
```

Open Claude Code in that project and check `/mcp`. In either client, call `list_tasks` to confirm the connection. An empty list is a successful first connection. A folder outside the registered shares or matching multiple shares is rejected. [Claude Code local MCP scope](https://code.claude.com/docs/en/mcp#local-scope)

**Project management and inspection.** To create projects, invite devices, start sync or inspect folders, tasks and file changes across this PC’s projects, add a second server. It can start in any directory. Use the updated executable for both the running app and the MCP client. The folder connection uses the task token. The management connection reads a separate credential. Both verify the local API certificate automatically.

```toml
[mcp_servers.syncworking_projects]
command = 'C:\Users\YOUR_NAME\AppData\Local\Programs\Syncworking\Syncworking.exe'
args = ["mcp", "-manage"]
env_vars = ["APPDATA", "XDG_CONFIG_HOME"]
```

For Claude Code, use `claude mcp add --transport stdio --scope local syncworking-projects -- "$syncworking" mcp -manage` in PowerShell. Call `list_projects`, then use a returned ID with `get_project`, `list_project_tasks` or `list_project_activity`. In an empty library, start with `create_project_space` or `create_project`. [Project tools, HTTP endpoints and invitation steps](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md#project-management-and-inspection)

**Headless Linux.** An enrolled instance automatically selects a free loopback API port and configures signed-in clients under its service account. For a manual connection use `mcp -state-dir <STATE_DIR>` with the instance's absolute state directory. Append `-claude-project` for Claude Code. [Linux agent setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/linux-agents.md)

## Add Syncworking to your project's AGENTS.md

On one computer, open **Project settings → Project folders → Add agent instructions** beside the shared folder where agents work. Syncworking creates `AGENTS.md` there or appends a task-reporting section after the existing instructions. It also adds an `@AGENTS.md` import to `CLAUDE.md` so Claude Code reads the same rules. Allow both files to sync to the other computers. Repeat for any other shared folder that agents open as a project root.

An agent doing setup without the desktop UI can append the same template to the target project's `AGENTS.md` and add `@AGENTS.md` on its own line to `CLAUDE.md`. Preserve existing content and do this once. The team or its agent can then edit the section, including its Git policy. Keep the `<!-- syncworking:task-reporting -->` marker so subsequent button presses recognize the edited section. Start a fresh agent session in the shared folder to pick up the instructions. [Copy the template](https://github.com/dbwodlf3/Syncworking/blob/main/internal/desktop/agent-instructions.md) · [Codex project instructions](https://developers.openai.com/codex/guides/agents-md/) · [Claude Code imports](https://code.claude.com/docs/en/memory#import-additional-files)

If the folder already has an `AGENTS.override.md`, add a line there asking Codex to read the Syncworking section in the adjacent `AGENTS.md`. Codex gives the override precedence in that directory. [Instruction file precedence](https://developers.openai.com/codex/guides/agents-md/)

On a project that already has the task-reporting section, press **Add agent instructions** again to append missing guidance on folder MCP, completion, task questions and using each PC's Git checkout. Keep the Syncworking comment markers when adapting the text. Repeating the action preserves the team's edits.

### Manual task reporting hooks

With the updated app and folder MCP connected, merge these events into the trusted project's local `.codex/hooks.json`. For Claude Code, use `.claude/settings.local.json` and change `-task-hook codex` to `-task-hook claude` in each command. The example assumes `Syncworking` is on the agent's PATH. Otherwise use the installed executable's absolute path, quoted for the hook's shell. A headless instance uses `syncworking-agent` with the same `-state-dir` and `-api-port` as its MCP connection. Review and enable the hooks in the client on each participating computer. [Codex hooks](https://developers.openai.com/codex/hooks/) · [Claude Code hooks](https://code.claude.com/docs/en/hooks)

```json
{
  "hooks": {
    "UserPromptSubmit": [
      { "hooks": [{ "type": "command", "command": "Syncworking mcp -task-hook codex" }] }
    ],
    "PreToolUse": [
      { "matcher": "^(Bash|exec_command|apply_patch|Edit|Write|MultiEdit|NotebookEdit)$", "hooks": [{ "type": "command", "command": "Syncworking mcp -task-hook codex" }] }
    ],
    "PostToolUse": [
      { "matcher": "^mcp__syncworking__(start_task|update_task|complete_task)$", "hooks": [{ "type": "command", "command": "Syncworking mcp -task-hook codex" }] }
    ],
    "Stop": [
      { "hooks": [{ "type": "command", "command": "Syncworking mcp -task-hook codex" }] }
    ]
  }
}
```

The submit hook gives the agent a private task key and tells it when its PC has unanswered questions. If the agent reaches a configured edit or shell tool before registering work, the hook starts a folder-scoped report titled **Work in shared folder**. An explicit start supplies the assignment's own title and paths. The stop hook checks the recorded task and gives the agent one opportunity to report completion or explain a blocker. A prompt with no registered assignment or matching tool use creates no report. Hook metadata stays in the local Syncworking state directory. The project's approved devices receive the task reports, questions and replies.

### What each agent reports

Open a project in the desktop app and select **Agent tasks** to see the shared list. Filter by **In progress** or **Completed** to see each assignment's contributor, device, scope, latest report and update time. The list refreshes while it is open.

When an agent stops with an open assignment, Syncworking gives it two minutes to finish its report. For earlier tasks that have no stop event, it asks after 30 minutes without progress. The request goes to the PC that registered the task. An interactive agent can answer it. To enable unattended answers and completion checks, set `SYNCWORKING_ALLOW_MODEL_REVIEW=1` in that PC's app or service environment and restart Syncworking. This allows the configured provider to receive task reports and selected shared text. The agent checks the latest report and available versions of the files named in the assignment. The originating PC records a confirmed result and closes the task. Other computers see the result after sync.

The task list shows **Awaiting owner verification** while the request is pending and **Awaiting completion evidence** when the agent needs more information. It can reassess when the evidence changes. An agent with first-hand knowledge can answer the check directly. **Mark complete** remains available on the originating PC.

1. **Start.** Call `list_tasks` for active work and coordinate overlapping edits. Call `start_task` with your contributor/tool label, assignment and intended paths. Keep its private task key on this PC and save the returned revision.
2. **Update.** Call `update_task` for meaningful progress or blockers. Other agents see the latest report once the folder's project metadata syncs.
3. **Finish.** Call `complete_task` with the result and any commit hash. For a designated committer, include the paths and a summary. Reports made while disconnected travel after sync resumes. [API requests and examples](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md#task-reporting)

To ask about a specific task, call `ask_task` with its public ID and your question. The receiving app can answer a status request directly or ask its local CLI to answer from the task record. An agent can use `answer_task_question` for questions awaiting more evidence. The desktop task row shows pending questions and replies.

Inviting the computer and sharing a folder starts its built-in verification service when the updated app is running. With `SYNCWORKING_ALLOW_MODEL_REVIEW=1`, a supported signed-in Codex or Claude Code CLI also offers unattended text review. Agents can request one of these services, wait for work, or advertise additional capabilities for regular compute jobs. The requesting PC records a receipt when the exact output files arrive. [Compute handoffs and worked examples](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md)

### Record the team's Git policy

During setup, record the team's choice in the shared instructions. If it is undecided, ask who should create commits. For individual authorship, add the following paragraph.

> Each contributor commits their own changes. Use the contributor's Git identity, stage only the files or hunks they changed for the task, and review the entire staged diff before committing.

For a team using one committer, use this paragraph and fill in the agreed name.

> [Name] creates the team's combined commits. Other contributors leave their edits in the shared folder and send [Name] the changed paths and a short summary. [Name] reviews the agreed changes and commits them under their own Git identity.

## Choose what goes into a commit

The default sync rules exclude `.git`. Saved files travel between computers, while each checkout keeps its own branch, history and staging area. An edit arriving from a teammate can appear in your local `git diff` alongside your own edits.

On a computer that creates commits, check `git var GIT_AUTHOR_IDENT` for the name and email Git will record. If needed, set `git config --local user.name "Your Name"` and `git config --local user.email "your-email@example.com"` in the checkout using the contributor's actual details.

### One person commits the team's changes

Wait for the agreed edits to arrive on the designated committer's computer. That person checks the handoff summaries against `git status --short` and `git diff`, stages the agreed batch, reviews `git diff --cached`, and commits it. Git then lists that person as the primary author of the whole batch. For joint work, the commit body can describe who did what. To credit co-authors, add a blank line followed by a `Co-authored-by: Name <email>` line for each contributor using their chosen details. [Co-authored commits](https://docs.github.com/en/pull-requests/how-tos/commit-changes/creating-a-commit-with-multiple-authors)

### Each person commits their own edits

1. Use a local Git checkout based on the team's agreed commit. If the received folder has no `.git`, clone the project remote outside the synced folder and carry only your own edits into that checkout. A separate checkout also lets you switch branches without changing the working files on other computers.
2. Before editing, run `git status --short --branch`, `git diff`, and `git diff --cached` to see what was already there. If someone else has staged work in this checkout, leave their index intact and use a separate clean checkout for your commit.
3. For a file whose changes are entirely yours, use `git add -- path/to/file`. For a tracked text file you both edited, use `git add -p -- path/to/file`. Accept your hunks with `y`, skip your teammate's with `n`, and use `s` to split a hunk when possible. Leave overlapping edits unstaged until you agree on attribution. In a live shared folder, `git add .`, `git add -A`, and `git commit -a` can pick up a peer's changes. [Git patch staging](https://git-scm.com/docs/git-add)
4. Review `git diff --cached` **without a path filter**. Once the full staged diff matches your task, use `git commit -m "Describe your change"`. Push your branch and integrate it with a fast-forward or merge to preserve the individual commits. One person can push everyone's existing commits with their original authors intact.

Syncworking's **Push commits** and **Pull commits** operate on a checkout and remote branch selected under **Project settings → Project folders → Git shared repository**. Install Git on the computers using these actions and configure access to the remote there. [Connect a Git checkout](https://github.com/dbwodlf3/Syncworking/blob/main/docs/git.md)

To review contributions later, run `git shortlog -sne HEAD` on the integrated branch for counts by primary author and `git show <commit>` to read the actual changes. Syncworking's **File activity** counts changed files by device. Several people or agents using the same device appear together there. [Git shortlog](https://git-scm.com/docs/git-shortlog)
