# File activity and conflicts

## Review file activity

Open **File activity** at the top of a project. Choose **Last 7 days**, **Last 30 days**, or **All time**. Expand a device to see each file's path relative to its shared folder and when the device last detected a change. Select **Copy CSV** to copy the filtered results.

The count is the number of distinct files a device added or modified in the selected period. Five edits to one file in the same shared folder count as one file. A one-line change and a rewrite both count once. Activity is grouped by device ID, so people sharing one computer appear under the same device. You can set its display name under **Settings → Devices → My device**.

When a project starts, Syncworking enables Syncthing's audit log in that computer's local project profile. After the initial folder scan, it shares the relative paths of added or modified files, their detection times, and the device name and ID with project participants. Activity recorded while disconnected reaches the other devices when they reconnect.

## Compare conflicting files

If two devices edit the same file before exchanging changes, Syncthing can create a conflict copy. The sidebar and project view show a conflict count.

1. Select the count to see the original file and its conflict copies.
2. Use **Open original** or **Open copy** to inspect a version. For text files, select **Compare** beside a copy to see line-by-line differences.
3. Save the edits you want to keep. When you move the conflict copy outside the shared folder or remove it, the count updates on the next scan.

Local tools can also list and compare conflicts. [Local file conflict API](agent-api.md)
