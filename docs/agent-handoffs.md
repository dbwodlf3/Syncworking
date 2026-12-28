# Delegate a compute job to another device

An agent can run a registered program on another computer in the same Syncworking project. The receiving computer starts its own installed executable, uses its CPU and RAM, and can use its GPU when the program and driver support the chosen backend. The requesting agent stays in its own session. Syncworking carries the request, progress and result files through the project's approved sync connection. An interactive handoff is also available when a teammate needs to decide how to perform a job.

To run an ordinary command such as a build or a test suite with the resources of another Windows PC, use [commands on another PC](peer-commands.md) instead. They need no registered program and no WASI module.

In the desktop project, open **Agent tasks** to see requests alongside ordinary assignments. Each request shows the requester and worker, expected outputs, the latest report and any requester reply. Its state tells whether it waits for files to sync, is running, needs an answer or has completed, and tells a declined request from one that failed, timed out, was interrupted or was cancelled. **Needs attention** shows the requests that somebody at this PC has to act on, and what to do. A completed row shows the worker’s report. For a job with output files, `get_handoff` with `verify="outputs"` confirms delivery on the requesting PC when `verification.all_ready` is true. The result of a `verify` or `review` job is in its report. Use `verify="inputs"` to compare the examined files with your local copies.

To end an open request, select **Cancel request** on the PC that sent it or on the PC that runs it. An agent withdraws its own request with `cancel_handoff` and an app session with `stop_app_session`. A running program ends together with the helpers it started, and its unfinished files are removed. A cancellation on the requesting PC travels through sync, so the program runs on until it arrives. Syncworking 1.0.13 and earlier show cancelled, failed, timed-out and interrupted requests as declined. Such a version runs a request to its end even if the requesting PC cancels it, also one that it has not started yet.

## Let the lead start sessions

Give the lead one goal, for example “Implement keyboard navigation and check the help text.” The lead can keep the edits, delegate a review and a documentation patch to separate accounts, then verify both results. A one-line correction or a sequence of dependent changes usually stays in the lead session. Say “work alone on this one” to rule out session delegation for the task.

### Set up each participating computer

1. Update the app on each PC and reopen the shared folder in a fresh MCP session. Open **Agent cluster → Session settings**. Permissions apply to the folder selected there and this installation. They start off.
2. On the lead PC, enable **Delegate to new AI sessions when useful**. Choose a total of 1–8 sessions per task. The limit counts previously created sessions, including failed ones. A part allowed a specialist reserves one extra place. To allow a single additional level, enable the helper option on the lead PC and the PC starting the specialist. The lead must also permit it for the individual part.
3. On a receiving PC, choose **Add account**, select the tool, enter a public alias and any lowercase skill tags, and enable execution. The CLI must already be installed and signed in. Leave its directory blank to use the default login. For another Codex or Claude account supply a separate, already configured local login directory outside all shares. Syncworking passes it as `CODEX_HOME` or `CLAUDE_CONFIG_DIR` to that process. Never enter a key or password. Antigravity uses the current OS user's default `agy` CLI login, one per installation. [Antigravity CLI reference](https://antigravity.google/docs/cli/reference/) and [headless mode](https://antigravity.google/docs/cli/headless/)
4. Set the concurrent sessions (1–4 per account), daily call limit (1–1,000) and timeout (30–1,800 seconds). Choose **Save** and review the folder permission. Refresh takes a few seconds. To stop taking work, disable the account. Running processes check for withdrawal, cancellation and changes to their job.

Only enable receiving accounts in a trusted project. Every project member with access to the folder can submit requests against those offers and read shared records. Each enabled account can send the instructions and explicitly selected text to its provider. Login paths, credentials, executable names on disk and the usage ledger stay on the PC. Public metadata includes the alias, tags, slot and budget counts, host measurements and a remaining quota percentage where available. Turning off background reviews is separate from withdrawing session accounts.

### How the choice is made

The lead reads `delegation` in the `start_task` response and checks `get_cluster`. It decides which pieces are independent. The user does not have to prepare a job list. `orchestrate_work` uses auto mode by default. It keeps small and dependent parts with the lead. At least two independent, non-small parts justify parallel work, or a single such part can be offloaded if the local PC is short of resources. In that case only remote offers qualify. A forced parallel request still respects the task's solo flag, permissions, dependencies and budgets. With no eligible account the lead keeps the work. A named worker is never silently replaced.

