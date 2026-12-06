# Projects and folders

A project groups folders that the same devices can edit together. A project space organizes the projects in the sidebar on this computer. Each collaborator can arrange their own spaces.

## Create a project

1. Select **New project**, choose a space, and enter a project name. To create a space, use the **+** next to **Project spaces** in the sidebar.
2. Under **Folders to share**, select **Add folder**. Enter a folder name and select **Create new folder**, or select **Link existing folder** to share a folder from its current location.
3. Add at least one folder, up to 12 per project, then select **Create project**. This computer is the project's **Manager** and can approve other devices. [Invite a device](sharing.md)

To migrate an older single-folder share, link the same working folder to a new project and approve the participating devices again.

## Names and storage

Space names must be unique on this computer. Project names must be unique within their space. Syncworking ignores capitalization and surrounding spaces when comparing names.

Projects that predate spaces and projects joined through direct invitations appear in the **Default** space. When an older or incoming project has the same name as another project in its space, Syncworking adds a number to the local display name.

Syncworking creates new and received folders under `~/Syncworking/<space>/<project>/`, where `~` is your home directory. **Add folder** shows the storage location. Once Syncworking assigns a path, it keeps using it when you rename the project or space or move the project to another space.

## Manage folders and spaces

Open the gear next to the project name for **Project settings**.

- To rename a project, select **Rename** beside its name, enter the new name, and select **Review change**. Check both names and select **Rename** to apply the change. Participating devices receive the new name when they sync.
- To rename a space, use the edit button beside its name in the sidebar and review the change. This PC uses the new name in the sidebar and in the default storage path for new projects in that space.
- To move a project to another space on this PC, choose **Project space** and select **Save**.
- Under **Project folders**, select **Add folder** to create or link another folder. If sync is off, the app records it locally and shares it the next time you select **Start sync**.
- To remove a folder that is already shared, start sync and select **Stop sharing** beside the folder. This ends syncing for that folder and preserves the files on each computer.
- You can save project changes while another device is offline. It receives the changes when it reconnects.

## Work offline or switch projects

After the initial sync, you can keep editing your local files while the other computer is off. Until the two reconnect, each computer holds the last files it received plus its own saved changes. When both are on the same LAN with sync running, saved changes, including deletions, propagate in both directions. If both devices edited the same file, you may find a conflict copy. [Review file conflicts](file-activity-and-conflicts.md#compare-conflicting-files)

Use the sidebar to switch projects. Select **Start sync** in each project you want to run. Several projects can sync at once, including ones you are not currently viewing.

## Disconnect a project or clean up its local copy

**Stop sync** pauses transfers on this PC and keeps the project ready to start again. To leave the project on this PC, open its settings and select **Disconnect project**. The default keeps the local files. Other devices can continue working with their copies.

On Windows, select **Also move this PC’s project folder to the Recycle Bin** if you want to remove the managed copy too. Review the displayed path before confirming. Everything inside that directory goes into the Recycle Bin, including local edits. Folders linked from elsewhere on disk stay at their original locations.

For a project already disconnected, choose **Clean up a disconnected copy** on the home screen and select its project directory inside the space. SyncWorking checks the local record and current sharing before offering to recycle it. For older copies it can also recognize the shared directories recorded in a previous sync profile.

If you join the project again with an invitation, SyncWorking downloads a fresh copy from the connected peer. If the former directory is in use, it creates a new project directory.

Windows can block moving a parent directory while an editor has a subdirectory open. SyncWorking first tries the whole folder, then recycles open branches separately when possible. If an item remains blocked, the dialog shows the path, the number of items already recycled and any apps identified. Save your work, close the affected folder in that app and select **Retry remaining items**. For recovery, restore the parent folder first and then any separately recycled branches to their original locations.

## Files excluded from sync

Projects in a space have separate shared folders, members, task records and change histories. One project cannot register another project's local folder, a parent or a subfolder, including through a directory link. A local Git checkout assigned to a project is also reserved for that project. If an older catalog contains overlapping folders, remove the duplicate registration and choose separate folders before restarting sync.

Each shared folder on each device has its own `.stignore`. Syncworking seeds it with common exclusions for local credentials (including both API tokens), tool caches and generated files. Add private paths and project-specific rules below those defaults in the local folder that needs them. Syncthing keeps this file local. Putting two projects in the same space does not propagate either folder's rules. [Default ignore template](../stignore.template) · [Syncthing ignore rules](https://docs.syncthing.net/users/ignoring.html)

Keep `.stignore` as a regular file. Syncworking preserves existing folder rules when it updates recognized defaults. For a custom file missing the defaults, put the template at the top, keep the folder's rules below it and start sync again.
