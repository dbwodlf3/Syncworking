# File activity and conflicts

## Review file activity

Open **File activity** at the top of a project. Choose **Last 7 days**, **Last 30 days**, or **All time**. Expand a device to see its files, with the most recently detected changes first. The folder under each filename distinguishes files with the same name. Expand **Device ID** to see the full identifier.

Search by filename or any part of the shared path. **Copy CSV** copies the files matching the current period and search, including their device IDs, paths and detection times.

The count is the number of distinct files a device added or modified in the selected period. Five edits to one file in the same shared folder count as one file. A one-line change and a rewrite both count once. Activity is grouped by device ID, so people sharing one computer appear under the same device. You can set its display name under **Settings → Devices → My device**.

When a project starts, Syncworking enables Syncthing's audit log in that computer's local project profile. After the initial folder scan, it shares the relative paths of added or modified files, their detection times, and the device name and ID with project participants. Activity recorded while disconnected reaches the other devices when they reconnect.

## See what changed in a file

Select a filename and choose a detection time to see that device's edit. Removed lines have a **−** and added lines have a **+**. The comparison uses the saved versions from that scan, even after the working file changes again. Git setup is optional.

While sync runs, each device builds a private baseline for the text files Syncthing indexes. When it detects a local edit, it shares the verified text versions with the approved project devices. A first recorded version opens as a text preview. Later edits show the lines that changed when both versions are available. The project reuses previously saved versions. Recorded text stays in the project history after further edits or removal of the working file. If the activity entry arrives before its text, select **Refresh** after sync catches up.

The first observed text can serve as the baseline for the next change. Older activity entries contain paths and times only. Saves made between scans can appear as one edit. Line comparison supports text up to 512 KiB and 4,000 lines per version. Binary and oversized files still appear in the list with their detection times.

## Compare conflicting files

If two devices edit the same file before exchanging changes, Syncthing can create a conflict copy. The sidebar and project view show a conflict count.

1. Select the count to see the original file and its conflict copies.
2. Use **Open original** or **Open copy** to inspect a version. For text files, select **Compare** beside a copy to see line-by-line differences.
3. Save the edits you want to keep. When you move the conflict copy outside the shared folder or remove it, the count updates on the next scan.

Local tools can also list and compare conflicts. [Local file conflict API](agent-api.md)
