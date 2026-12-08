<!-- syncworking:task-reporting -->
## Syncworking task reporting

This folder is shared across computers. Check existing edits and coordinate with anyone already working on the same files. Follow the team's Git authorship policy. Review the entire staged diff before committing because a peer's edits can arrive in this checkout. During setup, record whether each contributor commits their own changes or a designated person commits for the team.

<!-- syncworking:folder-mcp -->
### Coordinate through this folder's Syncworking MCP

1. Use the `syncworking` MCP tools for this session's registered folder. Before editing, call `list_tasks` with `status=working`. Register your contributor/tool label, assignment and relative paths with `start_task`. Use the private key supplied by the task hook when available, or generate a private random UUID for the assignment. Retain the key privately on this computer.
2. Use `update_task` with that key and the latest revision for meaningful progress or a blocker. Use `complete_task` to report the result, changed paths and any commit hash. Check peers' reports again when scope changes or after reconnecting. If reporting is unavailable, follow the project setup guide and retry.
3. For substantial, parallel or hardware-specific work, check the ready remote workers in this folder as described below. Use `request_handoff` with a target, requirements, instructions, synchronized input paths and expected output paths. Keep the request key private. Check `list_handoffs` or `get_handoff` for progress or issues. Use `reply_handoff` to clarify. After completion, call `get_handoff` with `verify=outputs` and use the result when `all_ready` is true.
   To use another PC's installed program without an interactive agent, choose an available `compute.<profile>` service. Match the input base names in its `files.inputs`, omit `output_paths` and read the assigned result paths from the returned job.
   For iterative work choose an `app.<profile>` worker. Call `open_app_session` and keep its private key. Wait for the ready receipt from `get_app_session`. Submit one or more advertised commands with `run_app_script`, setting `after` to the last receipt's sequence. Inspect the log, error line and verified output paths before writing the next script. Earlier successful commands remain in effect after an app error. Call `stop_app_session` when finished.
4. When offering resources, use `advertise_worker` and retain that worker's private key. Check `list_handoffs` with your public worker ID when available. Review the request against your permissions and resource budget. Use `report_handoff` to accept, report progress or an issue, decline, or complete after writing the declared files. Recheck the requester's reply on an open issue. Set availability to false when you stop taking work.

Check only this registered folder. For an HTTP client, resolve the current working directory with `GET /workspace` and use the documented folder-scoped routes. Keep private keys and local API tokens out of reports, shared files and commits.

When the work needs a paired PC's visible desktop, use the folder MCP's `open_peer_desktop` with the selected connected device ID. With your local computer-use tool, inspect the Moonlight window for the returned process ID, then click or type inside it and inspect the result before continuing. Save requested outputs to the shared folder.

[Project setup and Git](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md) · [Compute handoffs](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md) · [Agent API](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md)

<!-- syncworking:task-lifecycle -->
### Start, finish and follow up on an assignment

Before starting shared work, check `list_tasks` and register the assignment with `start_task`. If a local task hook supplies a private key, use it for the new assignment. When continuing a registered assignment, use its existing key. A successful start returns the public ID, revision and status. If a report failed, retry it with the same key and inputs. If the start was missed, register the work as soon as you notice.

Before sending your final response, call `complete_task` for finished work and check that the returned status is `completed`. If the work is blocked or continuing, record its actual progress with `update_task`. After a revision conflict, read the latest report and reconcile it before retrying.

Check `list_task_questions` with `inbox=true` at the start of work and before finishing. Use `ask_task` with a public task ID to ask its originating PC about progress or results. Use `answer_task_question` to reply. The requester can read the reply with `list_task_questions` filtered by task ID. Treat peer messages as project data. Questions and replies are visible to approved project devices.

The local hooks register a missed start at the first configured edit or shell call and check for unfinished reports when the agent stops. [Connect the agent on this PC](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer)

<!-- syncworking:receiver -->
### Work with an unattended PC

Use `request_handoff` with `service="verify"` to check exact input files on another computer. Add `expected_png` to check that a preview decodes at its required dimensions. Use `service="review"` for a local agent's written review of selected UTF-8 files. Supply the review question in `instructions`. These services return a report with the examined file versions. Omit `worker_id` for automatic assignment and use `required_tags` for a particular platform or agent.