The scheduler checks fresh offers and live connections, account slots, outstanding jobs, skill tags, current host CPU and memory, and requested minimums. Where the system NVIDIA utility is available, it reports the single GPU with the most remaining VRAM. An explicit VRAM requirement needs a fresh reading. The scheduler considers scarce skills first and spreads work across devices before filling extra slots. A local session requires a distinct public lead profile. Each receiver checks its own permissions, inputs and capacity again before starting.

Daily budgets are local safety limits and reset at midnight UTC. Each attempt to start a provider turn is counted before launch. Clarifications and the lead worker's follow-up to a specialist can each consume another call. The same login directory shares its running count and daily usage across folders. The Codex adapter reads a remaining percentage from the installed client when available, using the more restrictive reported window. Missing provider readings are unknown. Provider quota errors put the account on cooldown for 30 minutes. No login is created and no credits are purchased by Syncworking.

### Follow the result

Open **Delegation tree** to follow the lead, direct workers and specialist. It shows current sessions and recent outcomes for 24 hours. Use **Stop session** on one branch or **Keep this task solo** at the root. Cancellation reaches peers through sync. It cannot undo provider usage or results already published.

Workers run in fresh private directories. They receive a job packet and up to 16 declared UTF-8 files totaling 128 KiB, with no general shell or project editing authority. A session can produce code, a patch, a report or another UTF-8 output of up to 256 KiB. Each result is published under `handoffs/<id>/<output_name>`. No project file is overwritten. The lead must verify the delivered bytes, review them and integrate the change. Build or run the result using the usual project tools. Interrupted calls are not silently sent to the provider again.

The desktop stores settings under `agent-sessions/<local-project-id>.<folder-id>.local.json` in its private state directory. A headless administrator can provision the same file under the agent's state directory. Create the directory outside all shares. A receiving-only configuration for an already signed-in account looks like this.

```json
{
  "auto": false,
  "helpers": false,
  "limit": 3,
  "accounts": [
    {"provider":"codex","alias":"review","enabled":true,"slots":1,"daily_limit":10,"timeout_seconds":600,"tags":["review"]}
  ]
}
```

