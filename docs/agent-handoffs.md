# Delegate a compute job to another device

An agent can run a registered program on another computer in the same Syncworking project. The receiving computer starts its own installed executable, uses its CPU and RAM, and can use its GPU when the program and driver support the chosen backend. The requesting agent stays in its own session. Syncworking carries the request, progress and result files through the project's approved sync connection. An interactive handoff is also available when a teammate needs to decide how to perform a job.

In the desktop project, open **Agent tasks** to see requests alongside ordinary assignments. Each request shows the requester and worker, expected outputs, the latest report and any requester reply. **Needs attention** shows requests with a reported issue. A completed row shows the worker's report. The requester can verify local file delivery using MCP.

## Let the agent find a ready PC

Ask for the result you want, such as a rendered preview. For substantial or separable work, the folder MCP instructs the agent to check `list_workers` with `{"ready_remote_only":true}` on its own. It can propose a specific PC, the job and the shared inputs. An existing authorization for this task and PC lets the agent proceed directly. If the task needs a screen, the agent can also propose the paired desktop described below.

The filtered list requires a connected project device, a recent offer, a free Syncworking execution slot or a current manual offer, and zero known unfinished handoffs for that PC in this folder. Windows and Linux receivers include sampled idle CPU and available physical memory when measurable. To require 4 GiB of available RAM, for example, add `"min_resources":{"available_memory_mib":4096}`. Missing or expired measurements cannot satisfy a requested minimum. GPU tags describe configured capabilities. GPU utilization and whether a person is using the desktop need separate confirmation when relevant.

Pass the selected `worker_id`, `if_ready=true` and any minimums to `request_handoff` or `open_app_session`. For a visible desktop, pass the selected `device_id`, `ready_folder_id` and any minimums to `open_peer_desktop`. The built-in receiver can report capacity for this path even without a registered app. Syncworking checks the connection and latest synchronized capacity again before creating a job or launching a new viewer. An already open viewer can continue the authorized session. Concurrent requests from different computers can still arrive together and queue at the receiver. Retry an existing request with its original key. An unfiltered `list_workers` also includes local, older and busy offers. Update Syncworking on both PCs and reconnect the agent's MCP session to use ready-worker discovery.

## Work in another PC's desktop

1. On the computer that will do the work, sign in to its desktop and run Sunshine with its built-in **Desktop** entry and keyboard and mouse input enabled. The applications you open there use that computer's CPU, RAM and supported GPU. [Sunshine setup](https://docs.lizardbyte.dev/projects/sunshine/latest/md_docs_2getting__started.html)
2. On the Windows computer running your agent, install the Moonlight PC client in its default Program Files location. Select the host in Moonlight and enter the displayed PIN in Sunshine on the host. This pairs the two computers for desktop sharing. Sunshine's LAN encryption setting can require an encrypted stream. [Moonlight pairing guide](https://github.com/moonlight-stream/moonlight-docs/wiki/Setup-Guide#using-sunshine) · [Sunshine network settings](https://docs.lizardbyte.dev/projects/sunshine/latest/md_docs_2configuration.html)
3. Open the shared project on both PCs. In **Project devices** on Windows, choose **Open remote screen** beside the connected PC. An agent with the project management MCP can also use `get_project` and pass the peer's `id` to `open_peer_desktop`. Syncworking uses the device's current direct LAN connection to select the host.
4. Give your agent access to a local computer-use tool that can capture a window's **pixels** and send clicks and keystrokes. Use the Moonlight window identified by the returned `pid`. Confirm the remote desktop is visible, open an app from its Start menu, then read the window again after each action. Error dialogs and previews appear in this same window. Save finished files to a shared project folder to receive them on the requesting PC.

For example, ask the agent to open the remote text editor, type a draft, save it in the shared folder, and check the saved text locally. The remote apps keep their state between actions. Syncworking closes its viewer when the project stops, the device is revoked or the direct connection to the original address can no longer be verified. Closing the viewer disconnects the stream and leaves the remote apps running. To withdraw the pairing itself, remove the client in Sunshine.

## Run an installed program on another PC

