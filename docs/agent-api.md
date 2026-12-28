# Local agent API

While Syncworking is running, tools on the same computer can inspect projects, read file changes and report work through a JSON API at `https://127.0.0.1:<port>/api/v1`. The desktop instance also supports project setup, invitations and sync control. Each client calls its own computer's instance. Approved peers exchange task records and file activity through the project's sync connection.

| Connection | Working directory | Typical first call |
| --- | --- | --- |
| Folder MCP, `mcp` | A registered share or one of its subdirectories | `get_cluster` to see work, requests and workers in this folder |
| Project MCP, `mcp -manage` | Any directory on this computer | `list_projects` to find local project IDs and supported operations |

Both MCP servers also start while Syncworking is closed. Their tools then answer that it is not running. Once the app runs, the same session continues and receives the tools that depend on this PC.

## Authentication

Each instance keeps these files in its state directory.

| File | Use |
| --- | --- |
| `agent-api-port` | The port of the running instance. The desktop app uses 22255, or a free port if another program or account holds that one. A headless agent selects a free port unless you set one with `-api-port <port>`. |
| `agent-api-cert.pem` | The certificate that the server presents. |
| `agent-api-token` | Grants access to task reports, workspace lookup, folder handoffs, conflict reads and comparisons, and the project catalog. |
| `agent-api-management-token` | Also grants access to management routes, including project details, file activity and the operations on another PC. `mcp -manage` loads this token. |

| Platform | State directory |
| --- | --- |
| Windows | `%APPDATA%\Syncworking` |
| macOS | `~/Library/Application Support/Syncworking` |
| Linux | `$XDG_CONFIG_HOME/Syncworking` or, when unset, `~/.config/Syncworking` |
| Headless Linux agent | The directory passed as `-state-dir` |

