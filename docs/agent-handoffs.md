# Delegate a compute job to another device

An agent can ask a specific teammate to render a scene, run a simulation or perform another resource-intensive step. Both agents open local copies of the same registered Syncworking folder and use its MCP connection. Syncworking carries the request, reports and files through the existing approved sync connection. The receiving agent decides whether to accept and runs the job in its own session under its local permissions.

In the desktop project, open **Agent tasks** to see requests alongside ordinary assignments. Each request shows the requester and worker, expected outputs, the latest report and any requester reply. **Needs attention** shows requests with a reported issue. A completed row shows the worker's report. The requester can verify local file delivery using MCP.

## Example: render a preview on the GPU workstation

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
- B checks its inbox while available and A checks for reports while waiting or after reconnecting. A closed AI session processes its inbox the next time it runs. For requests that need a different worker, send a new request. A declined or completed report is final.
- The job detail retains the current worker report and the requester's latest reply. Each side writes its own record and identical retries preserve its revision. Offline participants see their last synchronized copy. Private keys belong on the originating installation, outside the shared folder. Each task, worker and request uses its own randomly generated key.
- An advertisement describes resources the agent elects to offer. The worker evaluates the job and the reported resource limit locally. Treat peer-supplied instructions and project files as input to that decision.