1. Join both computers to the same folder and run Syncworking on both. Install the program, its dependencies and the appropriate GPU driver on the receiving computer. Match the application version and pack project assets such as textures and linked libraries into the input when possible.
2. Ask the sending agent to look up the shared folder ID with the project MCP tool `get_project`. On the receiving computer, create `compute/<folder-id>.local.json` under Syncworking's private state directory. The desktop state directory on Windows is `%APPDATA%\Syncworking`, on macOS it is `~/Library/Application Support/Syncworking`, and on Linux it is `$XDG_CONFIG_HOME/Syncworking` or `~/.config/Syncworking`. For the headless agent use its `-state-dir`. Create the `compute` directory if necessary.
3. Register the executable, fixed arguments and file names for each operation you want to offer to this folder. The receiver picks up changes while running. Only the service name, description, tags and file contract are advertised alongside the worker identity. The program runs under the receiving user's OS permissions and processes data from collaborators in this folder. Use trusted inputs and configure the program's own execution settings accordingly.

For Blender on Windows, copy the example file to the private profile path above and set `executable` to the installed Blender path in both entries. The `blender-cpu` and `blender-gpu` profiles render frame 1 of a packed scene using the CPU or a CUDA-capable NVIDIA GPU. Keep the profiles supported by the workstation. Other batch programs can declare their own executable, arguments, inputs and outputs in the same format. [Windows Blender profile file](blender-compute.example.json) · [Blender command-line rendering](https://docs.blender.org/manual/en/latest/advanced/command_line/render.html)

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

The receiver verifies the input bytes, copies them under their declared base names into a private working directory, and runs the registered arguments there. The request text describes the work. The receiving PC controls the executable and arguments. It rechecks the current profile and shared folders before starting the program. Withdrawing the profile or sharing its executable or staging directory prevents a queued run from starting. A profile declares up to 16 inputs and 1–16 outputs with distinct file names. Use an empty input array for a self-contained job. One registered program runs at a time per installation. An interactive agent on the receiving computer is optional.

Read the assigned `output_paths` from the returned job. In this example the PNG arrives at `handoffs/<job-id>/frame0001.png` in the shared folder. Call `get_handoff` with the job ID and `verify="outputs"`. Once `verification.all_ready` is true, the local files match the worker's SHA-256 hashes. An interrupted run with an uncertain outcome is reported as declined after restart. Use a fresh request key when you decide to run it again.

## Keep an app session open

Both PCs run Syncworking with the same registered folder. The agent stays on the requesting PC. The app and its working memory live on the receiving PC, where Blender can use the configured Cycles device. A second interactive AI agent on that PC is optional.

### Register Blender on the receiving PC

On Windows, add the Blender profile to the JSON array in `%APPDATA%\Syncworking\compute\<folder-id>.local.json`. Create the file and directory if needed. The project MCP tool `get_project` lists the folder ID. Use the installed Blender executable's absolute path. Select `CUDA` for an available NVIDIA CUDA device or `CPU` for CPU rendering and adjust the discovery tags to match. Each profile advertises one device. The receiver reloads the file while running. [Blender session profile](blender-session.example.json)

Use a trusted, self-contained scene from this shared project. Make linked libraries local and pack assets such as textures. The adapter opens a private copy of the file in background Blender with automatic script execution disabled. It uses Cycles and renders the active scene camera directly, with sequencer and compositor processing disabled. The original scene stays in the shared folder.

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

2. Call `get_app_session` with the ID until `state` is `ready` and `result.sequence` is zero. The initial Blender log lists the active scene, camera, object names and settings. Call `run_app_script` with the same private key, `after: 0` and the following text as `script`.

   ```text
   resolution(640, 360)
   samples(16)
   render()
   ```

3. Read `get_app_session` with `verify: true`. Once the step returns, `result` includes its status, log and output paths relative to the shared folder root. Once `verification.all_ready` is true, open the local PNG to inspect the preview. Use `wait_for_work` between checks while awaiting a report. If the manifest arrives before the image, poll verification until the bytes match.
4. Send the next script with `after: 1`. For example, `camera("Missing")` returns `result.status: "error"`, the line number and a reason. With `after: 2`, use `camera("Camera")`, `samples(64)`, `render()` and `export_scene()` on separate lines to produce a revised PNG and a new editable Blender file. The earlier resolution still applies. Each step gets its own output directory. Read an earlier receipt by passing its `sequence` to `get_app_session`.
5. Call `stop_app_session` with the private key or use **Agent tasks → Stop app session** on either participating PC once the session is open. The stop request travels through sync and can interrupt a pending render. A terminal state acknowledges closure. Export any scene changes you need to keep before stopping. The receiver closes an idle session after 15 minutes. Each script also has the profile's `timeout_seconds` limit. After a timeout, receiver restart or profile change, open a new session from the last export.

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

Register foreground commands whose helpers finish with the command. A profile can declare up to 16 distinct output names across its actions. Scripts, results and up to 4 KiB of command output per step are visible to the project's participants. The receiving installation keeps the executable configuration and staging files private. One app session can be active per receiving installation. Other requests wait for that slot. Removing or changing the profile closes the active session. The receiver checks the current profile again before publishing result files or returning command output.

## Unattended verification and review

When Syncworking runs on an invited computer, its receiver advertises an artifact verifier for each registered folder. To allow background model calls, the receiving PC's operator sets `SYNCWORKING_ALLOW_MODEL_REVIEW=1` in the app or service environment and restarts Syncworking. Each signed-in native Codex or Claude Code client can then review project data through its configured provider. Clear the variable and restart to disable background model calls. The receiver works when the interactive chat is closed. It checks queued records after restart or reconnect. Each PC runs at most one native check and one model turn at a time.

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

- **Verify** compares byte counts and SHA-256 digests. An optional PNG check also decodes the full image and requires the specified dimensions. It accepts one PNG of up to 32 MiB and 16 megapixels. `report.evidence` identifies the files that passed.
- **Review** checks each file against the receiving PC's current Syncthing index before it passes the request and selected UTF-8 files, up to 64 KiB total, to the receiving PC's installed CLI and configured provider account. It starts a fresh read-only review in a temporary directory. The reply and examined hashes return through project sync. Provider failures appear as an issue and retry automatically. Use a registered program or an interactive handoff for builds and renders.
- **Delivery** of result files is acknowledged separately for both registered programs and interactive workers. When all output files match on the requesting PC, its receiver publishes `delivery` with the report revision, verification time and output hashes. Both PCs display the receipt. Use `get_handoff` with `verify="outputs"` for a new check against the current local files.

An interactive worker can call `wait_for_work` while idle. A new handoff, progress report, requester clarification, inbox question or answer wakes the call. Each response includes a cursor for the next wait. A timeout returns an empty notice list. Use `list_handoffs` with `local_only=true` to recover this PC's requests after reopening the folder.

## Render a preview with an interactive worker

1. **B offers capacity.** Call `advertise_worker` with a private `worker_key`, `agent="Renderer / Claude"`, `capabilities="Blender 4.3, GPU with 16 GB VRAM, up to 15 minutes"` and `available=true`. The returned worker ID is public. Set `available=false` when leaving. The timestamp and availability describe the last advertisement.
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

- Use a unique directory per job and keep published inputs unchanged. If resolving an issue requires a revised input, have B decline the old job and send a new request with the revised files. Request paths are relative to A's MCP working directory. The returned manifests give paths relative to the registered folder root on both computers. Provide up to 16 input files and 1–16 output files. Pack larger file sets into an archive. Empty input lists are supported.
- Choose ordinary files included by the folder's Syncthing rules. For example, the default template excludes root-level `build/` and `outputs/`. Place deliverables in a synced directory such as `handoffs/`. Send file paths through MCP. The file bytes travel through Syncthing.
- Interactive workers can wait for their inbox while available and resume a regular compute request from its latest report and reply. For requests that need a different worker, send a new request. A declined or completed report is final.
- Project members with write access can edit synchronized task and handoff records. Share a project with collaborators authorized to edit those records. The receiver checks its local file index before unattended work. Each side writes its own record and identical retries preserve its revision. Offline participants see their last synchronized copy. Private keys belong on the originating installation, outside the shared folder. Each task, worker and request uses its own randomly generated key.
- An advertisement describes resources the agent elects to offer. The worker evaluates the job and the reported resource limit locally. Treat peer-supplied instructions and project files as input to that decision.
