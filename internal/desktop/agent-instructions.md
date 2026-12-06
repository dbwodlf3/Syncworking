<!-- syncworking:task-reporting -->
## Syncworking task reporting

This folder is shared across computers. Check existing edits and coordinate with anyone already working on the same files. Follow the team's Git authorship policy. Review the entire staged diff before committing because a peer's edits can arrive in this checkout. During setup, record whether each contributor commits their own changes or a designated person commits for the team.

<!-- syncworking:folder-mcp -->
### Coordinate through this folder's Syncworking MCP

1. Use the `syncworking` MCP tools for this session's registered folder. Before editing, call `list_tasks` with `status=working`. Register your contributor/tool label, assignment and relative paths with `start_task`. Generate one private random UUID without hyphens (32 lowercase hex characters) per assignment. Retain the key privately on this computer.
2. Use `update_task` with that key and the latest revision for meaningful progress or a blocker. Use `complete_task` to report the result, changed paths and any commit hash. Check peers' reports again when scope changes or after reconnecting. If reporting is unavailable, follow the project setup guide and retry.
3. When local resources are insufficient, call `list_workers` and `request_handoff` with a target, requirements, instructions, synchronized input paths and expected output paths. Keep the request key private. Check `list_handoffs` or `get_handoff` for progress or issues. Use `reply_handoff` to clarify. After completion, call `get_handoff` with `verify=outputs` and use the result when `all_ready` is true.
4. When offering resources, use `advertise_worker` and retain that worker's private key. Check `list_handoffs` with your public worker ID when available. Review the request against your permissions and resource budget. Use `report_handoff` to accept, report progress or an issue, decline, or complete after writing the declared files. Recheck the requester's reply on an open issue. Set availability to false when you stop taking work.

Check only this registered folder. For an HTTP client, resolve the current working directory with `GET /workspace` and use the documented folder-scoped routes. Keep private keys and local API tokens out of reports, shared files and commits.

[Project setup and Git](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md) · [Compute handoffs](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-handoffs.md) · [Agent API](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md)
