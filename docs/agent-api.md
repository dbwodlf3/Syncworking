# Local agent API

While Syncworking is running, tools on the same computer can inspect projects, read file changes and report work through the JSON API at `https://127.0.0.1:22255/api/v1`. The desktop instance also supports project setup, invitations and sync control. Each client calls its own computer's instance. Approved peers exchange task records and file activity through the project's sync connection.

| Connection | Working directory | Typical first call |
| --- | --- | --- |
| Folder MCP, `mcp` | A registered share or one of its subdirectories | `list_tasks` to read reports assigned to this folder |
| Project MCP, `mcp -manage` | Any directory on this computer | `list_projects` to find local project IDs and supported operations |

## Authentication

Authenticate the server with TLS 1.3 and the local `agent-api-cert.pem` trust file. Send `Authorization: Bearer <token>` on that connection. Configure the client to connect directly to loopback and disable redirects. The updated MCP executable does this automatically.

`agent-api-token` grants access to task reports, workspace lookup, folder handoffs, conflict reads and comparisons, and the project catalog. `agent-api-management-token` also grants access to management routes, including project details and file activity. Desktop instances support project creation, invitations and sync control. A task token sent to a management route receives HTTP 403. `mcp -manage` loads the management token. Both tokens and the trust file live in the same state directory.

| Platform | Token file |
| --- | --- |
| Windows | `%APPDATA%\Syncworking\agent-api-token` |
| macOS | `~/Library/Application Support/Syncworking/agent-api-token` |
| Linux | `$XDG_CONFIG_HOME/Syncworking/agent-api-token` or, when unset, `~/.config/Syncworking/agent-api-token` |
| Headless Linux agent | `<state-dir>/agent-api-token`. Read the automatically selected port from `<state-dir>/agent-api-port`, or set a fixed `-api-port <port>`. |

## Project management and inspection

Start the MCP server with `mcp -manage` to access this computer’s project library from any directory, including before the first project exists. The desktop instance supplies the setup and inspection tools below. A supervised Linux guest supports inspection, task questions and completion of its own verified work. `list_projects` returns `can_manage_projects` so HTTP clients can check whether project setup and sync controls are available. To use the folder-scoped task and worker tools in the same client, keep the existing `mcp` connection alongside it. [Client configuration](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer)

HTTP paths in these tables are relative to `/api/v1`. Use the local ID returned by `list_projects`, `create_project` or `join_project` as the MCP `project_id` or the HTTP `{id}`. For HTTP reads, pass filters in the query string. For writes and comparisons, send the listed arguments as a JSON object.

### Create a project and connect devices

