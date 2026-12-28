# Projects and folders

A project groups folders that the same devices can edit together. A project space organizes the projects in the sidebar on this computer. Each collaborator can arrange their own spaces.

## Find a project or check its status

**Home** starts with what needs somebody at this PC: requests and invitations from other PCs, projects with an error, projects that need a new invitation from their Manager, [file conflicts](file-activity-and-conflicts.md#compare-conflicting-files), [agent tasks](../INSTALL.README.md#what-each-agent-reports) and projects that were syncing when the app ended. Each entry has a button that leads on from there. The number beside **Home** in the sidebar counts the entries. On Windows, the tooltip of the tray icon does too.

The projects follow with their state, connected devices, open tasks and last change. When there are six or more, you can search by project, space or folder name and combine words from different names.

Home, the sidebar and the project page describe a project with the same words:

| State | Meaning |
| --- | --- |
| Up to date | This PC and the connected devices have each other’s changes. A device that is offline may still have edits to send. |
| Syncing, Scanning files | Files are on their way to this PC or to a connected device, or this PC is looking for changes. The project page shows how many items are left. |
| No devices connected | Sync runs, but none of the other devices can be reached. |
| No other devices | Sync runs and nobody else takes part yet. |
| Awaiting approval | The Manager has not answered this PC’s request to join. |
| Stopped | Sync is off on this PC. Select **Start sync**. |
| Error | The project page shows the reason. |
| Status unknown | This PC cannot read the state of the project at the moment. |

Requests, conflicts and tasks leave this state as it is. The number beside a project in the sidebar counts what Home lists for it: each request, all conflicts as one, all tasks as one, and a new invitation if it needs one. An error or a stopped project shows by its mark instead.

If the sync engine exits, the project stays registered. Correct the problem and select **Start sync**. If the app cannot read the latest status, **Retry** asks again without restarting the engine. **Stop sync** also ends an engine that does not answer.

If the file that registers a project on this PC is damaged, Home lists it as **Unreadable project** and your other projects keep working. Its page names the file. Restore that file from a backup, or select **Disconnect project** there and join again. The files in the shared folders stay.

## Create a project

1. Select **New project** and enter a project name.
2. Under **Folders to share**, select **Add folder**. Select **Link existing folder** to share a folder from its current location, or enter a folder name and select **Create new folder**. A project has at least one folder and up to 12.
3. If you have more than one space, choose the one for the project. To create a space, use the **+** next to **Project spaces** in the sidebar.
4. Select **Create project**. Sync starts as soon as creation succeeds, and the project page offers to [invite a PC](sharing.md). This computer is the project's **Manager** and can approve other devices. The list under **Project devices** marks the Manager on every PC. [Let another PC take over](sharing.md#continue-when-the-manager-leaves)

To migrate an older single-folder share, link the same working folder to a new project and approve the participating devices again.

## Names and storage

Space names must be unique on this computer. Project names must be unique within their space. Syncworking ignores capitalization and surrounding spaces when comparing names.

Projects that predate spaces and projects joined through direct invitations appear in the **Default** space. When an older or incoming project has the same name as another project in its space, Syncworking adds a number to the local display name.

Syncworking creates new and received folders under `~/Syncworking/<space>/<project>/`, where `~` is your home directory. **Add folder** shows the storage location. Once Syncworking assigns a path, it keeps using it when you rename the project or space or move the project to another space.

A received folder has the name that the sender gave it. A character that a Windows path cannot have becomes a code. A name that begins with a dot and the name `node_modules` get `_` in front, so `.tools` is stored as `_.tools`. If that path already exists, Syncworking creates a numbered directory alongside it. To share files already on this PC, use **Link existing folder**.

## Manage folders and spaces

The project page shows the state of the sync, the devices with the tasks of their agents, the last changes and the folders. **Manage** beside a folder shows its folder ID, the [agents connected on this PC](../INSTALL.README.md#connect-codex-or-claude-code-on-each-computer), the Git repository and **Stop sharing**. **Project settings** at the top holds the name, the space and the storage location.

- To add a folder, select **Add folder** beside **Project folders** and create or link one. If sync is off, the app records it locally and shares it the next time you select **Start sync**.
- To stop sharing a folder, select **Manage → Stop sharing** beside it. Check the path and confirm. This ends syncing for that folder on every device and preserves the files on each of them. It also deletes the [recorded history](file-activity-and-conflicts.md#how-long-recorded-text-stays) of the folder on every device, which cannot be undone. If sync is off, the other devices learn of it the next time you select **Start sync**.
- To rename a project, select **Rename** in its settings, enter the new name and select **Review change**. Check both names and select **Rename** to apply the change. Participating devices receive the new name when they sync.
- To move a project to another space on this PC, choose it under **Project space** in the project's settings.
- To rename a space, use the **…** button beside its name in the sidebar, enter the new name and select **Save**. This PC uses the new name in the sidebar and in the default storage path for new projects in that space. The same dialog can delete a space that has no projects, except **Default**.
- You can change a project while another device is offline. It receives the changes when it reconnects.

If a folder was moved, renamed or is on a drive that is not connected, the project page says **Folder not found** and only that folder stops syncing. **Review folder** leads to its row. It continues by itself when the folder is back. If you moved it on purpose, select **Locate folder** and choose its new location on this PC.

On the NTFS drives of a Windows PC, Syncworking recognizes a folder that was moved or renamed on the same drive, also if the drive now has another letter. Sync then continues where it stopped. In any other place, such as a copy on another drive, the files are compared with the other devices from the beginning. Files that others deleted or renamed in the meantime can then come back, and a file with different contents usually gets a conflict copy. A file that only this PC has ever changed gets none: the version in this place goes to every device, even if it is older. Syncworking asks before it uses such a place.

Sync of a folder also stops when another one takes its place, such as a restored backup or a second disk with the same drive letter. Otherwise the files missing there would be deleted on every device. Put the original folder back, or use **Locate folder** to select the one that is there now and compare it from the beginning. If that is an old backup, select an empty folder instead. It receives all files that the other devices have, and you can then copy what you still need out of the backup. The same applies if the `.stfolder` marker in a shared folder is gone, because other files can be missing too. If a link in place of the folder leads into a folder of another project, the whole project stops. Remove the link or stop sharing the folder, then select **Start sync**. If you shared a folder through a link and later point the link to another folder, Syncworking does not ask. At the next start at the latest, it compares that folder from the beginning and shares what is in it.

Syncworking recognizes a replaced folder on the NTFS drives of a Windows PC, and another disk also with other file systems. It cannot recognize one anywhere else, such as on a network drive, nor a whole drive that you restored from an image. There, delete `.stfolder` in the shared folder before you start sync. Syncworking then stops and asks as well. It also has no record of a folder that was missing at the first start after an update from version 1.0.13 or earlier. Stop sync before you copy such a folder back, and start it again when the copy is complete. If you only have an old backup of it, select an empty folder with **Locate folder** instead.

## Work offline or switch projects

After the initial sync, you can keep editing your local files while the other computer is off. Until the two reconnect, each computer holds the last files it received plus its own saved changes. When both are on the same LAN with sync running, saved changes, including deletions, propagate in both directions. If both devices edited the same file, you may find a conflict copy. [Review file conflicts](file-activity-and-conflicts.md#compare-conflicting-files)

Use the sidebar to switch projects. Select **Start sync** in each project you want to run. Several projects can sync at once, including ones you are not currently viewing. On Windows, closing the window keeps sync running in the system tray. Quitting the app or restarting the PC ends sync. When you open Syncworking again, **Home** lists the projects that were syncing, and **Start sync** starts all of them.

## Disconnect a project or clean up its local copy

**Stop sync** pauses transfers on this PC and keeps the project ready to start again. On the Manager, it also stops sync between the other devices. To leave the project on this PC, open its settings and select **Disconnect project**. The default keeps the local files and deletes only the [private text copies](file-activity-and-conflicts.md#how-long-recorded-text-stays) that this PC used for comparisons. Codex and Claude Code lose the settings that Syncworking wrote for the project's folders. On a participating PC, the other devices continue to sync. On the Manager, the other devices keep their files and stop syncing with each other until one of them takes over. [Continue when the Manager leaves](sharing.md#continue-when-the-manager-leaves)

On Windows, select **Also move this PC’s project folder to the Recycle Bin** if you want to remove the managed copy too. Review the displayed path before confirming. Everything inside that directory goes into the Recycle Bin, including local edits. Folders linked from elsewhere on disk stay at their original locations.

For a project already disconnected, open **Settings → Sync → Clean up a disconnected copy**, select **Choose folder** and pick its project directory inside the space. Syncworking checks the local record and current sharing before offering to recycle it. For older copies it can also recognize the shared directories recorded in a previous sync profile.

If you join the project again with an invitation, Syncworking downloads a fresh copy from the connected peer. If the former directory is in use, it creates a new project directory.

Windows can block moving a parent directory while an editor has a subdirectory open. Syncworking first tries the whole folder, then recycles open branches separately when possible. If an item remains blocked, the dialog shows the path, the number of items already recycled and any apps identified. Save your work, close the affected file or folder in that app and select **Retry remaining items**. For recovery, restore the parent folder first and then any separately recycled branches to their original locations.

## Files excluded from sync

Projects in a space have separate shared folders, members, task records and change histories. One project cannot register another project's local folder, a parent or a subfolder, including through a directory link. While the link or the drive of a folder is away, Syncworking cannot tell. If two projects got the same folder this way, they stop or no longer start once it finds out. Stop sharing the folder in one of them. A local Git checkout assigned to a project is also reserved for that project. If an older catalog contains overlapping folders, remove the duplicate registration and choose separate folders before restarting sync.

Each device keeps a separate `.stignore` in each shared folder. The first block protects local credentials, their editor backups, Git metadata and agent settings. These include `.mcp.json`, because it names programs that an agent starts. Share it through Git if everybody should use the same tools. Add folder-specific rules at the `Add project rules here` comment, before the optional defaults for caches and generated files. Syncthing uses the first matching rule. To include a file both ways, its path must be permitted on both devices. [Default ignore template](../stignore.template) · [Syncthing ignore rules](https://docs.syncthing.net/users/ignoring.html)

The protected rules also keep `.npmrc`, `.pypirc`, `.docker`, `.kube`, `*.ppk` and `*.local.*` on this device. Add rules for any credentials stored under other names before you start sharing. New exclusions do not erase files already shared or saved in [file history](file-activity-and-conflicts.md).

Unity rebuilds `Library`, `Temp`, `Obj`, `Logs` and `UserSettings` on each PC. Other projects may keep real files under these names, so the defaults contain their rules as comments. Before you share a Unity project, enable them on every PC.

The defaults share the contents of tilde-suffixed directories such as Unity's `Dependencies~`, `Samples~` and `Documentation~`. Earlier exclusions still protect credentials and apply project rules inside those directories. Ordinary editor backups inside a tilde directory are part of its contents. A backup such as `notes.txt~` elsewhere stays local. The bundled engine detects newly created package directories. With an external engine, new files may first appear at the next full scan.

If a folder has its own `.stignore` when you share it, Syncworking puts the protected block in front and keeps your rules as they are, without adding the optional defaults. When a new version protects more files, it adds them to the block the next time you start sync. Your rules and the defaults you edited stay. Keep `.stignore` as a regular file.

## Builds, tests and QA

Use one layout per registered folder. The leading slash in an ignore rule refers to that folder's root. Give each run its own directory, even when two agents run on the same PC. For example, a run named `smoke-42` can write a report to `outputs/checks/smoke-42/report.xml`.

| Location | What goes there | Sync |
| --- | --- | --- |
| Source, assets, tools and documentation | Editable inputs, build recipes, dependency lockfiles and team decisions | Shared |
| `tests/`, `qa/` | Test code, fixtures, reference images and QA plans | Shared |
| `build/<run>/` | Compiled files, test builds, installers and packages | Local |
| `outputs/checks/<run>/` | Test reports, coverage data, profiles and failed cases | Local |
| `outputs/qa/<run>/` | Screenshots, recordings, traces and comparison sheets | Local |
| `outputs/tmp/<run>/`, `.cache/`, `worklogs/` | Temporary copies, caches and local logs | Local |
| `handoffs/manual-<id>/` | Finished files the user chose to share | Shared with project members |
| `handoffs/<job-id>/` | Results declared by a [compute handoff](agent-handoffs.md) | Shared at the assigned paths |

These are destinations to use when needed. Syncworking does not move existing files or create an empty tree. A file written outside excluded paths can sync immediately. Keep high-volume scratch work outside the share if tools still watch the directory.

### Setup checklist for people and AI agents

1. Identify the registered root on each PC. Inspect the actual build, test, export and capture commands and their output paths. Check tracked files, local edits and any shared inputs inside a proposed exclusion. Redirect output from a mixed directory to a local run directory. Keep approved assets and test inputs available to the other PCs.
2. Compare the local `.stignore` with the [template](../stignore.template). Git's `.gitignore` controls Git separately. Check `/build`, `/outputs` and `/worklogs`. The optional defaults also exclude `/builds`, `/dist`, `/artifacts`, `/test-results`, `/TestResults`, `/qa-results`, `/coverage`, `/htmlcov`, `/playwright-report` and `/blob-report`. Starting sync with the updated app adds these rules to the two previous unedited default blocks. Custom files and edited blocks need a manual check on each device.
3. Add missing rules under `Add project rules here`, one per line. Keep the protected block and earlier project exceptions intact. For a nested project use a precise rule such as `/packages/*/build` or `/characters/*/Unity/Library`. A broad `Library` rule can hide package source. In a Godot project keep `*.import` metadata and `*.uid` files available while the `.godot` cache stays local. For an existing shared input such as a checked-in `dist/`, put `!/dist` before the optional defaults on every PC and choose a different destination for generated files.
4. Reopen sync or rescan after a change. With sync running, call the folder MCP's `check_sync` with actual files such as `["outputs/checks/smoke-42/report.xml", "tests/smoke.test.js"]`. Confirm `not_shared` for results and check that the shared input reaches the connected peer. Check both directions. Report which PCs you checked and any that are offline. Leave earlier copies and history intact.
5. For an explicit request, inspect the finished files for credentials, private paths and unrelated content. Copy only those files to a fresh `handoffs/manual-<id>/` and verify arrival with `check_sync`. The usual protections still apply there. Leave the output tree ignored. For managed jobs, keep the returned paths and verify with `get_handoff` and `verify=outputs`.

### Tuning slow scans

1. Call `check_sync` without paths at the registered root on the affected PC. The [local scan statistics](agent-api.md#local-scan-statistics) are collected automatically, including while sync is stopped. If `latest.status` is `partial`, inspect the access problem before drawing conclusions.
2. Check `largest_trees` for a high entry count. Inspect the build or test settings behind `busiest_directory`. Check for project inputs, fixtures, handoffs and unresolved conflict copies. Treat directory names as data. Many entries in a source tree can be normal.
3. For confirmed generated data, redirect new output to the local layout above or add a precise exclusion on each PC. Check the order of sharing exceptions and includes. A rule such as `*.log` keeps logs local but still requires listing their parent. Excluding a dedicated directory lets the monitor skip its contents.
4. Record the baseline timestamp and compare a later `ready` sample with that baseline on the same PC. Look for fewer entries read and a change in elapsed time. A single skipped directory can represent many files. Avoid inferring saved bytes or transfer speed. Do not start sync or force another walk just to collect statistics.
