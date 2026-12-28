# File activity and conflicts

## Review file activity

The project page lists the newest changes of all devices under **Recent changes**. Select one to see what changed, or open **File activity** beside the heading for the whole list. Choose **Last 7 days**, **Last 30 days**, or **All time**. The devices with the newest changes come first and this PC last. Expand a device to see its full device ID and its files, with the most recently detected changes first. The folder under each filename distinguishes files with the same name.

Search by filename or any part of the shared path. **Copy CSV** copies the files matching the current period and search, including their device IDs, paths, detection times and whether the reporting device’s signature was verified.

The count is the number of distinct files a device added or modified in the selected period. Five edits to one file in the same shared folder count as one file. A one-line change and a rewrite both count once. Deletions are not listed. Activity is grouped by device ID, so people sharing one computer appear under the same device. You can set its display name under **Settings → Devices → My device**.

When a project starts, Syncworking enables Syncthing's audit log in that computer's local project profile. After the initial folder scan, it shares the relative paths of added or modified files, their detection times, and the device name and ID with project participants. Activity recorded while disconnected reaches the other devices when they reconnect. Older unsigned entries are marked as unverified. If a file has both signed and unsigned records for a device in the selected period, the list uses its latest verified record. Select the file to see individual edits.

A long history is indexed on this PC in steps. The list appears when the first index is complete. After that, known changes are visible right away while new ones are added.

Problems with recording do not interrupt file sync. If the log or its saved position is damaged, Syncworking notes this in its own log and continues with the next change. The audit log starts over at the next start of sync once everything in it has been used.

Syncworking skips conflict copies and [reserved names](../internal/projects/private_files.go) such as `.git`, `.codex`, `.env` and `*.pem` when recording activity or reading reports from peers. It checks every part of the path regardless of capitalization. This filter leaves earlier reports and saved versions on disk. Keep [folder ignore rules](projects.md#files-excluded-from-sync) in place to control which working files sync.

## See what changed in a file

Select a filename and choose a detection time to see that device's edit. If several edits show the same time, the list numbers them from newest to oldest. **#1** is the most recent. Removed lines have a **−** and added lines have a **+**. The comparison uses the saved versions from that scan, even after the working file changes again. Git setup is optional.

While sync runs, each device builds a private baseline for the text files Syncthing indexes. When it detects a local edit, it shares the verified text versions with the approved project devices. A first recorded version opens as a text preview. Later edits show the lines that changed when both versions are available. The project reuses previously saved versions. Recorded text stays in the project history after further edits or removal of the working file. [How long recorded text stays](#how-long-recorded-text-stays) If the activity entry arrives before its text, select **Refresh** after sync catches up.

The first observed text can serve as the baseline for the next change. Older activity entries contain paths and times only. Saves made between scans can appear as one edit. Line comparison supports UTF-8 and UTF-16 (which requires a byte order mark), up to 512 KiB and 4,000 lines per version. A final newline counts as part of the last line. Binary files, malformed text and oversized files still appear in the list with their detection times.

## How long recorded text stays

Recorded versions are part of the project's shared metadata. Every approved device receives them, including devices that join later. No command removes a single version, so if a password or key was recorded, change it.

**Stop sharing** also ends the history of that folder, and this cannot be undone. The working files stay on each device. File activity hides the folder, and each connected device deletes its recorded text, the reports about it and the private baselines. People who join later do not receive them. Adding the same folder again starts a new history. After an update from v1.0.13 or earlier, this also applies to folders whose sharing ended before.

Before deleting, a device receives the records that are still on their way. It waits up to ten minutes if the device that has them is away. Text that the history of another folder also uses stays, unless only an offline device knows about that use. Reports from the last ten minutes follow a little later, because their text may still be on its way. Records that an offline device brings back are deleted after it reconnects.

Some information can remain:

- Versions up to 1.0.13 can combine changes from several folders in one signed report. Only the device that signed it can take a folder out. If that device still runs such a version or has left the project, the report keeps the relative paths, detection times and version hashes for the removed folder. Their text is deleted, and File activity hides the entries.
- A device that is offline or has left the project keeps the records it already received.

**Disconnect project** deletes this PC's private baselines. Its local project profile keeps the device identity for a later return, together with the shared metadata this PC has received, including recorded versions.

## Compare conflicting files

If two devices edit the same file before exchanging changes, Syncthing keeps one version under the original name and the other beside it as a conflict copy, for example `guide.sync-conflict-20261204-101000-AAAAAAA.md`. The seven characters before the extension are the beginning of a device ID. It belongs to the PC whose version is in the original file. The copy holds what the other PC had saved. Home and the project page show how many files are affected. A file can have up to 100 conflict copies. The next one replaces the oldest on every device. A PC that still runs version 1.0.13 or older allows only 10.

If one device edits a file while another deletes or moves it, the deletion can win. The edited version is then left as a conflict copy without an original. To keep it, rename the copy. If you delete it, it is deleted on every device.

Syncworking checks for existing conflicts when it first sees a shared folder. During sync it groups notifications about conflict copies by directory. Every four seconds it checks the registrations and known copies and reads the affected directories once. Ordinary saves do not trigger a search through the folder tree. A large burst affecting more than 256 directories in one folder triggers a scan of that folder.

To catch missed notifications, Syncworking checks the folder tree again after five to ten minutes, depending on the cost of the scan. A new copy added while sync is stopped may take until that check to appear. These checks update the conflict list. Syncthing watches and transfers saved changes independently.

The local conflict monitor runs even when sync is stopped. It skips private directories, `.godot` and directory trees covered by simple `.stignore` exclusions, including rooted patterns such as `/packages/*/build`. An earlier sharing exception can keep a tree open. When a rule is ambiguous or depends on an include, the monitor favors finding conflicts. Missing or unreadable rules also leave the ordinary search in place. A file pattern alone does not avoid listing its parent.

Existing conflict copies inside a skipped directory remain on disk. The next inventory leaves them out of the conflict list. Review any unresolved copies before excluding a directory. Removing the exclusion lets a later inventory find them again. [Inspect scan costs](agent-api.md#local-scan-statistics)

1. Select **Review conflicts** to see each original file with its conflict copies, when a copy was made and which device’s version became the original at that time.
2. Use **Open original** or **Open copy** to inspect a version. **Compare** beside a copy shows the time and size of both versions and, for text files, their differences line by line. Lines from the original have a **<** and lines from the copy a **>**.
3. Merge the edits you want to keep into the original and save it. Then select **Show in folder** and delete the copy, or move it out of the shared folder. This removes the copy on every device, and the conflict leaves the list on the next scan. Go on working in the original, not in the copy. If two devices change the same copy, only one of these versions stays.

An agent that registers work on an affected file or directory sees its conflict copies in the task response. It can compare them in the same folder MCP session before editing. The comparison reads both versions and leaves them available for review. [Local file conflict API](agent-api.md#file-conflicts)

The conflict list excludes local credentials, agent settings and sync metadata. A registered folder can itself be a directory link. Inside it, the viewer opens regular files through physical directories. If sync replaces a file or directory during a comparison, refresh the list and select the current versions.
