# Use Syncworking in your project

Use this guide to set up Syncworking for a team working on the same project from several computers. When an AI agent does the setup, give it the path to **the project the team wants to share**. That is where its project instructions belong.

## Install on each computer

A release contains these packages. The `.exe` beside the MSI is what installed apps download as their update. [Syncworking releases](https://github.com/dbwodlf3/Syncworking/releases)

| Package | Install and launch |
| --- | --- |
| Windows x64 MSI | Run the MSI as the current user, or use `msiexec.exe /i "C:\path\to\downloaded.msi"` with the actual path. Open **Syncworking** from Start. The installer includes Syncthing. |
| Linux headless agent (amd64 or arm64) | Extract the `Syncworking-agent` archive and follow its README to install the bundled systemd user unit or run the agent in the foreground. [Linux VM and container setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/linux-agents.md) |

For the desktop app on macOS or Linux, build it from source with the Go and Wails dependencies and supply Syncthing 2.x. [Build instructions](https://github.com/dbwodlf3/Syncworking/blob/main/docs/build-and-release.md#build-from-source)

## Connect the shared folder

Before linking a folder, check [where builds, tests and QA write files](https://github.com/dbwodlf3/Syncworking/blob/main/docs/projects.md#builds-tests-and-qa). Use `build/` and `outputs/` for local runs and copy only requested results to `handoffs/manual-<id>/`. Each PC has its own `.stignore`. Check the rules on every PC, including for nested projects and folders with custom rules.

1. Open Syncworking on the same IPv4 LAN. On the first computer, choose **New project → Add folder → Link existing folder**, select the team's working folder and create the project. Sync starts automatically. For an existing project, open it on its Manager and select **Start sync** if it is stopped.
2. On the Manager, open the project and select **Create connection code** under **Project devices**. If it is not shown, select **Invite PC** there first. On the joining computer, select **Join with a code**, enter the code, and choose **Request to join**. The Manager enters the first seven characters of the device ID shown there and selects **Approve access**. [Invitation guide](https://github.com/dbwodlf3/Syncworking/blob/main/docs/sharing.md)
3. With sync running, check that the devices are connected and the expected files have arrived. Point each agent at that computer's local project folder. Later saves and deletions propagate to peers. If two devices edit the same file offline, select **Review conflicts** in the project and then **Compare** to see both versions. Agents can also inspect conflict copies and read the project's shared task list. [Local agent API](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md)

## Connect over SSH

Select **Open remote shell → Request connection** beside the connected Windows device. The receiving PC shows **Review SSH request** at the top of its window. After approval the app verifies a native SSH login and reuses it for terminals and agents. [SSH setup and Windows account options](https://github.com/dbwodlf3/Syncworking/blob/main/docs/installation.md#connect-to-a-peer-over-ssh)

An agent in a registered shared folder can also use the installed program from PowerShell. This command requests first-time pairing, prints the remote Git output and leaves its exit code in `$LASTEXITCODE`. Keep `| Out-Host`, because PowerShell waits for Syncworking only if it passes the output on.

```powershell
$syncworking = Join-Path $env:LOCALAPPDATA 'Programs\Syncworking\Syncworking.exe'
& $syncworking ssh git-status 'Device name' | Out-Host
```

## Connect Codex or Claude Code on each computer

For work directed by one chat, open your AI client on the requesting PC. Leave Syncworking running on the approved project peer. The current chat can run portable builds, tests and file conversions there, or operate a detected Blender installation. After Moonlight and Sunshine are paired once, a chat with local computer-use access can also open the remote desktop itself. [Working from one chat](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md)

Run this version of Syncworking on each participating PC under the OS account that uses the AI client. Once the invitation is approved and the local project folder is registered, Syncworking checks for signed-in Codex and Claude Code CLIs and configures each available client. The Claude desktop app signs in its own sessions, so the Claude Code that comes with it is configured without a separate login. Syncworking repeats the check when your projects change and otherwise at intervals that grow from one minute to an hour. Open **Manage** beside the folder to check at once, for example after you installed a client or signed in. No provider credentials are copied between PCs.

Open the registered folder in a fresh agent session. Accept the client's project trust prompt if shown. In Codex, use `/hooks` to review and enable the Syncworking commands. On the project page, **Manage** beside the folder shows what has been configured on this PC and whether the app has seen an MCP connection or a task hook since startup. The client can also list its MCP servers with `/mcp`. [Codex hook trust](https://developers.openai.com/codex/hooks/#review-and-trust-hooks) · [Claude Code project settings](https://code.claude.com/docs/en/settings)

Codex uses `.codex/config.toml` and `.codex/hooks.json`. It reads them in a session that starts in this checkout, but not in a linked Git worktree. Claude Code uses its own local-scope MCP registration and `.claude/settings.local.json`. Keep the directory containing Claude’s per-user `.claude.json` outside all registered shares, including when the directory is accessed through a link. For Claude in a Git repository, register the main checkout's root as the shared folder. Syncworking reports a scope conflict if Claude would register the server for a larger checkout.

The default Syncthing rules exclude both clients' local settings directories and `.mcp.json`. In a Git checkout, automatic setup writes machine-specific settings only to files Git ignores. If Git would commit such a file or cannot check it, **Manage** says so and the file stays as it is.

Syncworking adds, renews and removes only its own entries and leaves the rest of these files unchanged. An entry that you wrote yourself counts as configured if it starts this installation for this folder. One in `.mcp.json` does not count, because that file is meant for everybody who gets the project through Git. Other `syncworking` entries and disabled hooks are shown under **Manage** for review.

The connection and the hooks stay in place while Syncworking is closed. The tools then answer that it is not running, and the hooks let the client continue. Both work again as soon as Syncworking runs.

On connection, the folder MCP tells the agent how to register an assignment, check overlapping edits and report a verified result. If this PC has a Syncthing conflict copy for a planned edit, the agent can compare it with the original before editing. The connector includes SSH and remote desktop instructions when those tools are available. The task hook checks the local folder inbox when you submit a prompt and points the agent to pending questions or handoffs. These instructions also reach sessions in projects with custom `AGENTS.md` files.

### Work with several agent accounts

To let one lead agent decide when to start other sessions, run the updated app and reconnect the updated folder MCP on the participating computers. Open **Agent cluster → Session settings** and select the folder. On the sending PC, turn on delegation and set the maximum sessions per task. On each receiving PC, add the locally signed-in accounts you want to offer. Enable each account deliberately. Both choices start off. Enabling sessions allows the selected providers to receive the instructions and declared text files and may consume paid usage.

Users can give the lead one goal. It keeps simple or dependent work, and can dispatch independent parts through `orchestrate_work`. A user request to work alone wins. **Keep this task solo** stops that task's branches and prevents further session creation for it. [Capacity, account directories and limits](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md#let-the-lead-start-sessions)

### Offer an already open session

Open **Agent cluster** in the project. **Copy setup prompt** gives an interactive agent instructions to receive work. Paste it into the receiving session with the same shared folder open. Choose a public nickname for each account, for example `build` and `review`. Each session can supply its own `profile` with `tool` and `account_alias` or set `SYNCWORKING_AGENT_TOOL` and `SYNCWORKING_ACCOUNT_ALIAS` for its MCP process. Keep account credentials private.

On the sending PC, select **Agents ready → Assign work**. To check the same offers from an AI client, call `get_cluster` for the current folder, or `get_project_cluster` through the management connection for the whole project. Use the public worker ID to target the correct session. [Account profiles, dedicated inboxes and other stdio clients](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md#coordinate-multiple-accounts)

### Disconnect a client

Select **Disconnect** beside the client under **Manage**. Syncworking removes the entries it wrote for this folder and leaves the client alone until you select **Connect again**. If you disconnect the project, stop sharing the folder or locate it somewhere else on this PC, the running app removes them from the former folder by itself. Agent sessions that are already open keep their connection until they end.

Entries that you added or changed stay, and **Disconnect** tells you if there are any. You can remove them, and what an uninstalled Syncworking left behind, in the following places.

| Client | MCP connection | Task hooks |
| --- | --- | --- |
| Codex | `[mcp_servers.syncworking]` in the folder's `.codex/config.toml` | The commands with `-task-hook` in `.codex/hooks.json` or `.codex/config.toml` |
| Claude Code | `claude mcp remove --scope local syncworking` in the folder. Use `--scope project` or `--scope user` for an entry that you added there. | The commands with `-task-hook` in `.claude/settings.local.json` or `.claude/settings.json` |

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
claude mcp add --transport stdio --scope local syncworking '--' "$syncworking" mcp -claude-project
```

Keep the quotes around `--`. PowerShell removes the bare characters if `claude` is a script, as npm installs it.

Open Claude Code in that project and check `/mcp`. In either client, call `list_tasks` to confirm the connection. An empty list is a successful first connection. A folder outside the registered shares or matching multiple shares is rejected. [Claude Code local MCP scope](https://code.claude.com/docs/en/mcp#local-scope)

**Project management and inspection.** To create projects, invite devices, start sync or inspect folders, tasks and file changes across this PC’s projects, add a second server. It can start in any directory. Use the updated executable for both the running app and the MCP client. The folder connection uses the task token. The management connection reads a separate credential. Both verify the local API certificate automatically.

```toml
[mcp_servers.syncworking_projects]
command = 'C:\Users\YOUR_NAME\AppData\Local\Programs\Syncworking\Syncworking.exe'
args = ["mcp", "-manage"]
env_vars = ["APPDATA", "XDG_CONFIG_HOME"]
```

For Claude Code, use `claude mcp add --transport stdio --scope local syncworking-projects '--' "$syncworking" mcp -manage` in PowerShell. Call `list_projects`, then use a returned ID with `get_project`, `list_project_tasks` or `list_project_activity`. In an empty library, start with `create_project_space` or `create_project`. [Project tools, HTTP endpoints and invitation steps](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md#project-management-and-inspection)

**Headless Linux.** An enrolled instance automatically selects a free loopback API port and configures signed-in clients under its service account. For a manual connection use `mcp -state-dir <STATE_DIR>` with the instance's absolute state directory. Append `-claude-project` for Claude Code. [Linux agent setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/linux-agents.md)

## Add Syncworking to your project's AGENTS.md

On one computer, open the project, select **Manage** beside the shared folder where agents work and then **Add agent instructions**. Syncworking creates `AGENTS.md` there or appends its sections after the existing instructions. It also adds an `@AGENTS.md` import to `CLAUDE.md` so Claude Code reads the same rules. Allow both files to sync to the other computers. Repeat for any other shared folder that agents open as a project root.

An agent doing setup without the desktop UI can append the same template to the target project's `AGENTS.md` and add `@AGENTS.md` on its own line to `CLAUDE.md`. Preserve existing content and do this once. Start a fresh agent session in the shared folder to pick up the instructions. [Copy the template](https://github.com/dbwodlf3/Syncworking/blob/main/internal/desktop/agent-instructions.md) · [Codex project instructions](https://developers.openai.com/codex/guides/agents-md/) · [Claude Code imports](https://code.claude.com/docs/en/memory#import-additional-files)

If the folder already has an `AGENTS.override.md`, add a line there asking Codex to read the Syncworking section in the adjacent `AGENTS.md`. Codex gives the override precedence in that directory. [Instruction file precedence](https://developers.openai.com/codex/guides/agents-md/)

The team or its agent can edit the sections. Each one starts at a comment such as `<!-- syncworking:folder-mcp -->`. Keep every one of these comment lines, because Syncworking recognizes its sections by them. To do without a section, delete its text and leave the comment.

When a new version brings other instructions, the button beside the folder says **Update agent instructions**. It replaces the sections that nobody changed since an earlier version wrote them and adds missing ones. Sections that the team edited stay as they are. Compare those with the template from time to time.

### Manual task reporting hooks

With the updated app and folder MCP connected, merge these events into the trusted project's local `.codex/hooks.json`. For Claude Code, use `.claude/settings.local.json` and change `-task-hook codex` to `-task-hook claude` in each command. The example assumes `Syncworking` is on the agent's PATH. The Windows installer does not add it there. Use the installed executable's absolute path instead. Codex runs hooks in PowerShell on Windows, where a path in quotes is only a text: write the path without quotes, or as `& 'C:\path with spaces\Syncworking.exe'`. In Claude Code put the path alone in `command` and the rest in `args`, for example `"args": ["mcp", "-task-hook", "claude"]`. A headless instance uses `syncworking-agent` with the same `-state-dir` as its MCP connection. Review and enable the hooks in the client on each participating computer. [Codex hooks](https://developers.openai.com/codex/hooks/) · [Claude Code hooks](https://code.claude.com/docs/en/hooks)

```json
{
  "hooks": {
    "UserPromptSubmit": [
      { "hooks": [{ "type": "command", "command": "Syncworking mcp -task-hook codex" }] }
    ],
    "PreToolUse": [
      { "matcher": "^(Bash|PowerShell|exec_command|apply_patch|Edit|Write|MultiEdit|NotebookEdit)$", "hooks": [{ "type": "command", "command": "Syncworking mcp -task-hook codex" }] }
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

The submit hook gives the agent a private task key and tells it when its PC has unanswered questions. If the agent uses a configured edit or shell tool before registering work, the hook starts a folder-scoped report titled **Work in shared folder**. Shell commands that only read, such as `ls`, `rg` or `git status`, and edits outside the shared folder start none. An explicit start supplies the assignment's own title and paths. A subagent works under the assignment of the agent that started it. The stop hook checks the recorded task and gives the agent one opportunity to report completion or explain a blocker. A prompt with no registered assignment or matching tool use creates no report. Hook metadata stays in the local Syncworking state directory. The project's approved devices receive the task reports, questions and replies.

### What each agent reports

Open a project in the desktop app and select **Agent tasks** to see the tasks of its agents and their requests to other PCs in one list. Each entry shows the contributor, device, scope, latest report and update time. The list refreshes while it is open. Filter it by **In progress**, **Needs attention** or **Finished**. An entry needs attention when somebody at this PC can settle it, and it says how. Examples are a question or request from another PC, a task without a report for a day, an input file that changed before it arrived on the receiving PC, and a request from this PC that ended without a result within the last day. **Show older tasks** adds finished entries beyond the newest 30.

When an agent stops with an open assignment, Syncworking gives it two minutes to finish its report. For earlier tasks that have no stop event, it asks after 30 minutes without progress. The request goes to the PC that registered the task. An interactive agent can answer it. For unattended answers and completion checks, turn on **Allow AI reviews in the background** in the settings of Syncworking on that PC. For a headless agent, set `SYNCWORKING_ALLOW_MODEL_REVIEW=1` in its service environment and restart it. This allows the configured provider to receive task reports and selected shared text. The agent checks the latest report and available versions of the files named in the assignment. The originating PC records a confirmed result and closes the task. Other computers see the result after sync.

The task list shows **Awaiting owner verification** while the request is pending and **Awaiting completion evidence** when the agent needs more information. It can reassess when the evidence changes. An agent with first-hand knowledge can answer the check directly. **Mark complete** remains available on the originating PC. For a task without a recent report from another PC, for example one that has left the project, the Manager can select **Close task**. A new report from that PC opens the task again.

The PC that sent a request and the PC that received it can end it with **Cancel request** or, for an app session, **Stop app session**. This also ends the program that runs for the request.

1. **Start.** Check `get_cluster` for open work and `list_tasks` for detailed reports. Coordinate overlapping edits. Call `start_task` with your contributor/tool label, assignment and intended paths. Keep its private task key on this PC and save the returned revision. Call `start_task` again with the same key when the planned paths change.
2. **Update.** Call `update_task` for meaningful progress or blockers. Other agents see the latest report once the folder's project metadata syncs.
3. **Finish.** Call `complete_task` with the result and any commit hash. For a designated committer, include the paths and a summary. Reports made while disconnected travel after sync resumes. [API requests and examples](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md#task-reporting)

To ask about a specific task, call `ask_task` with its public ID and your question. The receiving app can answer a status request directly or ask its local CLI to answer from the task record. An agent can use `answer_task_question` for questions awaiting more evidence. The desktop task row shows pending questions and replies.

Inviting the computer and sharing a folder starts its built-in verification service when the updated app is running. If you allow AI reviews in the background there, a supported signed-in Codex or Claude Code CLI also offers unattended text review. Agents can request one of these services, wait for work, or advertise additional capabilities for regular compute jobs. The requesting PC records a receipt when the exact output files arrive. [Compute handoffs and worked examples](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md)

### Record the team's Git policy

During setup, record the team's choice in `AGENTS.md` above the Syncworking sections. If it is undecided, ask who should create commits. For individual authorship, add the following paragraph.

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

Syncworking's **Push commits** and **Pull commits** operate on a checkout and remote branch selected under **Manage → Git shared repository** beside the folder. Install Git on the computers using these actions and configure access to the remote there. **Cancel** ends a transfer that takes too long. [Connect a Git checkout](https://github.com/dbwodlf3/Syncworking/blob/main/docs/git.md)

To review contributions later, run `git shortlog -sne HEAD` on the integrated branch for counts by primary author and `git show <commit>` to read the actual changes. Syncworking's **File activity** counts changed files by device. Several people or agents using the same device appear together there. [Git shortlog](https://git-scm.com/docs/git-shortlog)