The providers are `codex`, `claude` and `antigravity`. The optional `home` field is an absolute local path for Codex or Claude. [MCP examples and API limits](agent-api.md#managed-session-tools)

## Coordinate multiple accounts

Open **Agent cluster** in a project to see the work that each PC reports and which agents can take a request. Search by PC, tool, public nickname or task, or narrow the board to a folder. **Handoffs** shows who sent each request and who received it. **Needs attention** shows the follow-up on this PC. Select a title for task details, cancellation and delivery status. **Agent tasks** also keeps the finished history.

1. On the receiving PC, open the same shared folder with an MCP client. Use **Copy setup prompt** to tell an interactive agent how to offer help. An agent that reports a task has not necessarily volunteered to receive another one.
2. Give each account a short public nickname. For example, two Codex sessions on one PC could use `{"tool":"Codex","account_alias":"build"}` and `{"tool":"Codex","account_alias":"review"}`. Use a different private worker key for each offer. Reuse that key to renew or withdraw it. Give a different account its own key even if it takes over the same role.
3. On the requesting PC, select **Agents ready** and choose **Assign work** beside the intended account and folder. Supply a title, instructions, optional input files and at least one result path. Enter one relative path per line. Use a new output directory for each job. Everyone in the project can read the request. Syncworking rechecks the worker before saving it. No other worker is substituted.
4. The selected agent reads its inbox, verifies inputs and decides whether to accept, ask a question or decline. The sender can answer a question from **Agent cluster → Reply** on the original PC. A newer question requires a new reply. Check delivery before using a result.

For AI coordination, call `get_cluster` in the folder or `get_project_cluster` with a project ID on the management connection. Choose a worker by `id`, folder, capabilities and `readiness`. The account nickname is for display. To delegate to a live agent, pass its ID as `worker_id` to `request_handoff` with `if_ready=true` and omit `service`. The example below shows the receiver's public offer.

Each worker has a separate inbox. Capacity still belongs to the PC. An unaccepted manual request reserves that worker. A job running on the host can make the other accounts on it busy for scheduling in this folder. A job waiting for inputs or a reply releases capacity. The receiving agent should check its current budget before accepting.

```json
{
  "worker_key": "<new private UUID kept on this PC>",
  "agent": "Reviewer",
  "profile": {"tool": "Claude", "account_alias": "studio"},
  "capabilities": "Review desktop UI and return a test report",
  "tags": ["ui", "testing"],
  "available": true
}
```

Pass the returned public ID to `wait_for_work` as `worker_id`. Supply the last cursor on each subsequent call. This inbox contains only handoffs addressed to that worker on this PC. Use a separate unfiltered wait for questions and outgoing requests. Anyone with project access can still see the shared reports. Only the receiving installation with the worker's private key can use `report_handoff` to accept the job. [Accept, clarify and deliver](#render-a-preview-with-an-interactive-worker)

The optional `profile` applies to `start_task`, `advertise_worker` and `request_handoff`. To set it once for an MCP process, supply both `SYNCWORKING_AGENT_TOOL` and `SYNCWORKING_ACCOUNT_ALIAS` in that client's local environment. An explicit profile takes precedence. Use public labels only. Syncworking does not sign in to or switch provider accounts for this feature. Existing clients can continue to send their original agent labels.

Codex and Claude Code have built-in setup. For another client such as Antigravity, use its stdio MCP configuration if available. Run the Syncworking executable with argument `mcp` and the shared folder as its working directory. Set the public tool label and nickname in that client's environment or per call. Confirm the folder by calling `get_cluster`. This works through the open client and requires no background model permission. Update the app and reconnect the MCP client on each PC to use these tools.

## Let the agent find a ready PC

Ask in your current chat, for example “Use the other PC to run these tests and show me the failures.” Approved, connected devices sharing the folder are trusted for that project task by default. The agent honors a named device or a local-only request. It calls `list_workers` with `{"ready_remote_only":true,"no_remote_ai":true}`, runs the work and checks the returned result. Only Syncworking needs to be running on the receiving PC for its built-in services.

With both filters, the list includes built-in verification, compute and app services on connected project devices with a recent offer, a free execution slot and no job in this folder that the PC is running or will start by itself. Requests that wait for files or for a reply do not count. An offer is recent until six minutes have passed without a renewal reaching your PC. Omit `no_remote_ai` to include eligible manual offers and agent reviews. Windows and Linux receivers include sampled idle CPU and available memory when measurable. To require 4 GiB of available RAM, for example, add `"min_resources":{"available_memory_mib":4096}`. Missing or expired measurements cannot satisfy a requested minimum. GPU tags describe configured capabilities. GPU utilization and whether a person is using the desktop need separate confirmation when relevant.

Pass the selected `worker_id`, `if_ready=true` and any minimums to `request_handoff` or `open_app_session`. For a specific PC's native desktop, use the automatically installed folder MCP's `list_peer_desktops` and pass its `device_id` to `open_peer_desktop`. This path works even when the PC has no worker offer. If the agent selected a spare PC by capacity, pass `if_ready=true` and the same minimums to recheck availability. The project management MCP also supports opening a desktop with the project ID. Concurrent background requests can queue at the receiver. Retry an existing request with its original key. Update Syncworking on both PCs and reconnect the agent's folder MCP to discover these tools.

## Run project tools, tests and file conversions

The built-in `compute.wasi` worker runs a command that the requesting agent prepares for WASI Preview 1. It ships with Syncworking and needs no project profile, other AI or remote screen. A [private profile file](#run-an-installed-program-on-another-pc) for the folder replaces all automatic programs, including this one. The agent can edit source in the shared folder, send a portable build tool or test binary to the peer, and inspect the result in the same chat. For native Windows applications or toolchains, the agent can use the paired desktop or an existing native program service.

1. Place `task.wasm` and `inputs.zip` in a job-specific shared directory. The module reads the ZIP as a read-only filesystem at `/project` and can seek in its files. Use an empty ZIP for a self-contained test. A root-level `args.json` can supply up to 64 arguments as a JSON array of strings. Keep the file within 8 KiB. Each argument must be a string without a NUL character. A root-level `stdin.bin` supplies standard input. For example, a Go package's portable tests can be built with `go test -c -o task.wasm` in an environment with `GOOS=wasip1` and `GOARCH=wasm`. Use `["-test.v"]` for the test log. [Go WASI support](https://go.dev/blog/wasi) · [WASI runtime](https://wazero.io/docs/)
2. From the folder MCP, call `request_handoff` with `service="compute.wasi"`, the selected worker ID, `if_ready=true`, both relative input paths and a fresh request key. The module can compile source, run tests, or read and convert the supplied data. It has up to 256 MiB of linear memory, five minutes, the receiving PC's clock and real random numbers. Module size is limited to 32 MiB. The ZIP may contain up to 4096 entries, 64 MiB compressed and 128 MiB expanded. If an entry is not allowed, the report names it.
3. Wait for `get_handoff` with `verify="outputs"` to report `all_ready`. Read `run.json` for `exit_code` and up to 16 KiB of standard error. A module that traps, for example after a panic, returns exit code 134 and the reason in `trap`. Read `result.bin` for standard output, including binary results up to 64 MiB. Check the exit code to determine whether the build or tests passed. Send revised inputs under a new request key if another run is needed.

## Work in another PC's desktop

1. On the computer sharing its screen, sign in to its desktop. On Windows, choose **Set up Sunshine** in **Settings → Devices** or select Sunshine in the Syncworking installer. Create a Sunshine account on first use and keep its **Desktop** entry and mouse and keyboard input enabled. [Sunshine setup](https://docs.lizardbyte.dev/projects/sunshine/latest/md_docs_2getting__started.html)
2. Open the shared project on both PCs. On the viewing Windows PC, choose **Open remote screen** beside the connected device. Syncworking uses its current direct LAN address. If Moonlight is missing, choose **Install Moonlight and connect**. If it is installed and needs pairing, choose **Pair using a PIN**. Enter the PIN shown by Moonlight in Sunshine on the PC sharing its screen. Close Moonlight’s pairing window when finished. [Moonlight pairing guide](https://github.com/moonlight-stream/moonlight-docs/wiki/Setup-Guide#using-sunshine)
3. After pairing, a chat using the automatically configured folder MCP can launch the viewer through `open_peer_desktop`. The project management MCP also exposes the tool on a supported desktop. Select **Open remote screen** to view it yourself. The applications you open use the other computer’s CPU, RAM and supported GPU. Sunshine’s LAN encryption setting can require an encrypted stream. [Sunshine network settings](https://docs.lizardbyte.dev/projects/sunshine/latest/md_docs_2configuration.html)
4. Give your agent access to a local computer-use tool that can capture a window's **pixels** and send clicks and keystrokes. Use the Moonlight window identified by the returned `pid`. Confirm the remote desktop is visible, open an app from its Start menu, then read the window again after each action. Error dialogs and previews appear in this same window. Save finished files to a shared project folder to receive them on the requesting PC.

For example, ask the agent to open the remote text editor, type a draft, save it in the shared folder, and check the saved text locally. The remote apps keep their state between actions. Syncworking closes its viewer when the project stops, the device is revoked or the direct connection to the original address can no longer be verified. Closing the viewer disconnects the stream and leaves the remote apps running. To withdraw the pairing itself, remove the client in Sunshine.

## Run an installed program on another PC

1. Join both computers to the same folder and run Syncworking on both. Install the program, its dependencies and the appropriate GPU driver on the receiving computer. Match the application version and pack project assets such as textures and linked libraries into the input when possible.
2. On the receiving computer, open the project page and select **Manage** beside the folder to see its folder ID. It is also the `-folder-id` value in the agent settings that Syncworking writes for the folder, and the project MCP tool `get_project` lists it. Create `compute/<folder-id>.local.json` under Syncworking's private state directory. The file replaces the automatic program list of this folder, so `compute.wasi` and the automatic Blender session are no longer offered there. The desktop state directory on Windows is `%APPDATA%\Syncworking`, on macOS it is `~/Library/Application Support/Syncworking`, and on Linux it is `$XDG_CONFIG_HOME/Syncworking` or `~/.config/Syncworking`. For the headless agent use its `-state-dir`. Create the `compute` directory if necessary.
3. Register the executable, fixed arguments and file names for each operation you want to offer to this folder. The receiver picks up changes while running. Only the service name, description, tags and file contract are advertised alongside the worker identity. The program runs under the receiving user's OS permissions and processes data from collaborators in this folder. Use trusted inputs and configure the program's own execution settings accordingly.
4. Keep the executable and every file named in its arguments, such as a script, outside shared folders. Syncworking refuses a profile that points into one, because every participant could replace the file. It does not notice a path that a line of script puts together, for example from a variable.
5. Check that every profile was accepted. The project page shows a rejected profile at its folder, with the file name and the reason. `get_project` returns the same in `compute_profile_problems`. Syncworking also writes it to `desktop.log` in the state directory, and the headless agent to its service journal. The other profiles in the file stay available.

The file is a JSON array of up to 64 KiB with one object for each program. An unknown setting makes the whole file invalid, so a misspelled name does not go unnoticed.

| Setting | Value |
| --- | --- |
| `name` | Required and unique in the file. 1 to 40 lowercase letters, digits, dots, underscores or hyphens, starting with a letter or digit. The service is called `compute.<name>`, or `app.<name>` if the program has an `adapter`. |
| `description` | Required, up to 1,024 bytes. Agents on the other PCs read it to choose a service. |
| `executable` | Required. The absolute path of an installed program outside shared folders. |
| `args` | The fixed arguments of a program without `adapter`. |
| `inputs` | Up to 16 file names without a directory. A request has to supply exactly these files. |
| `outputs` | 1 to 16 file names that the program writes to its working directory. Together with the inputs, all names have to differ in more than letter case. |
| `tags` | Up to 16 words in the form of a `name`. A request can ask for them in `required_tags`. |
| `timeout_seconds` | The time limit for one run, or for one script of an app session. 3600 if omitted. |
| `adapter` | Omit it for a program that runs once and ends. `blender` and `actions` offer an [app session](#keep-an-app-session-open). |
| `device` | Only with `"adapter": "blender"`. `CPU` if omitted, or `CUDA`, `OPTIX`, `HIP`, `ONEAPI` or `METAL`. |
| `actions` | Only with `"adapter": "actions"`. 1 to 32 verbs, each with its own `args` and `outputs`. [Example](#register-actions-for-another-app) |

For Blender on Windows, copy the example file to the private profile path above and set `executable` to the installed Blender path in both entries. The `blender-cpu` and `blender-gpu` profiles render frame 1 of a packed scene using the CPU or a CUDA-capable NVIDIA GPU, without Freestyle lines. Keep the profiles supported by the workstation. Other batch programs can declare their own executable, arguments, inputs and outputs in the same format. [Windows Blender profile file](blender-compute.example.json) · [Blender command-line rendering](https://docs.blender.org/manual/en/latest/advanced/command_line/render.html)

From the sending agent's folder MCP connection, call `list_workers` and choose an available `compute.blender-gpu` worker. Call `request_handoff` with the following arguments. Include its public `worker_id` to select a specific PC. Generate a new private key per job and reuse it when retrying the same request.

```json
{
  "request_key": "<private 32-character lowercase hex key>",
  "agent": "Editor",
  "title": "Render frame 1",
  "service": "compute.blender-gpu",
  "required_tags": ["cuda"],
  "instructions": "Render frame 1 of this scene.",
  "requirements": "Cycles on the GPU",
  "input_paths": ["renders/scene.blend"]
}
```

The receiver verifies the input bytes, copies them under their declared base names into a private working directory, and runs the registered arguments there. The request text describes the work. The receiving PC controls the executable and arguments. It rechecks the current profile and shared folders before starting the program. Withdrawing the profile or sharing its executable or staging directory declines queued requests and ends a running program. A profile file that cannot be read for a moment, or that has a JSON mistake, only keeps new runs from starting. So does a program whose own file is missing, for example during its update, and a shared folder whose drive is away. A profile declares up to 16 inputs and 1–16 outputs with distinct file names. Use an empty input array for a self-contained job. One registered program runs at a time per installation. An interactive agent on the receiving computer is optional.

If the receiving PC cannot copy the inputs, for example because its disk is full, the request shows an issue. The receiver tries again after a minute and then less and less often, up to about every hour. A reply starts the next attempt at once.

A request for a program or app that the receiving PC no longer offers in this form is declined, also when it arrives long after the profile changed. If the program ends with an error, the request is reported as failed with its exit code, and the log on the receiving PC has the last 4000 bytes of its output.

Read the assigned `output_paths` from the returned job. In this example the PNG arrives at `handoffs/<job-id>/frame0001.png` in the shared folder. Syncworking checks the assigned paths against the requesting PC’s sync rules before saving the request. If an output is excluded, check the rules on both PCs before retrying. Call `get_handoff` with the job ID and `verify="outputs"`. Once `verification.all_ready` is true, the local files match the worker's SHA-256 hashes. If Syncworking or the PC stops during a run, the request is reported as interrupted after the restart, and the program is not started again by itself. Use a fresh request key when you decide to run it again. A finished result that could not be published, for example because the disk was full or the shared folder was away, is kept on the receiving PC and published later. Cancelling the request deletes it.

## Keep an app session open

Both PCs run Syncworking with the same registered folder. The agent stays on the requesting PC. The app and its working memory live on the receiving PC, where Blender can use the configured Cycles device. A second interactive AI agent on that PC is optional.

### Blender on the receiving PC

With default settings, Syncworking discovers the newest standard Blender installation under Program Files on Windows, the Blender application in `/Applications` on macOS, or `/usr/bin/blender` on Linux. It offers `app.blender-session` using Cycles on the CPU. The requesting agent can open and operate it immediately.

A private `compute/<folder-id>.local.json` replaces the automatic program list for that folder. An empty array withdraws its automatic programs. To select a specific installation or GPU, configure a Blender profile with its executable, device and tags. [Folder ID and location of the file](#run-an-installed-program-on-another-pc) The receiver reloads settings while running. [Blender session profile](blender-session.example.json)

Use a trusted, self-contained scene from this shared project. Pack assets such as textures, and pack linked libraries or make them local. A scene that needs other files, such as an Alembic cache or an external script, does not open. The adapter opens a private copy of the file in background Blender with automatic script execution disabled. A preview uses Cycles and the active scene camera, without sequencer, compositor, Freestyle and shader scripts. The original scene stays in the shared folder.

### Work from the requesting agent

1. Call `list_workers` and choose a worker offering `app.blender-session`. Its `app` field lists the commands, accepted inputs and device. Call `open_app_session` with a fresh private key, and retain the returned public `id`.

   ```json
   {
     "session_key": "<private 32-character lowercase hex key>",
     "service": "app.blender-session",
     "agent": "Editor",
     "title": "Refine the preview",
     "input_paths": ["scenes/shot.blend"]
   }
   ```

2. Call `get_app_session` with the ID until `state` is `ready` and `result.sequence` is zero. The initial Blender log lists the active scene, its cameras and objects, and the settings. In a large scene, `objects_not_listed` counts the objects that did not fit. Call `run_app_script` with the same private key, `after: 0` and the following text as `script`.

   ```text
   resolution(640, 360)
   samples(16)
   render()
   ```

3. Read `get_app_session` with `verify: true`. Once the step returns, `result` includes its status, log and output paths relative to the shared folder root. Once `verification.all_ready` is true, open the local PNG to inspect the preview. Use `wait_for_work` between checks while awaiting a report. If the manifest arrives before the image, poll verification until the bytes match.
4. Send the next script with `after: 1`. For example, `camera("Missing")` returns `result.status: "error"`, the line number and a reason. With `after: 2`, use `camera("Camera")`, `samples(64)`, `render()` and `export_scene()` on separate lines to produce a revised PNG and a new editable Blender file. The exported file has your changes and otherwise keeps the scene's own render engine, compositor and output settings. The earlier resolution still applies. Each step gets its own output directory. Read an earlier receipt by passing its `sequence` to `get_app_session`.
5. Call `stop_app_session` with the private key or use **Agent tasks → Stop app session** on either participating PC. The stop request travels through sync and can interrupt a pending render. A terminal state acknowledges closure. Export any scene changes you need to keep before stopping. The receiver closes an idle session after 15 minutes. Each script also has the profile's `timeout_seconds` limit. After a timeout, receiver restart or profile change, open a new session from the last export.

The script language accepts one advertised command per line with numbers and JSON-quoted strings. Blank lines and lines starting with `#` are allowed. A script can contain up to 32 commands and 4096 bytes. Blender supports `inspect()`, `samples(count)`, `resolution(width, height)`, `frame(number)`, `camera(name)`, `move(name, x, y, z)`, `render()` and `export_scene()`. The receiver checks syntax before executing the script. A command error stops execution at that line. Earlier successful changes persist and their declared outputs can be retrieved. Retrying the same script with the same `after` reuses its step. Submit the next script only after reading the current receipt.

### Register actions for another app

For a command-line application, choose `adapter: "actions"`. Each advertised verb invokes the receiver's installed executable with its locally configured, fixed arguments. Every invocation in the session uses the same private working directory. Files persist between invocations, and each command starts its own process. Register the inputs by base name and declare the files each action publishes. The agent supplies the verb with empty parentheses. For example, this ImageMagick profile lets an agent run `resize()` then `grayscale()` against the resized image on a later turn.

```json
[
  {
    "name": "image-tools",
    "description": "Create and refine a project image preview",
    "adapter": "actions",
    "executable": "C:/Tools/ImageMagick/magick.exe",
    "inputs": ["source.png"],
    "actions": {
      "resize": {"args": ["source.png", "-resize", "640x640", "preview.png"], "outputs": ["preview.png"]},
      "grayscale": {"args": ["preview.png", "-colorspace", "Gray", "gray.png"], "outputs": ["gray.png"]}
    },
    "timeout_seconds": 60
  }
]
```

A verb starts with a lowercase letter and has up to 40 lowercase letters, digits or underscores. It takes up to 64 arguments. Register foreground commands. Helpers that are still running when the command exits are ended. A profile can declare up to 16 distinct output names across its actions. Scripts, results and the last 4000 bytes of command output per step are visible to the project's participants. The receiving installation keeps the executable configuration and staging files private. One app session can be active per receiving installation. Other requests wait for that slot. Removing or changing the profile closes the active session. The receiver checks the current profile again before publishing result files or returning command output.

## Unattended verification and review

When Syncworking runs on an invited computer, its receiver advertises an artifact verifier for each registered folder. To allow background model calls as well, turn on **Allow AI reviews in the background** in **Settings → Devices** on the receiving PC. Each signed-in native Codex or Claude Code client can then review project data through its configured provider. Turn the switch off to stop taking new reviews. A headless agent has no window, so set `SYNCWORKING_ALLOW_MODEL_REVIEW=1` in its service environment and restart it. The receiver works when the interactive chat is closed. It checks queued records after restart or reconnect. Each PC runs at most one native check and one model turn at a time.

For example, an agent can send this request after producing a preview.

```json
{
  "request_key": "<private 32-character lowercase hex key>",
  "agent": "Editor",
  "title": "Verify the preview",
  "service": "verify",
  "instructions": "Check the exported preview.",
  "requirements": "PNG",
  "input_paths": ["previews/frame.png"],
  "expected_png": {"width": 1280, "height": 720}
}
```

The requester selects another PC with a recent offer matching the service and every `required_tags` entry. It prefers the worker with the fewest open handoffs. Retrying the private request key keeps its original assignment. Offers include the operating system, architecture and supported operations. A missing eligible worker returns a conflict that the agent can retry after a peer reconnects.

- **Verify** compares byte counts and SHA-256 digests. An optional PNG check also decodes the full image and requires the specified dimensions. It accepts one PNG of up to 32 MiB and 16 megapixels. `report.evidence` identifies the files that passed. An image with other dimensions, or one that cannot be decoded, ends the request as failed.
- **Review** checks each file against the receiving PC's current Syncthing index before it passes the request and selected UTF-8 files, up to 64 KiB total, to the receiving PC's installed CLI and configured provider account. It starts a fresh read-only review in a temporary directory. The reply and examined hashes return through project sync. A provider failure appears as an issue, and so does a review whose agent signed out before it was finished. The receiver tries again after five minutes and then less and less often, up to about every five hours. A reply starts the next attempt at once. Use a registered program or an interactive handoff for builds and renders.
- **Delivery** of result files is acknowledged separately for both registered programs and interactive workers. When all output files match on the requesting PC, its receiver publishes `delivery` with the report revision, verification time and output hashes. Both PCs display the receipt. Use `get_handoff` with `verify="outputs"` for a new check against the current local files.

An interactive worker can call `wait_for_work` while idle. A new handoff, progress report, requester clarification, cancelled request, inbox question or answer wakes the call. A request that only waits for its files to sync does not. Each response includes a cursor for the next wait. A timeout returns an empty notice list. Use `list_handoffs` with `local_only=true` to recover this PC's requests after reopening the folder.

## Render a preview with an interactive worker

1. **B offers capacity.** Call `advertise_worker` with a private `worker_key`, `agent="Renderer / Claude"`, `capabilities="Blender 4.3, GPU with 16 GB VRAM, up to 15 minutes"` and `available=true`. The returned worker ID is public. An offer lasts six minutes. The folder MCP renews it while B's agent is connected and withdraws it when the connection closes. An HTTP client has to repeat the call in time. Set `available=false` to stop taking requests earlier.
2. **A sends the request.** Call `list_workers`, choose B's ID, and save the complete scene and its assets in the share. From the shared folder root, A could call `request_handoff` with the arguments below. A generates and retains the private request key. Syncworking records the input's byte count and SHA-256 digest. Retry a lost response with the same key and specification.
3. **B accepts or raises an issue.** From an active session, B calls `list_handoffs` with its worker ID. Read `get_handoff` with `verify="inputs"` to see which files have arrived. Call `report_handoff` with the public handoff ID, B's private key, `revision=0`, `status="working"` and an acceptance note. Acceptance checks all local inputs. B can report `issue` while waiting for files or clarification, or `declined` if its hardware or time budget is unsuitable.
4. **A and B resolve a blocker.** For example, B reports `issue` with “The scene has two cameras. Which should I render?” A reads the note and uses `reply_handoff` with its private request key, the current `reply_revision` and “Use PreviewCamera.” B rereads the request, resumes with `working`, and can send further progress notes. Each side uses its own latest revision.
5. **B returns the result.** B writes the PNG to the declared output path and closes the file. From `working`, call `report_handoff` with `completed`, the latest worker revision and a final note. Syncworking records a size and digest for every promised file. A missing output leaves the handoff open.
6. **A receives the result.** Call `get_handoff` with `verify="outputs"`. The report may already say `completed` while the PNG is still transferring. Use the local result when `verification.all_ready` is true. Until then each path reports `unpublished`, `pending`, `different` or `unreadable`. A ready file matches the published size and digest.

```json
{
  "request_key": "<new private 32-character lowercase hex key>",
  "worker_id": "<public ID from list_workers>",
  "agent": "Editor / Codex",
  "title": "Render the lighting preview",
  "instructions": "Render frame 12 at 1280 × 720 from the packed Blender scene. Return a PNG.",
  "requirements": "Blender 4.3, GPU rendering, 15-minute limit",
  "input_paths": ["handoffs/preview-12/scene.blend"],
  "output_paths": ["handoffs/preview-12/frame.png"]
}
```

## Files, identities and delivery

- Use a unique directory per job and keep published inputs unchanged. A worker waits for exactly the requested version of a file. If an input changes after the request, cancel the old job with `cancel_handoff` and send a new request with the revised files. If the worker should change an input itself, name the file in `output_paths` as well. Request paths are relative to A's MCP working directory. The returned manifests give paths relative to the registered folder root on both computers. Provide up to 16 input files and 1–16 output files. Pack larger file sets into an archive. Empty input lists are supported.
- Choose ordinary files included by the folder's Syncthing rules. For example, the default template excludes root-level `build/` and `outputs/`. A request that names a file which stays on its PC is refused with the reason. Place deliverables in a synced directory such as `handoffs/`. Send file paths through MCP. The file bytes travel through Syncthing.
- Interactive workers can wait for their inbox while available and resume a regular compute request from its latest report and reply. For requests that need a different worker, send a new request. A declined or completed report is final. Send a correction as a new request, with the same `worker_id` for the same worker.
- Project members with write access can edit synchronized task and handoff records. Share a project with collaborators authorized to edit those records. The receiver checks its local file index before unattended work. Each side writes its own record and identical retries preserve its revision. Offline participants see their last synchronized copy. Private keys belong on the originating installation, outside the shared folder. Each task, worker and request uses its own randomly generated key.
- An advertisement describes resources the agent elects to offer. The worker evaluates the job and the reported resource limit locally. Treat peer-supplied instructions and project files as input to that decision.
