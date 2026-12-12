# Projects and folders

A project groups folders that the same devices can edit together. A project space organizes the projects in the sidebar on this computer. Each collaborator can arrange their own spaces.

## Find a project or check its status

Select **Home** and search by project, space or folder name. You can combine words from different names. **Needs attention** filters the list to projects with a sync issue, a pending request for the Manager, or file conflicts. Select **Review request** or the conflict count to open the relevant details.

Open a project to see the sync engine state, items still to receive and how many other devices are connected. **Sync on** means the local engine is running. An offline device may still have edits to send. If the engine exits, the project stays registered. Check the message, correct the problem and select **Start sync**. If a status refresh fails, **Retry** requests the latest status without restarting the engine.

## Create a project

1. Select **New project**, choose a space, and enter a project name. To create a space, use the **+** next to **Project spaces** in the sidebar.
2. Under **Folders to share**, select **Add folder**. Enter a folder name and select **Create new folder**, or select **Link existing folder** to share a folder from its current location.
3. Add at least one folder, up to 12 per project, then select **Create project**. Sync starts as soon as creation succeeds. This computer is the project's **Manager** and can approve other devices. [Invite a device](sharing.md)

To migrate an older single-folder share, link the same working folder to a new project and approve the participating devices again.

## Names and storage

Space names must be unique on this computer. Project names must be unique within their space. Syncworking ignores capitalization and surrounding spaces when comparing names.

Projects that predate spaces and projects joined through direct invitations appear in the **Default** space. When an older or incoming project has the same name as another project in its space, Syncworking adds a number to the local display name.

Syncworking creates new and received folders under `~/Syncworking/<space>/<project>/`, where `~` is your home directory. **Add folder** shows the storage location. Once Syncworking assigns a path, it keeps using it when you rename the project or space or move the project to another space.

If a new incoming folder would occupy an existing unregistered path, Syncworking creates a numbered directory alongside it. To share files already on this PC, use **Link existing folder**.

## Manage folders and spaces

Open the gear next to the project name for **Project settings**.

- To rename a project, select **Rename** beside its name, enter the new name, and select **Review change**. Check both names and select **Rename** to apply the change. Participating devices receive the new name when they sync.
- To rename a space, use the edit button beside its name in the sidebar and review the change. This PC uses the new name in the sidebar and in the default storage path for new projects in that space.
- To move a project to another space on this PC, choose **Project space** and select **Save**.
- Under **Project folders**, select **Add folder** to create or link another folder. If sync is off, the app records it locally and shares it the next time you select **Start sync**.
- To remove a folder that is already shared, start sync and select **Stop sharing** beside the folder. Check the path and confirm. This ends syncing for that folder and preserves the files on each computer.
- You can save project changes while another device is offline. It receives the changes when it reconnects.

## Work offline or switch projects

After the initial sync, you can keep editing your local files while the other computer is off. Until the two reconnect, each computer holds the last files it received plus its own saved changes. When both are on the same LAN with sync running, saved changes, including deletions, propagate in both directions. If both devices edited the same file, you may find a conflict copy. [Review file conflicts](file-activity-and-conflicts.md#compare-conflicting-files)

Use the sidebar to switch projects. Select **Start sync** in each project you want to run. Several projects can sync at once, including ones you are not currently viewing.

## Disconnect a project or clean up its local copy

**Stop sync** pauses transfers on this PC and keeps the project ready to start again. To leave the project on this PC, open its settings and select **Disconnect project**. The default keeps the local files. Other devices can continue working with their copies.

On Windows, select **Also move this PC’s project folder to the Recycle Bin** if you want to remove the managed copy too. Review the displayed path before confirming. Everything inside that directory goes into the Recycle Bin, including local edits. Folders linked from elsewhere on disk stay at their original locations.

For a project already disconnected, choose **Clean up a disconnected copy** on the home screen and select its project directory inside the space. Syncworking checks the local record and current sharing before offering to recycle it. For older copies it can also recognize the shared directories recorded in a previous sync profile.

If you join the project again with an invitation, Syncworking downloads a fresh copy from the connected peer. If the former directory is in use, it creates a new project directory.

Windows can block moving a parent directory while an editor has a subdirectory open. Syncworking first tries the whole folder, then recycles open branches separately when possible. If an item remains blocked, the dialog shows the path, the number of items already recycled and any apps identified. Save your work, close the affected folder in that app and select **Retry remaining items**. For recovery, restore the parent folder first and then any separately recycled branches to their original locations.

## Files excluded from sync

Projects in a space have separate shared folders, members, task records and change histories. One project cannot register another project's local folder, a parent or a subfolder, including through a directory link. A local Git checkout assigned to a project is also reserved for that project. If an older catalog contains overlapping folders, remove the duplicate registration and choose separate folders before restarting sync.

Each device keeps a separate `.stignore` in each shared folder. The first block protects local credentials, their editor backups, Git metadata and agent settings. Add folder-specific rules at the `Add project rules here` comment, before the optional defaults for caches and generated files. Syncthing uses the first matching rule. To include a file both ways, its path must be permitted on both devices. [Default ignore template](../stignore.template) · [Syncthing ignore rules](https://docs.syncthing.net/users/ignoring.html)

The protected rules also keep `.npmrc`, `.pypirc`, `.docker`, `.kube`, `*.ppk` and `*.local.*` on this device. Add rules for any credentials stored under other names before you start sharing. New exclusions do not erase files already shared or saved in [file history](file-activity-and-conflicts.md).

The defaults share the contents of tilde-suffixed directories such as Unity's `Dependencies~`, `Samples~` and `Documentation~`. Earlier exclusions still protect credentials and apply project rules inside those directories. Ordinary editor backups inside a tilde directory are part of its contents. A backup such as `notes.txt~` elsewhere stays local. The bundled engine detects newly created package directories. With an external engine, new files may first appear at the next full scan.

When you next start sync, Syncworking adds the new protections after the previous protected rules and preserves your project rules and edited defaults. For older recognized templates, it moves custom rules into the project rules section. A project rule that explicitly excludes `*~` will still apply. For an unrecognized custom file, use the template as the layout and copy your rules into the marked section. Keep `.stignore` as a regular file.