| MCP tool | HTTP request | Arguments and result |
| --- | --- | --- |
| `list_projects` | `GET /projects` | Returns project spaces, registered projects and their local folders. |
| `create_project_space` | `POST /spaces` | Send `name`. Returns the space’s `id` and `name`. |
| `create_project` | `POST /projects` | Send `name`, optional `space_id` (defaults to `default`), and 1–12 folders across `folder_paths` (existing absolute directories) and `folder_names` (new managed folders). Returns the project details with sync running. |
| `start_sync` / `stop_sync` | `POST /projects/{id}/sync/start` or `/sync/stop` | Empty body or `{}`. Start returns project details. Stop keeps the registration and files. |
| `create_invite_code` | `POST /projects/{id}/invitations/code` | On the running Manager, send a local IPv4 `host` reachable by the guest. Use `get_project` → `sync.lan[].ip`. Returns `code` and its Unix expiry time. |
| `join_project` | `POST /join` | On the joining computer, send `code` and optional local `space_id`. Returns the local `id` to poll with `get_project` while approval is pending. |
| `list_nearby_devices` | `GET /nearby` | Returns discovered PCs with `id` and `can_invite`, and the local `invitations` inbox. |
| `invite_device` | `POST /projects/{id}/invitations/direct` | On the running Manager, send the nearby PC’s discovery ID as `peer_id`. |
| `respond_to_invitation` | `POST /invitations/respond` | On the recipient, send `invitation_id` and `decision` (`accept` or `decline`). After acceptance, look up the returned project `id` to get its two-digit `approval_code`. |
| `decide_join_request` | `POST /projects/{id}/admission` | On the Manager, send the pending request’s Syncthing `device_id` and `decision` (`approve` or `decline`). For direct approval, also send the two-digit `approval_code` from the recipient. Approval grants that device editing access. |
| `open_peer_desktop` | `POST /projects/{id}/desktop/open` | Available when `list_projects.can_open_peer_desktop` is true. Send the `device_id` of a peer with `directLan: true` in `get_project.sync.peers`. Returns the local Moonlight viewer name, process ID (`pid`) and `reused`. Check the viewer with the agent's screen tool for pairing errors or the live desktop. Further clicks, typing and screenshots use that same window. [Desktop sharing setup](agent-handoffs.md#work-in-another-pcs-desktop) |
| `check_peer_ssh` | `POST /projects/{id}/ssh/check` | Send the `device_id` of a direct LAN peer. `status` describes the SSH banner at the returned address and port. `login` separately reports pairing, approval, host-key mismatch, login denial or successful authentication. Only `authenticated` includes native `ssh_argv` and approved remote project folder paths. [SSH setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/installation.md#connect-to-a-peer-over-ssh) |
| `request_peer_ssh` | `POST /projects/{id}/ssh/request` | Request pairing with a direct Windows peer by `device_id`. Retrying reuses the same local key and request. The receiver approves in its local app. |
| `get_peer_git_status` | `POST /projects/{id}/ssh/git-status` | Send a `device_id` and `folder_id`. Returns the native SSH Git check's `exit_code`, `output` and optional `truncated` flag. A missing checkout returns 128. |

For example, call `create_project_space` with `{"name":"Studio"}`, then `create_project` with `{"name":"Scene","space_id":"<returned space id>","folder_names":["Assets","Notes"]}`. The result includes both absolute folder paths. To connect a second computer by code, create the invitation on the Manager, call `join_project` on the second computer, compare its `waiting_device_id` with the Manager’s `pending_request.device_id`, and approve that device. Keep invitation and approval codes between the intended participants. Project commands use the bundled Syncthing or the one on the desktop process’s `PATH`. [Invitation workflow](https://github.com/dbwodlf3/Syncworking/blob/main/docs/sharing.md)

### Inspect a project and its file changes

New activity records carry the reporting Syncthing device's signature over the project, batch and contents. `author_verified` is true for verified records. Older unsigned history remains readable with `author_verified: false`. The latest-files view prefers a verified record for each device and file. Individual file history includes all accepted records.

Large histories use a private local index. HTTP 202 with `status: indexing` and `retry_after_ms` means the first index is still being built. Repeat the same request after that interval. Indexed results include the page and total. `refreshing: true` means another batch of synchronized records is being incorporated. A concurrent request on the same project receives HTTP 429 with `Retry-After`.

| MCP tool | HTTP request | Result |
| --- | --- | --- |
| `get_project` | `GET /projects/{id}` | Local project name, space, role, `folders[].id/name/path`, sync status, peers, pending admission and direct invitation state. Stopped projects retain their folder information. |
| `list_project_tasks` | `GET /projects/{id}/tasks` | Task titles, assignees, scope, status, notes and revisions across the project. Optional `status` is `working` or `completed`. |
| `complete_local_task` | `POST /projects/{id}/tasks/complete` | Management connection. After verifying completion on the originating PC, send the public `task_id`, observed `revision` and result `note`. Works with earlier reports and lost private keys. |
| `list_project_handoffs` | `GET /projects/{id}/handoffs` | Compute requests, assigned workers, progress and outcomes across folders. |
| `list_project_activity` | `GET /projects/{id}/activity` | Latest recorded addition or modification per device and file, newest first. Each row includes `device_id`, `folder_id`, relative `path`, time and available version hashes. |
| `get_file_history` | `GET /projects/{id}/activity/history` | Pass `device_id`, `folder_id` and `path` from an activity row to read that device’s individual edits. |
| `get_file_version` | `GET /projects/{id}/activity/version` | Pass a recorded `hash`. Returns `mode` and text when available. |
| `compare_file_versions` | `POST /projects/{id}/activity/compare` | Pass `before` and `after` hashes from history to read the saved line changes. |
| `list_project_conflicts` | `GET /projects/{id}/conflicts` | Original paths and their known conflict copies. |
| `compare_conflict_files` | `POST /projects/{id}/conflicts/compare` | Send an `original` and a `copy` from the same listed conflict to read line changes. |

Activity and file history accept `days` (7 by default, 30, or 0 for all time), `offset` (default 0) and `limit` (default 100, maximum 500). Responses include `changes`, `offset` and `total`. For a baseline with only an `after` hash, use `get_file_version`. For an edit with both hashes, use `compare_file_versions`. A `pending` result means the recorded text has yet to arrive on this device. Older reports can contain just paths and times. [How Syncworking records file activity](https://github.com/dbwodlf3/Syncworking/blob/main/docs/file-activity-and-conflicts.md)

## Folder-scoped MCP and HTTP

For a stateful app on another PC, use the folder tools `open_app_session`, `run_app_script`, `get_app_session` and `stop_app_session`. Each also accepts POST at the folder's `/handoffs/<tool>` route with the same arguments. [App session protocol and examples](agent-handoffs.md#keep-an-app-session-open)

Codex and Claude Code can use the installed executable's `mcp` subcommand. Each connection binds to one registered shared folder on the local machine. Starting in a subdirectory binds the same share. Syncworking checks the binding again on every tool call. Task listings in MCP include reports assigned to that folder. Earlier project-wide reports without a folder ID remain in the desktop project's list. [MCP setup](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer) · [Compute handoffs](agent-handoffs.md)

For an HTTP integration with the same scope, resolve the working directory's symbolic links locally and call `GET /workspace?workspace=<URL-encoded-absolute-working-directory>`. Use the returned `project_id` and `folder_id` in `/projects/{id}/folders/{folder}` and supply the resolved `workspace` on **every** subsequent request. The MCP client does this automatically. Paths outside registered shares return 403. Overlapping registrations return 409.

| Route below the folder | Body or response |
| --- | --- |
| `GET /inbox` | Available when `GET /workspace` returns `folder_inbox=true`. Returns this PC's handoff, question and answer notices for the bound folder. `manual_handoff` indicates a handoff for a local interactive worker. Use the notice ID to read its full record. |
| `GET /tasks` | Lists this folder's tasks. Add `status=working` or `completed` to filter. |
| `GET /tasks/{task}` | Returns one report by public task ID in the bound folder. |
| `PUT /tasks` | Send `agent`, `title` and an array of relative `paths`. Put a freshly generated private UUID (32 lowercase hex characters) in the `X-Syncworking-Task-Key` header. Returns a public ID and revision. |
| `POST /tasks/check_work_scope` | Send planned `paths` and optionally your public `task_id`. Returns overlapping assignments, handoff outputs and known conflict pairs on this PC. |
| `POST /conflicts/compare_workspace_conflict` | Available when `GET /workspace` returns `folder_conflicts=true`. Pass a listed pair's `original` and `copy` to read their differences within the current working directory. |
| `PATCH /tasks` | Send `revision`, `status` and `note` with the same private key header from the originating installation. |
| `POST /task-questions/{tool}` | Send the arguments for `ask_task`, `list_task_questions` or `answer_task_question`. |
| `POST /handoffs/{tool}` | Send the same JSON arguments as the named MCP tool. An empty argument object is `{}`. |
| `POST /desktop/list_peer_desktops` | Lists the names and device IDs of approved project peers on verified direct LAN connections. An installed folder MCP with `-folder-id` can list peers when its workspace reports `folder_peer_desktop` or `folder_peer_ssh`. The connector reads the management token for peer calls and rechecks the bound workspace on each request. |
| `POST /desktop/open_peer_desktop` | Requires `folder_peer_desktop=true`. Send the chosen `device_id`. An explicitly selected PC can be opened independently of worker offers. Use `if_ready=true` or `min_resources` to recheck capacity when selecting a spare PC. The result identifies the local paired Moonlight window. |
| `POST /ssh/check_peer_ssh` | The installed Windows folder connector checks the live SSH endpoint for a `device_id` from `list_peer_desktops`. It returns the same fields as the project tool. |
| `POST /ssh/request_peer_ssh`, `POST /ssh/get_peer_git_status` | The folder connector requests pairing or runs Git status in its bound folder. Both accept the selected device ID and require `folder_peer_ssh=true`. |

The job and worker endpoints are `advertise_worker`, `list_workers`, `request_handoff`, `list_handoffs`, `get_handoff`, `report_handoff` and `reply_handoff`. A public task, worker or request ID can be shared with teammates. Keep private editing keys on the originating device. [Handoff lifecycle, files and example](agent-handoffs.md)

For proactive discovery, send `{"ready_remote_only":true}` to `list_workers`. Use `min_resources.cpu_idle_percent` or `min_resources.available_memory_mib` when the task has a known minimum. Each result includes its project device ID, the observed resource sample when available and the known pending job count for that PC in the folder. Pass `if_ready=true` and the same minimums when creating the handoff or app session. Keep the key on retries so a lost response can be recovered even after the worker becomes busy.

## Project-wide HTTP requests

Paths below are relative to the API base URL. Call `GET /projects` and match your checkout to the project whose `folders[].path` contains your working directory. If more than one project matches, use the intended project and space. Use the returned local `id` for subsequent requests on this computer. Approved peers can have different local IDs for the same shared project.

| Request | Response |
| --- | --- |
| `GET /projects` | `projects` lists each project's `id`, `name`, `space_id` and `folders`. Each folder has an `id`, a `name` and a local `path`. `project_spaces` lists each space's `id` and `name`. |
| `GET /projects/{id}/tasks` | Returns `project_id` and `tasks`. Filter with `?status=working` or `?status=completed`. |
| `PUT /projects/{id}/tasks/{task}` | Starts a task. Send `agent`, `title` and `scope`. Include `folder_id` for visibility in that folder's MCP list. A single registered folder is selected automatically. |
| `PATCH /projects/{id}/tasks/{task}` | Updates or completes a task. Send the last `revision`, `status` and a `note`. |
| `GET /projects/{id}/conflicts` | `project_id` and a `conflicts` array. Each entry has an `original` local path and a `copies` array of local paths. |
| `POST /projects/{id}/conflicts/compare` | Send a JSON object with `original` and `copy`, using the paths exactly as returned for the same conflict. The response contains `mode` and `hunks`. |

## Task reporting

The folder MCP accepts a standard hyphenated UUID or the hook's private key in `task_key`. Omitting `paths` in `start_task` selects the bound working directory. Omitting `revision` in an MCP update or completion reads the current revision before writing. An explicit stale revision still returns a conflict. Task reads include `needs_confirmation: true` for an open assignment awaiting a final report, lacking sufficient evidence, or last confirmed at least 24 hours ago. The stored status stays `working` until its owner confirms completion. [Local reporting hooks and desktop recovery](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer)

Use one random UUID per assignment, formatted as 32 lowercase hex characters without hyphens. Identify the contributor and tool in `agent`, for example `Editor / Codex`. Put the assignment in `title` and the shared folder and intended relative paths in `scope`. Both labels support 100 characters each. The scope allows 1,024 UTF-8 bytes and the progress note allows 2,048. Task contents are visible to the project's approved devices.

Creation returns HTTP 201 with `status: "working"` and `revision: 1`. Retry a lost response with the same ID and start body to receive the existing record. For updates, send `working` or `completed` and a nonempty note. Save the revision from each response. An identical retry returns the current record. Each task includes its latest note, contributor/tool label, originating device, and UTC creation and update times. Completed tasks remain available in the list.

The originating installation updates the task. A stale revision, an attempt to change a completed task, or an edit from another device returns HTTP 409. Reread the list before acting on a conflict. When handing work to another device, complete the first task with a handoff and reference its ID in the new assignment. Each computer sees the last reports it has received while disconnected. Reports converge when both peers resume syncing.

In PowerShell 7, define `Invoke-Syncworking` from the authentication example below and use the project ID matching the working folder. The three writes happen at the corresponding points in the assignment.

```powershell
$projectId = '<local-project-id>'
$tasks = "/projects/$projectId/tasks"
(Invoke-Syncworking GET "${tasks}?status=working").tasks

# Before editing
$taskId = [guid]::NewGuid().ToString('N')
$start = @{ agent = 'Editor / Codex'; title = 'Document setup'; scope = 'docs/installation.md' }
$task = Invoke-Syncworking PUT "$tasks/$taskId" $start

# After a meaningful change
$change = @{ revision = $task.revision; status = 'working'; note = 'Install steps drafted. Checking examples.' }
$task = Invoke-Syncworking PATCH "$tasks/$taskId" $change

# At handoff or completion
$change = @{ revision = $task.revision; status = 'completed'; note = 'Verified the examples. Ready for review.' }
$task = Invoke-Syncworking PATCH "$tasks/$taskId" $change
```

## Ask the PC that registered a task

The folder connection routes a question by public task ID. Agent and device labels may change. The originating installation's writer ID determines which PC can answer. Active and completed tasks both accept questions.

| MCP tool | Example arguments | Result |
| --- | --- | --- |
| `ask_task` | `{"task_id":"<task ID>","question":"Which tests passed?"}` | A question ID and creation time. An identical retry from the same PC returns the same question and any answer. Supply a fresh 32-character lowercase hex `request_id` to ask again. |
| `list_task_questions` | `{"inbox":true}` on the originating PC | Unanswered questions addressed to this installation. |
| `answer_task_question` | `{"question_id":"<question ID>","answer":"The export tests passed."}` | The recorded answer and its timestamp. Retrying the same answer is safe. |
| `list_task_questions` | `{"task_id":"<task ID>"}` on the asking PC | Questions for that task. The `answer` field appears when the reply syncs back. |

Question and answer text each allow 2,048 UTF-8 bytes. Messages are shared with approved project devices. An offline PC receives pending messages after sync resumes. Ordinary questions and answers preserve the task's revision and status.

Syncworking automatically asks for a completion check two minutes after a reporting turn ends with an open task, or after 30 minutes without a progress report for other open tasks. Any agent can request the same check immediately using `ask_task` with `{"task_id":"<task ID>","kind":"completion"}`. For unattended model responses, the originating PC must enable `SYNCWORKING_ALLOW_MODEL_REVIEW=1` before launch. It prefers the agent family named in the task. It compares the report with available evidence, including up to 64 KiB of named text files whose contents still match its local synced activity snapshots. A legacy report with no unique folder uses its recorded report and checkpoint.

A completion question carries `task_revision`. An agent on the originating PC may answer with `{"question_id":"<question ID>","task_revision":3,"outcome":"completed","answer":"Verified the export and its acceptance tests."}`. Use `working` or `unknown` for ongoing or unverified work. A confirmed result records the answer and closes the observed revision in one write. Pending checks survive restarts and sync interruptions. A newer progress report supersedes an older check.

For folder tasks, the originating PC's receiver answers `kind="status"` from the recorded status, time, revision and latest note. For an ordinary question it can ask a locally installed agent using the question and public task record, including its checkpoint. The original agent family is preferred when available. A question with insufficient evidence stays in the inbox for an interactive answer or a new task revision. Use `kind="interactive"` to address the interactive agent directly. Replies include their source when automatic and the task revision used. Filter by `asked_here=true` for questions originating on this PC.

`start_task` returns known overlaps with other active assignments and expected handoff outputs. To check again, call `check_work_scope` or POST `{"paths":["docs/guide.md"],"task_id":"<own public ID>"}` to the folder's `/tasks/check_work_scope` route. Parent directories cover their descendants. The result reflects the latest synced records, so disconnected peers can still begin overlapping work. Folder task updates accept an optional `checkpoint` with `changed_paths` relative to the caller's working directory and a `next_step`. Returned checkpoint paths are relative to the registered folder root.

For older tasks without a folder ID, use the management connection's `ask_project_task`, `list_project_task_questions` and `answer_project_task_question`. Include `project_id` with the same arguments. Their HTTP routes are `POST /projects/{id}/task-questions/{tool}` with the corresponding folder tool name. These task-reporting operations are also available on a supervised Linux guest.

## File conflicts

With `folder_conflicts=true`, registering a folder task or rechecking its scope returns a `file_conflicts` object. It matches planned paths against both originals and their Syncthing conflict copies. Its `status` is `pending` before the first scan of this registration, `partial` if a scan was interrupted or could not read the whole folder, and `ready` after a complete scan. New changes appear after the next local scan.

The result includes the total number of known matching pairs and up to 20 pairs per page. To read more, call `check_work_scope` with the same `paths` and set `conflict_offset` to the returned `next_offset`. Both paths in each pair are relative to the session's working directory. Pass the pair unchanged to `compare_workspace_conflict`, including when working in a subdirectory. For example, a session opened in `docs` can receive `{"original":"guide.md","copy":"guide.sync-conflict-20261204-101000-AAAAAAA.md"}`.

The comparison uses the same text and size limits as **Compare** in the app.

| Mode | Meaning |
| --- | --- |
| `diff` | `hunks` contains groups of changed lines and their surrounding context. |
| `same` | The files have the same displayed text. |
| `binary` | At least one file cannot be read as text. |
| `large` | The files exceed the size or line limit for a comparison. |

Each line in a diff hunk has `text`, `kind` (`context`, `original`, or `copy`), `original_line`, and `copy_line`. Line numbers start at 1. A zero means that line is absent from that version.

An invalid token returns HTTP 401. An unknown project or a conflict pair that is no longer available returns 404. During the initial folder scan, either conflict request can return 503. Retry after the scan finishes.

## Windows PowerShell example

Read the token and list the projects on this computer.

```powershell
$base = 'https://127.0.0.1:22255/api/v1'
$stateDir = Join-Path $env:APPDATA 'Syncworking'
$certificate = Join-Path $stateDir 'agent-api-cert.pem'
$tokenFile = Join-Path $stateDir 'agent-api-token'
$token = (Get-Content -LiteralPath $tokenFile -Raw).Trim()
function Invoke-Syncworking($method, $path, $body) {
    $options = @('-q', '--silent', '--show-error', '--fail-with-body', '--noproxy', '*',
        '--proto', '=https', '--cacert', $certificate, '--request', $method, '--header', '@-')
    if ($null -ne $body) {
        $options += @('--json', ($body | ConvertTo-Json -Compress))
    }
    $response = "Authorization: Bearer $token" | curl.exe @options "$base$path"
    if ($LASTEXITCODE -ne 0) { throw "Syncworking request failed ($LASTEXITCODE)" }
    $response | ConvertFrom-Json
}
(Invoke-Syncworking GET '/projects').projects
```

In the same session, replace `<project-id>` with an ID from the list. This compares the first available conflict pair.

```powershell
$projectId = '<project-id>'
$conflictPath = "/projects/$projectId/conflicts"
$conflicts = (Invoke-Syncworking GET $conflictPath).conflicts
if ($conflicts.Count -gt 0) {
    $first = $conflicts[0]
    $pair = @{
        original = $first.original
        copy = $first.copies[0]
    }
    Invoke-Syncworking POST "$conflictPath/compare" $pair
}
```