Authenticate the server with TLS 1.3 and `agent-api-cert.pem` as the only trusted certificate. Send `Authorization: Bearer <token>` on that connection. Configure the client to connect directly to loopback and disable redirects. The MCP servers do this automatically. [PowerShell example](#windows-powershell-example)

### Refused requests

A refused request returns `{"error":"<code>","message":"<what to do>"}`. Later versions keep the codes and can change the messages. The MCP tools report the message.

| Status | Examples of codes | Next step |
| --- | --- | --- |
| 400 | `invalid_arguments`, `invalid_task`, `invalid_checkpoint`, `invalid_list_range` | Correct the request. |
| 401 | `unauthorized` | Read the token of this instance again. |
| 403 | `management_token_required`, `workspace_not_shared` | Send the management token, or use a working directory inside the registered folder. |
| 404 | `project_not_found`, `task_not_found`, `unknown_route` | List the records again. An unknown route means that this instance does not offer the operation. |
| 409 | `task_changed`, `task_owned_by_another_device`, `task_id_in_use` | Read the current state before you send another request. A new assignment needs a new task key. |
| 429, 503 | `activity_busy`, `conflicts_not_ready` | Repeat the same request shortly. |
| 500 | `task_store_unavailable`, `project_library_unavailable` | Retry shortly, then check the Syncworking window. |

The codes `project_operation_rejected`, `task_question_rejected` and `handoff_rejected` cover several reasons. Their `message` gives the one that applies.

### Operations this instance supports

Read these flags before you offer an operation. A missing flag means that the instance does not support it.

| `GET /projects` | `GET /workspace` | Operations |
| --- | --- | --- |
| `can_manage_projects` | | Create and join projects, invite devices and control sync. A headless agent does not offer these. |
| `can_open_peer_desktop` | `folder_peer_desktop` | `open_peer_desktop`, on Windows |
| `can_pair_peer_ssh` | `folder_peer_ssh` | `request_peer_ssh` and `get_peer_git_status`, on Windows |
| `can_send_peer_secret` | `folder_peer_secret` | `send_peer_secret`, on Windows |
| | `folder_peer_run` | `check_resources`, `run_on_peer`, `get_peer_run` and `stop_peer_run`, on Windows |
| | `folder_inbox` | `wait_for_work` and `GET /inbox` |
| | `folder_conflicts` | `file_conflicts` in task results and `compare_workspace_conflict` |

`GET /projects` returns true flags only for the management token. `GET /workspace` describes the instance for either token, and its operations on another PC need the management token as well.

## Project management and inspection

Start the MCP server with `mcp -manage` to access this computer’s project library from any directory, including before the first project exists. The desktop instance supplies the setup and inspection tools below. A supervised Linux guest supports inspection, task questions and completion of its own verified work. To use the folder-scoped task and worker tools in the same client, keep the existing `mcp` connection alongside it. [Client configuration](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer)

HTTP paths in these tables are relative to `/api/v1`. Use the local ID returned by `list_projects`, `create_project` or `join_project` as the MCP `project_id` or the HTTP `{id}`. For HTTP reads, pass filters in the query string. For writes and comparisons, send the listed arguments as a JSON object.

### Create a project and connect devices

| MCP tool | HTTP request | Arguments and result |
| --- | --- | --- |
| `list_projects` | `GET /projects` | Returns project spaces, registered projects and their local folders. |
| `create_project_space` | `POST /spaces` | Send `name`. Returns the space’s `id` and `name`. |
| `create_project` | `POST /projects` | Send `name`, optional `space_id` (defaults to `default`), and 1–12 folders across `folder_paths` (existing absolute directories) and `folder_names` (new managed folders). Returns the project details with sync running. |
| `start_sync` / `stop_sync` | `POST /projects/{id}/sync/start` or `/sync/stop` | Empty body or `{}`. Start returns project details. If they contain `sync.starting`, read `get_project` again shortly. Stop keeps the registration and files. |
| `create_invite_code` | `POST /projects/{id}/invitations/code` | On the running Manager, send a local IPv4 `host` reachable by the guest. Use `get_project` → `sync.lan[].ip`. Returns `code` and its Unix expiry time. |
| `join_project` | `POST /join` | On the joining computer, send `code` and optional local `space_id`. Returns the local `id` to poll with `get_project` while approval is pending. A project that this computer already has from the same Manager reconnects with its existing folders, and what either side has edited or deleted meanwhile reaches the other one, so ask the user first. If it follows another Manager or manages the project itself, the request is refused, and its user accepts the invitation in the app. [Continue when the Manager leaves](sharing.md#continue-when-the-manager-leaves) |
| `list_nearby_devices` | `GET /nearby` | Returns discovered PCs with `id` and `can_invite`, and the open `invitations` this PC has received. `name_conflict` marks a device that uses the name of another known device. |
| `invite_device` | `POST /projects/{id}/invitations/direct` | On the running Manager, send the nearby PC’s discovery ID as `peer_id`. `get_project` then shows `sent_invitation`. Its `outcome` becomes `declined` or `expired` if the PC does not join. It is `unanswered` if a PC asked to join, also with a connection code, and nobody here answered in time. |
| `respond_to_invitation` | `POST /invitations/respond` | On the recipient, send `invitation_id` and `decision` (`accept` or `decline`). For a project that this computer already has, the same applies as for `join_project`. After acceptance, look up the returned project `id` to get its two-digit `approval_code`. |
| `decide_join_request` | `POST /projects/{id}/admission` | On the Manager, send the pending request’s Syncthing `device_id` and `decision` (`approve` or `decline`). For direct approval, also send the two-digit `approval_code` from the recipient. Approval grants that device editing access. |
| `open_peer_desktop` | `POST /projects/{id}/desktop/open` | Available when `list_projects.can_open_peer_desktop` is true. Send the `device_id` of a peer with `directLan: true` in `get_project.sync.peers`. For a spare PC, add `ready_folder_id` and any `min_resources` to check its current offer first. Returns the local Moonlight viewer name, process ID (`pid`) and `reused`. Check the viewer with the agent's screen tool for pairing errors or the live desktop. Further clicks, typing and screenshots use that same window. [Desktop sharing setup](agent-handoffs.md#work-in-another-pcs-desktop) |
| `check_peer_ssh` | `POST /projects/{id}/ssh/check` | Send the `device_id` of a direct LAN peer. `status` describes the SSH banner at the returned address and port. `login` separately reports pairing, approval, host-key mismatch, login denial or successful authentication. Only `authenticated` includes native `ssh_argv` and approved remote project folder paths. [SSH setup](https://github.com/dbwodlf3/Syncworking/blob/main/docs/installation.md#connect-to-a-peer-over-ssh) |
| `request_peer_ssh` | `POST /projects/{id}/ssh/request` | Request pairing with a direct Windows peer by `device_id`, for the first time or after its login was revoked or rejected. `status` is `requested` while a person has to approve it in the app on the other PC. If a usable approval exists, it is the `login` state that `check_peer_ssh` returns. Retrying an open request changes nothing. |
| `get_peer_git_status` | `POST /projects/{id}/ssh/git-status` | Send a `device_id` and `folder_id`. Returns the native SSH Git check's `exit_code`, `output` and optional `truncated` flag. A missing checkout returns 128. |
| `send_peer_secret` | `POST /projects/{id}/secrets/send` | Send a direct Windows peer's `device_id`, a `folder_id` and the `name` of an environment variable of the running Syncworking. Never send its value. A person at each PC confirms the transfer in a dialog that closes after 90 seconds, so wait up to four minutes for the answer. Returns `status: stored`, or HTTP 409 with the reason. [Results of a transfer](peer-secrets.md) |

For example, call `create_project_space` with `{"name":"Studio"}`, then `create_project` with `{"name":"Scene","space_id":"<returned space id>","folder_names":["Assets","Notes"]}`. The result includes both absolute folder paths. To connect a second computer by code, create the invitation on the Manager, call `join_project` on the second computer, compare its `waiting_device_id` with the Manager’s `pending_request.device_id`, and approve that device. Keep invitation and approval codes between the intended participants. Project commands use the bundled Syncthing or the one on the desktop process’s `PATH`. [Invitation workflow](https://github.com/dbwodlf3/Syncworking/blob/main/docs/sharing.md)

### Inspect a project and its file changes

New activity records carry the reporting Syncthing device's signature over the project, batch and contents. `author_verified` is true for verified records. Older unsigned history remains readable with `author_verified: false`. The latest-files view prefers a verified record for each device and file. Individual file history includes all accepted records. Both cover the folders that the project shares now.

Large histories use a private local index. HTTP 202 with `status: indexing` and `retry_after_ms` means the first index is still being built. Repeat the same request after that interval. Indexed results include the page and total. `refreshing: true` means another batch of synchronized records is being incorporated. A concurrent request on the same project receives HTTP 429 with `Retry-After`.

| MCP tool | HTTP request | Result |
| --- | --- | --- |
| `get_project` | `GET /projects/{id}` | Local project name, space, `role` (`host` on every Manager, including a PC that took over), `folders[].id/name/path`, sync status, peers, pending admission and direct invitation state. While `sync.starting` is set, the engine has not described the project yet, and the other values in `sync` except `deviceId` do not count. `waiting_device_id` is set while this PC’s own request to join is open. When a project reconnects, `join_error` says what holds the request up or why it ended. `join_deletions` counts items deleted on this PC that connecting would also delete on the others. A person has to accept that in the app first. If the previous Manager connects before that, the request ends and these items are deleted on the others too. `compute_profile_problems` lists the [program profiles](agent-handoffs.md#run-an-installed-program-on-another-pc) that this PC rejected, by folder ID. Stopped projects retain their folder information. |
| `list_project_tasks` | `GET /projects/{id}/tasks` | Task titles, assignees, scope, status, notes and revisions across the project. Optional `status` is `working` or `completed`. [Pages of a list](#folder-tools) |
| `complete_local_task` | `POST /projects/{id}/tasks/complete` | Management connection. After verifying completion on the originating PC, send the public `task_id`, observed `revision` and result `note`. Works with earlier reports and lost private keys. |
| `list_project_handoffs` | `GET /projects/{id}/handoffs` | Compute requests, assigned workers, progress and outcomes across folders. [Pages of a list](#folder-tools) |
| `get_project_cluster` | `POST /projects/{id}/cluster` | Project-wide [agent cluster](#agent-cluster) with the same folders as the desktop. Accepts `limit` and `offset`. Requires the management credential. |
| `list_project_activity` | `GET /projects/{id}/activity` | Latest recorded addition or modification per device and file, newest first. Each row includes `device_id`, `folder_id`, relative `path`, time and available version hashes. |
| `get_file_history` | `GET /projects/{id}/activity/history` | Pass `device_id`, `folder_id` and `path` from an activity row to read that device’s individual edits. |
| `get_file_version` | `GET /projects/{id}/activity/version` | Pass a recorded `hash`. Returns `mode` and text when available. |
| `compare_file_versions` | `POST /projects/{id}/activity/compare` | Pass `before` and `after` hashes from history to read the saved line changes. |
| `list_project_conflicts` | `GET /projects/{id}/conflicts` | Original paths and their known conflict copies. |
| `compare_conflict_files` | `POST /projects/{id}/conflicts/compare` | Send an `original` and a `copy` from the same listed conflict to read line changes. |

Activity and file history accept `days` (7 by default, 30, or 0 for all time), `offset` (default 0) and `limit` (default 100, maximum 500). Responses include `changes`, `offset` and `total`. For a baseline with only an `after` hash, use `get_file_version`. For an edit with both hashes, use `compare_file_versions`. These hashes identify versions within Syncworking and differ from a SHA-256 of the file. A `pending` result means the recorded text has yet to arrive on this device. Older reports can contain just paths and times. [How Syncworking records file activity](https://github.com/dbwodlf3/Syncworking/blob/main/docs/file-activity-and-conflicts.md)

## Folder-scoped MCP and HTTP

Codex and Claude Code can use the installed executable's `mcp` subcommand. Each connection binds to one registered shared folder on the local machine. Starting in a subdirectory binds the same share. Syncworking checks the binding again on every tool call. Task listings in MCP include reports assigned to that folder. Earlier project-wide reports without a folder ID remain in the desktop project's list. [MCP setup](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer) · [Compute handoffs](agent-handoffs.md)

### Folder tools

Arguments in brackets are optional. Sizes are UTF-8 bytes. Every `agent` and `title` takes up to 100 characters. Each private `…_key` is a random UUID, with or without hyphens. Reuse it to retry the same call.

A list of tasks, task questions or handoffs returns 30 entries, first the open ones and then the newest. `limit` takes 1 to 500 and `offset` skips entries. The answer includes the `offset` and the `total` of matching entries.

| Tool | Arguments | Defaults, limits and results |
| --- | --- | --- |
| `list_tasks` | [`status`, `limit`, `offset`] | `status` is `working` or `completed`. |
| `get_cluster` | [`limit`, `offset`] | [Agent cluster](#agent-cluster) for the bound folder. Includes all recent offers and a page of work with local actions first. |
| `start_task` | `task_key`, `agent`, `title`, [`paths`, `profile`, `solo`] | `paths` defaults to the whole working directory and takes up to 1,024 bytes. Returns `overlaps`, known file conflicts and this task's `delegation` policy. Set `solo=true` for work that must stay with the lead. Call it again with the same key to resume open work or to change its title and paths. |
| `orchestrate_work` | `task_key`, [`mode`, `preview`, `units`] | [Plan and delegate](#managed-session-tools) up to eight parts. Mode defaults to `auto`. A preview makes no model call. |
| `manage_sessions` | `task_key`, [`action`, `ref`, `note`, `reply_revision`] | Inspect or stop the lead's session branches, or answer a direct worker. |
| `update_task`, `complete_task` | `task_key`, `note`, [`revision`, `checkpoint`] | The note takes up to 2,048 bytes. A `checkpoint` has up to 32 `changed_paths` with 1,024 bytes in total and a `next_step` of up to 1,024 bytes. |
| `check_work_scope` | `paths`, [`task_id`, `conflict_offset`] | Returns overlapping work and up to 20 conflict pairs from the offset. |
| `check_sync` | [`paths`] | Up to 20 files. Tells whether a change has reached the other PCs and who saved it. Omit paths at the registered root for [local scan statistics](#local-scan-statistics). [Sync state](#sync-state) |
| `compare_workspace_conflict` | `original`, `copy` | Compares one listed pair. [File conflicts](#file-conflicts) |
| `ask_task` | `task_id`, [`question`, `kind`, `request_id`] | `kind` is `status`, `agent`, `interactive` or `completion`. The question takes up to 2,048 bytes. Omit it for `status` and `completion`. [Task questions](#ask-the-pc-that-registered-a-task) |
| `list_task_questions` | [`task_id`, `inbox`, `asked_here`, `limit`, `offset`] | `inbox=true` lists unanswered questions to this PC. `asked_here=true` lists the questions from this PC with their answers. |
| `answer_task_question` | `question_id`, `answer`, [`outcome`, `task_revision`] | The answer takes up to 2,048 bytes. The optional arguments belong to completion checks. |
| `wait_for_work` | [`worker_id`, `cursor`, `timeout_seconds`] | Set `worker_id` for incoming handoffs to one local worker only. Omit it for all notices, including task questions. Waits up to 45 seconds by default and 60 at most. Zero reads immediately. Keep a separate cursor per inbox to receive only changes. |
| `list_workers` | [`ready_remote_only`, `no_remote_ai`, `min_resources`] | `min_resources` takes `cpu_idle_percent` (0 to 100) and `available_memory_mib`. |
| `advertise_worker` | `worker_key`, `agent`, `capabilities`, `available`, [`profile`, `tags`] | Capabilities take up to 1,024 bytes. Up to 16 tags of 40 lowercase letters, digits, dots, underscores or hyphens. The offer expires after six minutes. The MCP server renews it while its client is connected and then withdraws it. Over HTTP, repeat the call to renew it. |
| `request_handoff` | `request_key`, `agent`, `title`, `instructions`, `requirements`, `input_paths`, [`profile`, `output_paths`, `service`, `worker_id`, `if_ready`, `min_resources`, `required_tags`, `expected_png`] | Instructions take up to 4,096 bytes and requirements up to 1,024. Up to 16 inputs. An interactive handoff names 1 to 16 `output_paths`. Omit them with a `service`. |
| `list_handoffs` | [`worker_id`, `local_only`, `limit`, `offset`] | `local_only=true` lists requests that this PC sent or received. [State of a request](#state-of-a-request) |
| `get_handoff` | `id`, [`verify`] | `verify` is `inputs` or `outputs` and compares the local files with their published hashes. |
| `report_handoff` | `id`, `worker_key`, `revision`, `status`, `note` | `status` is `working`, `issue`, `declined` or `completed`. The note takes up to 2,048 bytes. |
| `reply_handoff` | `request_key`, `revision`, `note` | Uses the `reply_revision` of the request. The note takes up to 2,048 bytes. |
| `cancel_handoff` | `request_key` | Withdraws your own open request. A running program ends when the cancellation reaches its PC. Use `stop_app_session` for an app session. |
| `open_app_session` | `session_key`, `service`, `agent`, `title`, `input_paths`, [`worker_id`, `if_ready`, `min_resources`, `required_tags`] | [App session protocol and examples](agent-handoffs.md#keep-an-app-session-open) |
| `run_app_script` | `session_key`, `after`, `script` | Up to 32 commands and 4,096 bytes. |
| `get_app_session` | `id`, [`sequence`, `verify`] | Reads the current step without a `sequence`. |
| `stop_app_session` | `session_key` | An idle session closes after 15 minutes. |
| `list_peer_desktops` | | Names and device IDs of the PCs on a direct LAN connection. |
| `check_peer_ssh`, `request_peer_ssh`, `get_peer_git_status` | `device_id` | The same results as the [project tools](#create-a-project-and-connect-devices), limited to this folder. |
| `open_peer_desktop` | `device_id`, [`if_ready`, `min_resources`] | Opens the paired Moonlight window. |
| `send_peer_secret` | `device_id`, `name` | Sends an environment variable after a person at each PC confirms it. |
| `check_resources`, `run_on_peer`, `get_peer_run`, `stop_peer_run` | | [Run commands on another PC](#run-commands-on-another-pc) |

The connection that Syncworking sets up itself has `-folder-id` in its command and offers the last five rows if [this PC supports them](#operations-this-instance-supports). It reads the management token for them.

### Agent cluster

`get_cluster` reads only the bound folder. With the management connection, `get_project_cluster` takes a local `project_id` and includes every folder in that project. Both are read-only. Each returns `checked_at`, `connections_known`, `counts`, `workers`, `work`, `offset` and `total`. Pagination applies to work. The counts cover the entire selection and distinguish interactive agents from automatic services. A stopped project can still show saved reports.

- `work` includes open tasks, open handoffs and recent failed or undelivered requests that need attention on this PC. A task shows its latest note and checkpoint's next step. A handoff identifies both ends, its state and revisions. `action` identifies a local follow-up, such as reviewing an incoming request or answering a question. Check the full record and ownership before acting. Finished history stays in the task and handoff lists.
- `workers` includes interactive offers and services. Read `readiness` for each folder and worker. Only `ready` indicates a connected remote candidate. `local`, `busy`, `stale`, `disconnected`, `unknown` and `unavailable` describe the other cases. Expired or withdrawn offers fall off the board after a day. CPU and memory samples belong to the PC and can appear on several rows. Never sum them. Use `list_workers` for file contracts and resource minimums. Recheck at dispatch with `if_ready=true`.
- `short_of` warns when a recent measurement shows little CPU or memory for a heavy job. Receiving a request can still be appropriate for a lightweight task. Missing measurements give no assurance of spare capacity. For native commands, check `check_resources` for current measurements and permissions.
- The optional public `profile` is an object such as `{"tool":"Codex","account_alias":"build-2"}`. Use 1–32 letters, digits, spaces, dots, underscores or hyphens per label, starting with a letter or digit. Keep login names, emails and secrets private. A handoff saves the requester's `profile` and the selected offer's `worker_profile`. A profile conveys no authority. [Multiple accounts and dedicated inboxes](agent-handoffs.md#coordinate-multiple-accounts)

### Managed session tools

Automatic delegation and accounts are enabled per folder by the person at the PC. The folder MCP cannot grant itself these permissions. See [setup and limits](agent-handoffs.md#let-the-lead-start-sessions). Use the original private `task_key` from a named open assignment in this folder. Unshared worktree tasks cannot delegate shared inputs. Ordinary task reports and interactive handoffs work without enabling the session feature.

1. Call `start_task` and inspect `delegation.auto`, `max_sessions` and `helpers`. A user's solo request takes precedence. Pass `solo=true` at registration or use `orchestrate_work` with `mode="solo"` to stop existing managed branches and prevent new ones on this task. This choice stays with the task. An ordinary simple request needs no orchestration call.
2. When it helps, decompose the work yourself. Read `get_cluster` for `session_policies`, `counts.ready_accounts` and workers offering `agent.session`. Each `seat` describes its status, slots, running sessions, local daily limit and remaining calls. Its optional `provider` and `gpu` describe measured headroom. Public aliases identify the people and tools involved. A worker ID is the routing target.
3. Call `orchestrate_work` with `preview=true` to inspect the proposed allocation or omit it to dispatch. Each part has a stable `ref` (1–40 lowercase letters, digits, dots, hyphens or underscores, beginning with a letter or digit), `title`, `instructions`, `independent` flag and `effort` of `small`, `standard` or `heavy`. Inputs are relative to the working directory. `output_name` defaults to `result.md`. Optional selectors are `worker_id`, `required_tags`, `min_resources` and `min_vram_mib`. A part with `allow_helper=true` may reserve one extra session for a specialist. Two independent non-small parts qualify for automatic distribution. With a local shortage one can qualify. A user may explicitly request `parallel` mode for fewer parts.

```json
{
  "task_key": "<original private task key>",
  "mode": "auto",
  "preview": true,
  "units": [
    {
      "ref":"keyboard", "title":"Review focus order", "independent":true, "effort":"standard",
      "instructions":"Give a focused patch for the keyboard handler.",
      "input_paths":["ui/menu.js"], "output_name":"focus.patch", "required_tags":["ui"]
    },
    {
      "ref":"docs", "title":"Update shortcut guide", "independent":true, "effort":"standard",
      "instructions":"Return the complete revised shortcut guide.",
      "input_paths":["docs/keys.md"], "output_name":"keys.md", "allow_helper":true
    }
  ]
}
```

The response has a `reason` and one `parts` entry per unit in input order. The lead handles `local` parts. A `proposed` placement is a preview. A `dispatched` part gives the public job `id`, assigned account, PC and expected output. Retrying the same task, ref and specification returns `existing`. Changing the work needs a new ref. Even cancelled or failed jobs count toward the task limit.

4. Use `manage_sessions` with the task key for the latest tree or `wait_for_work` without a worker filter for new notices. The `sessions` section of `get_cluster` links each session's `root_id` and `parent_id` to its task or immediate parent. A question can be answered with `action="reply"`, the direct part's `ref`, a `note` and current `reply_revision`. `action="cancel"` stops a direct branch by ref. `action="cancel_all"` stops all active direct branches. A child watching its parent also stops. A successful local cancellation does not undo calls already made.
5. Use `get_handoff` with `verify="outputs"` for each completed result, check `verification.all_ready`, and review, integrate and test the output. The lead remains responsible for `complete_task`. If capacity changes or a session fails, review the result before retrying or finishing locally.

### State of a request

The `state` of a row in `list_handoffs` is `requested`, `waiting` for its input files, `working`, `issue`, `completed`, `declined`, `failed`, `timed-out`, `interrupted`, `cancelled` or `closed`. Syncworking's own services and registered programs add a `code` with the exact reason, such as `failed.exit`, and its details in `params`. The part of the code before the dot is the state. `get_handoff` has the same `code` and `params` in its `report`, and `get_app_session` has the `code` of the session.

The older `status` knows only `requested`, `working`, `issue`, `completed` and `declined`. A `waiting` request has the status `issue` there, and one that failed, timed out, was interrupted, cancelled or closed is `declined`.

`inputs_changed: true` in a request that this PC sent means that the worker waits for a version of the input files that this PC no longer has. Cancel the request and send a new one.

### Sync state

`check_sync` tells whether a change has arrived. `state`, `problem` and `remaining` describe the folder on this PC, and `state` is `stopped` while the project does not sync. `other_pcs` lists the approved PCs, whether each is `connected` and how many items it has yet to receive, as of its last contact with this PC. Every file in `paths` has one of these states:

| State | Meaning |
| --- | --- |
| `shared` | This PC has the latest version. `on` names the other connected PCs that have it too. |
| `arriving` | Another PC saved a newer version, which this PC has yet to receive. |
| `unread` | Sync has yet to read the last change on this PC, which usually takes some seconds. |
| `deleted` | The latest change deleted the file. |
| `not_shared` | The file stays on this PC. `reason` names the rule. |
| `directory` | Name the files in it instead. |
| `unknown` | This PC does not have the file, and none is on its way. |

`saved_by` and `saved_at` name the PC that saved the latest version and the time.

### Local scan statistics

Call `check_sync` with `{}` from the registered root. Once a local conflict scan has reported, `scan_stats` is available even when the sync state is `stopped`. A request with paths or from a subdirectory omits these statistics. An absent snapshot means there is no measurement to compare.

| Field | What it measures |
| --- | --- |
| `full_scans` | Inventory passes for this registration during this app session, including partial passes |
| `latest`, `previous` | The last two inventory samples with `finished_at` in UTC, `elapsed_ms`, `status`, `rules`, `directories`, `entries`, `skipped_directories` and `skipped_by_rules`. The last field counts how many of the skipped directories came from `.stignore` after built-in privacy checks. |
| `largest_trees` | Up to five top-level directories ranked by total entries read in their subtrees during the latest pass. Each can show its `busiest_directory` and the number of immediate entries there in `busiest_entries`. |
| `targeted_directories`, `targeted_entries` | Cumulative directories and entries read by targeted refreshes between full passes, separate from the inventory totals |

Each name returned by a directory listing counts once, including the entry for a skipped directory. The children of skipped directories are never counted. `rules` reports whether this PC's `.stignore` was `loaded`, `missing` or `unreadable`. A loaded file can still contain [rules that require conservative scanning](file-activity-and-conflicts.md#compare-conflicting-files).

The monitor keeps bounded statistics in memory on this PC. It records no file contents, individual filenames or absolute paths in these measurements. Reading them requests no new scan. They describe Syncworking's conflict checks. Syncthing has independent file watches, index scans and network transfers. Use the [folder tuning steps](projects.md#tuning-slow-scans) to interpret the results.

### Folder routes

For an HTTP integration with the same scope, resolve the working directory's symbolic links locally and call `GET /workspace?workspace=<URL-encoded-absolute-working-directory>`. Use the returned `project_id` and `folder_id` in `/projects/{id}/folders/{folder}` and supply the resolved `workspace` on **every** subsequent request. The MCP server does this automatically. Paths outside registered shares return 403. Overlapping registrations return 409. Send the private keys of tools without hyphens.

| Route below the folder | Body or response |
| --- | --- |
| `GET /inbox` | Returns this PC's notices for the bound folder: questions that need an answer, open handoffs, and results and answers of the last three days. The `role` of a handoff tells whether this PC is its `worker` or `requester`. A handoff also has its `state`. `manual_handoff` indicates a handoff for a local interactive worker. Use the notice ID to read its full record. With `resources=true`, `resource_hint` tells when this PC is short of CPU or memory and another one may help. |
| `GET /tasks` | Lists this folder's tasks. Takes the same `status`, `limit` and `offset` as `list_tasks`. |
| `GET /tasks/{task}` | Returns one report by public task ID in the bound folder, as its own PC wrote it. Only the lists show that the Manager closed a task. |
| `PUT /tasks` | Send `agent`, `title` and an array of relative `paths`. Put a freshly generated private UUID (32 lowercase hex characters) in the `X-Syncworking-Task-Key` header. Returns a public ID and revision. |
| `POST /tasks/check_work_scope` | Send planned `paths` and optionally your public `task_id`. Returns overlapping assignments, handoff outputs and known conflict pairs on this PC. |
| `POST /conflicts/compare_workspace_conflict` | Pass a listed pair's `original` and `copy` to read their differences within the current working directory. |
| `POST /sync/check_sync` | Send up to 20 relative `paths`, or `{}` for the folder alone. |
| `POST /cluster/get_cluster` | Send `{}` for the first page or supply `limit` and `offset`. Returns the [agent cluster](#agent-cluster) for this folder. |
| `POST /cluster/orchestrate_work`, `POST /cluster/manage_sessions` | Same request body as the named [managed session tools](#managed-session-tools). Use the private task key on the originating installation. |
| `PATCH /tasks` | Send `revision`, `status`, `note` and an optional `checkpoint` with the same private key header from the originating installation. |
| `POST /task-questions/{tool}` | Send the arguments for `ask_task`, `list_task_questions` or `answer_task_question`. |
| `POST /handoffs/{tool}` | Send the same JSON arguments as the named MCP tool. An empty argument object is `{}`. |
| `POST /desktop/list_peer_desktops` | Lists the names and device IDs of approved project peers on verified direct LAN connections. This route and the ones below need the management token. |
| `POST /desktop/open_peer_desktop` | Send the chosen `device_id`. An explicitly selected PC can be opened independently of worker offers. Use `if_ready=true` or `min_resources` to recheck capacity when selecting a spare PC. The result identifies the local paired Moonlight window. |
| `POST /ssh/check_peer_ssh`, `POST /ssh/request_peer_ssh`, `POST /ssh/get_peer_git_status` | Check the SSH login of a `device_id` from `list_peer_desktops`, request pairing, or run Git status in the bound folder there. The results match the project tools. |
| `POST /secrets/send_peer_secret` | Send `device_id` and `name`. The bound folder replaces `folder_id` of the project route. |
| `POST /run/{tool}` | Send the arguments of a tool that [runs commands on another PC](#run-commands-on-another-pc). |

The `/handoffs/` route serves every worker, handoff and app session tool. A public task, worker or request ID can be shared with teammates. Keep private editing keys on the originating device. [Handoff lifecycle, files and example](agent-handoffs.md)

For proactive discovery, send `{"ready_remote_only":true}` to `list_workers`. Use `min_resources.cpu_idle_percent` or `min_resources.available_memory_mib` when the task has a known minimum. Each result includes its project device ID, the observed resource sample when available and the known pending job count for that PC in the folder. Pass `if_ready=true` and the same minimums when creating the handoff or app session. Keep the key on retries so a lost response can be recovered even after the worker becomes busy.

### Run commands on another PC

These tools run a command on another Windows PC of the project, in its copy of this folder. Over HTTP, `dir` is relative to the `workspace` of the request. [What the person there allows, and which files the command sees](peer-commands.md)

| Tool | Arguments | Defaults, limits and results |
| --- | --- | --- |
| `check_resources` | | Returns `this_pc` and `other_pcs` with their free CPU and memory, whether they allow commands from this PC, `advice` in words, and the `runs` that this folder has started. |
| `run_on_peer` | `command`, [`device`, `shell`, `dir`, `timeout_seconds`, `if_ready`, `min_resources`, `skip_sync`, `wait_seconds`] | `shell` is `powershell` (the default), `cmd` or `bash`. A command can take 1800 seconds by default and 21600 at most. Returns the run after at most `wait_seconds` (45 by default, 50 at most), or as soon as the person at the other PC has to answer. The command goes on. |
| `get_peer_run` | `run_id`, [`wait_seconds`, `offset`] | Returns when the command has ended, after `wait_seconds`, or once when a person has to answer. The MCP tool lets Claude Code wait up to 1500 seconds. While the command runs, the output is its last 2 KiB, afterwards its last 16 KiB. Read earlier output with `offset` and `next_offset`. |
| `stop_peer_run` | `run_id` | Ends the command and everything that it has started. |

A run has the `status` `waiting_for_approval`, `sending_files`, `running` or `receiving_files` while it goes on. It ends as `exited` with an `exit_code`, `timed_out`, `stopped`, `refused` (it did not start, and `message` tells why) or `lost` (the connection broke, and the command may have run). The local API has no route that allows commands of another PC. Syncworking asks the person at that PC in a window. This does not protect a PC from programs that run there with the same Windows account, because they can change the files of Syncworking.

## Project-wide HTTP requests

Paths below are relative to the API base URL. Call `GET /projects` and match your checkout to the project whose `folders[].path` contains your working directory. If more than one project matches, use the intended project and space. Use the returned local `id` for subsequent requests on this computer. Approved peers can have different local IDs for the same shared project.

| Request | Response |
| --- | --- |
| `GET /projects` | `projects` lists each project's `id`, `name`, `space_id` and `folders`. Each folder has an `id`, a `name` and a local `path`. `project_spaces` lists each space's `id` and `name`. The answer also has the [flags](#operations-this-instance-supports) of this instance. |
| `GET /projects/{id}/tasks` | Returns `project_id`, `tasks`, `offset` and `total`. Filter with `?status=working` or `?status=completed`, and read older entries with `limit` and `offset`. |
| `PUT /projects/{id}/tasks/{task}` | Starts a task. Send `agent`, `title` and `scope`. The same ID with another start body returns 409. Include `folder_id` for visibility in that folder's MCP list. A single registered folder is selected automatically. |
| `PATCH /projects/{id}/tasks/{task}` | Updates or completes a task. Send the last `revision`, `status` and a `note`. |
| `GET /projects/{id}/conflicts` | `project_id` and a `conflicts` array. Each entry has an `original` local path and a `copies` array of local paths, and `original_missing` if there is no file at the original path. |
| `POST /projects/{id}/conflicts/compare` | Send a JSON object with `original` and `copy`, using the paths exactly as returned for the same conflict. The response contains `mode` and `hunks`. |

## Task reporting

The folder MCP accepts a standard hyphenated UUID or the hook's private key in `task_key`. Omitting `paths` in `start_task` selects the bound working directory. Omitting `revision` in an MCP update or completion reads the current revision before writing. An explicit stale revision still returns a conflict. Task reads include `needs_confirmation: true` for an open assignment awaiting a final report, lacking sufficient evidence, or last confirmed at least 24 hours ago. The stored status stays `working` until its owner confirms completion. [Local reporting hooks and desktop recovery](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer)

Use one random UUID per assignment, formatted as 32 lowercase hex characters without hyphens. Identify the contributor and tool in `agent`, for example `Editor / Codex`. Put the assignment in `title` and the shared folder and intended relative paths in `scope`. Both labels support 100 characters each. The scope allows 1,024 UTF-8 bytes and the progress note allows 2,048. Task contents are visible to the project's approved devices.

Creation returns HTTP 201 with `status: "working"` and `revision: 1`. Retry a lost response with the same ID and start body to receive the existing record. For updates, send `working` or `completed` and a nonempty note. Save the revision from each response. A retry with the revision it was first sent with returns the current record. The same note with the current revision is a new report. Each task includes its latest note, contributor/tool label, originating device, and UTC creation and update times. Completed tasks remain on the later pages of the list.

The originating installation updates the task. A stale revision, an attempt to change a completed task, or an edit from another device returns HTTP 409. Reread the list before acting on a conflict. When handing work to another device, complete the first task with a handoff and reference its ID in the new assignment. Each computer sees the last reports it has received while disconnected. Reports converge when both peers resume syncing.

Define `Invoke-Syncworking` as in the [PowerShell example](#windows-powershell-example) and use the project ID matching the working folder. The three writes happen at the corresponding points in the assignment.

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
| `ask_task` | `{"task_id":"<task ID>","question":"Which tests passed?"}` | A question ID and creation time. An identical retry from the same PC returns the same question and any answer. Supply a fresh 32-character lowercase hex `request_id` to ask again. A question with `kind="status"` needs none once the task has changed. |
| `list_task_questions` | `{"inbox":true}` on the originating PC | Unanswered questions addressed to this installation. |
| `answer_task_question` | `{"question_id":"<question ID>","answer":"The export tests passed."}` | The recorded answer and its timestamp. Retrying the same answer is safe. |
| `list_task_questions` | `{"task_id":"<task ID>"}` on the asking PC | Questions for that task. The `answer` field appears when the reply syncs back. |

Question and answer text each allow 2,048 UTF-8 bytes. Messages are shared with approved project devices. An offline PC receives pending messages after sync resumes. Ordinary questions and answers preserve the task's revision and status.

Syncworking automatically asks for a completion check two minutes after a reporting turn ends with an open task, or after 30 minutes without a progress report for other open tasks. Any agent can request the same check immediately using `ask_task` with `{"task_id":"<task ID>","kind":"completion"}`. An interactive agent on the originating PC can answer it. For unattended answers, turn on **Allow AI reviews in the background** in the settings of the desktop app on that PC. For a headless agent, set `SYNCWORKING_ALLOW_MODEL_REVIEW=1` before launch. The PC then uses its signed-in Codex or Claude Code and prefers the agent family named in the task. It compares the report with available evidence, including up to 64 KiB of named text files whose contents still match its local synced activity snapshots. A legacy report with no unique folder uses its recorded report and checkpoint.

A completion question carries `task_revision`. An agent on the originating PC may answer with `{"question_id":"<question ID>","task_revision":3,"outcome":"completed","answer":"Verified the export and its acceptance tests."}`. Use `working` or `unknown` for ongoing or unverified work. A confirmed result records the answer and closes the observed revision in one write. Pending checks survive restarts and sync interruptions. A newer progress report supersedes an older check. An answer of `working` counts until the next reporting turn ends, for a day at most. An agent that answered `unknown` is asked again after its next turn or report. An automatic review without enough evidence answers `unknown` with the code `completion_unverified`.

In the app, the Manager can close an unconfirmed task of another PC. The task is then listed as completed with the `outcome` `closed` and the code `completion_closed` in its `completion_review`. A new report from its PC opens it again. A placeholder that the task hook registered and that never received a report disappears 30 minutes after its turn ended, or after a day.

For folder tasks, the originating PC's receiver answers `kind="status"` from the recorded status, time, revision and latest note. Besides the English `text`, the answer has a `code` (`last_report`, `report_awaited` or `report_unconfirmed`) and the `status`, `updated_at` and `note` it is based on in `report`, so that a client can show it in its own words. The standard question itself has the code `last_report`. If AI reviews are allowed, the receiver can answer an ordinary question with a locally installed agent, which sees the question and the public task record, including its checkpoint. A question with insufficient evidence stays in the inbox for an interactive answer or a new task revision. Use `kind="interactive"` to address the interactive agent directly. Replies include their source when automatic and the task revision used. Filter by `asked_here=true` for questions originating on this PC.

`start_task` returns known overlaps with other active assignments and expected handoff outputs. The `changed_paths` of an open task count as its paths too. To check again, call `check_work_scope` or POST `{"paths":["docs/guide.md"],"task_id":"<own public ID>"}` to the folder's `/tasks/check_work_scope` route. Parent directories cover their descendants. In a linked Git worktree below a directory that is never shared, such as `.claude/worktrees`, paths stand for the same files of the main checkout. The task then has `in_unshared_worktree: true`, because the other PCs receive its result only after the merge. The result reflects the latest synced records, so disconnected peers can still begin overlapping work. Folder task updates accept an optional `checkpoint` with `changed_paths` relative to the caller's working directory and a `next_step`. Returned checkpoint paths are relative to the registered folder root.

For older tasks without a folder ID, use the management connection's `ask_project_task`, `list_project_task_questions` and `answer_project_task_question`. Include `project_id` with the same arguments. Their HTTP routes are `POST /projects/{id}/task-questions/{tool}` with the corresponding folder tool name. These task-reporting operations are also available on a supervised Linux guest.

## File conflicts

With `folder_conflicts=true`, registering a folder task or rechecking its scope returns a `file_conflicts` object. It matches planned paths against both originals and their Syncthing conflict copies. Its `status` is `pending` before the first scan of this registration, `partial` if a scan was interrupted or could not read the whole folder, and `ready` after a complete scan. New changes appear after the next local scan.

The result includes the total number of known matching pairs and up to 20 pairs per page. To read more, call `check_work_scope` with the same `paths` and set `conflict_offset` to the returned `next_offset`. Both paths in each pair are relative to the session's working directory. `original_missing` marks a pair without a file at the original path, for example because its deletion won over an edit. Nothing can be compared then, and the copy can hold the only version. Pass the pair unchanged to `compare_workspace_conflict`, including when working in a subdirectory. For example, a session opened in `docs` can receive `{"original":"guide.md","copy":"guide.sync-conflict-20261204-101000-AAAAAAA.md"}`.

The comparison uses the same text and size limits as **Compare** in the app.

| Mode | Meaning |
| --- | --- |
| `diff` | `hunks` contains groups of changed lines and their surrounding context. |
| `same` | The files have the same displayed text. |
| `binary` | At least one file cannot be read as text. |
| `large` | The files exceed the size or line limit for a comparison. |

Each line in a diff hunk has `text`, `kind` (`context`, `original`, or `copy`), `original_line`, and `copy_line`. Line numbers start at 1. A zero means that line is absent from that version.

`original_saved_at` and `copy_saved_at` tell when each version was saved. `replaced_by` is the PC whose version took the original path, and the copy holds what another PC had saved. To settle the pair, merge what is needed into the original and delete the copy. Sync passes both changes on.

A conflict pair that is no longer available returns 404. During the initial folder scan, either conflict request can return 503. Retry after the scan finishes.

## Windows PowerShell example

Read the port and the token, then list the projects on this computer. The function works in the Windows PowerShell 5.1 that comes with Windows. That version would drop the quotes of a JSON argument, garble non-English names and, in a UTF-8 console, put a byte order mark in front of the header. So the body goes through a temporary file, and the console uses UTF-8 without that mark during a request.

```powershell
$stateDir = Join-Path $env:APPDATA 'Syncworking'
$certificate = Join-Path $stateDir 'agent-api-cert.pem'
$port = (Get-Content -LiteralPath (Join-Path $stateDir 'agent-api-port') -Raw).Trim()
$token = (Get-Content -LiteralPath (Join-Path $stateDir 'agent-api-token') -Raw).Trim()
function Invoke-Syncworking($method, $path, $body) {
    $options = @('-q', '--silent', '--show-error', '--fail-with-body', '--noproxy', '*',
        '--proto', '=https', '--cacert', $certificate, '--request', $method, '--header', '@-')
    $file = [IO.Path]::GetTempFileName()
    $consoleInput, $consoleOutput = [Console]::InputEncoding, [Console]::OutputEncoding
    try {
        if ($null -ne $body) {
            [IO.File]::WriteAllText($file, ($body | ConvertTo-Json -Compress -Depth 8))
            $options += @('--json', "@$file")
        }
        [Console]::InputEncoding = [Console]::OutputEncoding = New-Object Text.UTF8Encoding $false
        $response = "Authorization: Bearer $token" | curl.exe @options "https://127.0.0.1:$port/api/v1$path"
        if ($LASTEXITCODE -ne 0) { throw "Syncworking request failed ($LASTEXITCODE). $response" }
        $response | ConvertFrom-Json
    } finally {
        [Console]::InputEncoding = $consoleInput
        [Console]::OutputEncoding = $consoleOutput
        Remove-Item -LiteralPath $file
    }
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