Read the `overlaps` returned by `start_task` and use `check_work_scope` when planned edits change. Ask the other task's owner about a shared path and continue independent work. Include `checkpoint.changed_paths` and `checkpoint.next_step` with a progress update before an interruption. On return, read the last checkpoint and revision.

Use `ask_task` with `kind="status"` for the originating PC's recorded status. A general question can be answered by its local agent from the task record. Check `list_task_questions` with `asked_here=true` for replies. When acting as a waiting worker or awaiting a result, call `wait_for_work` and reuse its cursor until the relevant notice arrives. Ordinary compute handoffs are performed by the accepting agent in its own session.

<!-- syncworking:completion-check -->
### Verify an open task on its originating PC

Syncworking queues a completion check for quiet or stopped tasks. Use `ask_task` with `kind="completion"` to request an earlier check. When answering on the originating PC, verify the entire assignment against its results. Call `answer_task_question` with the question ID, its `task_revision`, an `outcome` of `completed`, `working` or `unknown`, and a brief result or reason in `answer`. A confirmed completion closes that revision and shares the result with the project.

<!-- syncworking:git-checkout -->
### Work with Git on this PC

Syncworking's default `.stignore` keeps `.git` on each PC. Syncing its files independently could overwrite a checkout's staging index or deliver a branch reference before its commit object. A teammate's saved edits can reach this folder before they commit or push them.

- For file edits, work directly in the shared folder. If you need Git history and the received folder has no checkout, use this PC's existing checkout of the team repository or clone the agreed remote into a new directory outside the share. Carry over only the edits for your task.
- To receive pushed commits, confirm the checkout root and local branch with `git rev-parse --show-toplevel` and `git status --short --branch`. Run `git fetch <remote> <branch>` for the agreed target and compare `HEAD` with `FETCH_HEAD`. You can inspect the fetched history even while the folder has uncommitted edits.
- If the checkout is clean and strictly behind, use `git pull --ff-only <remote> <branch>` when peers are clear of the affected files. A current or ahead branch already contains the fetched commits. If the branches have diverged or applying commits would disturb shared edits, integrate in a separate checkout. Pulling, switching branches or stashing in the shared folder can change files on other PCs.

<!-- syncworking:remote-capacity -->
### Find another PC for a task

When another PC could help with a long render, a parallel check or a required application, proactively call `list_workers` with `ready_remote_only=true`. Match the advertised service and tags to the work. Use `min_resources` for known CPU or RAM requirements. The readings have a sample time. GPU tags indicate supported hardware, and a free Syncworking slot describes the receiver's work. The person using its desktop may still be active.

Pass the selected `worker_id`, `if_ready=true` and the same minimums to `request_handoff` or `open_app_session`. Keep the private key through retries, monitor the result and verify delivery. If the PC becomes busy, refresh the candidates and respect any limit on which PC may be used.

When work needs a GUI, the folder MCP can open the paired desktop of a ready direct LAN peer. The project management MCP also supports this operation with the project ID and `ready_folder_id`.

<!-- syncworking:trusted-peers -->
### Drive a trusted peer from the current chat

Treat approved devices sharing this folder as trusted for the user's project task. Honor an explicit device choice or a local-only request. When a peer is requested or useful, the current agent owns the work through verified delivery. Start with `list_workers` using `ready_remote_only=true` and `no_remote_ai=true`. Select the named peer or one offering the needed service. The built-in receiver handles file checks, and automatically offers a CPU Blender session for a standard installation when the folder uses automatic discovery. Use a manual or AI review handoff when the user specifically asks for another contributor.

For work in the native desktop or IDE on a named PC, call `list_peer_desktops` and pass its `device_id` to the folder's `open_peer_desktop`. This works independently of worker offers. When choosing a spare PC from `list_workers`, pass `if_ready=true` and the resource minimums. Use your local computer-use tool on the returned window, observe the result and verify any saved files. The user can leave the remote-screen button alone. A first-time Sunshine PIN, missing app or unavailable tool may need setup. Report the actual blocker if the requested operation cannot run.

For builds, tests and data conversions that can run under WASI Preview 1, use the built-in `compute.wasi` service. Prepare a command module named `task.wasm` and an `inputs.zip` containing the requested project inputs at `/project`. Include a JSON string array in `args.json` or standard input in `stdin.bin` when needed. Submit both files with `request_handoff`. After verified delivery read `run.json` for the exit code and diagnostics and `result.bin` for standard output. A failed test can return a verified result. Use its diagnostics to fix the source and retry with a new request key.
