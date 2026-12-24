# Run commands on another PC

An agent that runs short of CPU or memory can run a build, a test suite or another command on a second Windows PC of the same project. The command uses the CPU, memory and installed tools of that PC and works in its synchronized copy of the folder. Both PCs need the Syncworking desktop app, nearby discovery and a direct LAN connection. One of them must be the project's Manager, because the PCs that have joined a project connect only to that one. SSH, a remote desktop and a second AI agent are not needed.

For example, ask your agent "Run the tests on the PC with more memory and fix what fails."

## Allow it once

The first command opens a window on the PC that is to run it. The window names the other PC, its device ID, the project and the command. Choose **OK** only if you asked for it. Cancel is the default. The window closes after five minutes, or earlier when the agent gives up. You can also allow a connected PC in advance: open the project, select **Manage** beside the device and choose **Allow commands**.

**What you allow.** The other PC and its AI agents can run any command through this project with your Windows account until you withdraw it. They can read and change every file that you can, not only the shared folder. A command can also run scripts and programs in the shared folder that any member of the project has edited. Allow it only for PCs that you or people you trust control.

The permission counts for one device in one project on this Windows installation. Leaving the project and revoking the device's access remove it. When this PC [follows another Manager](sharing.md#continue-when-the-manager-leaves), the former one loses it. Agents cannot give it, neither through MCP nor through the local API.

To take it back, select **Manage** beside the device and choose **Withdraw command access**. Its running commands stop. Files that they have changed stay changed, and programs that they started through a Windows service or a scheduled task can keep running. If the same PC is allowed in other projects, Syncworking names them. An SSH pairing stays, and that PC can still run commands over it. The device list also shows the commands that run on your PC now, each with a **Stop command** button. Both work even while the sync engine is too busy to answer. Stopping the project's sync, revoking the device's access and disconnecting the project end its commands as well. [Revoke an SSH pairing](installation.md#connect-to-a-peer-over-ssh)

## How an agent uses it

1. `check_resources` compares the free CPU and memory of this PC and the others. The connected agent hooks also tell the agent when this PC runs short.
2. `run_on_peer` starts the command. Without a named device it picks the PC with the most to spare among those that already allow commands.
3. Syncworking waits until the files that you have saved are on the other PC, runs the command there and waits again until the files that it has written are back. A changed file usually takes about a second each way.
4. `get_peer_run` returns the state, the exit code and the output. `stop_peer_run` ends the command.

[Arguments and results](agent-api.md#run-commands-on-another-pc)

## What stays on each PC

The files that `.stignore` in the root of the folder lists are not synchronized. Each PC has its own list, and a file stays on its PC if either of the two names it. By default these are `.git`, `.env` files, keys, `node_modules`, `.venv`, caches, logs, the root-level `build` and `outputs` directories and more. The other PC therefore needs its own dependencies, and results that you want back belong in a synchronized directory. Large results take the time that the LAN needs to copy them.

If you delete or rename a directory in which a command has left such files, for example `__pycache__`, the other PC keeps them. Later commands still run, and the agent is told about the directory.

The contents of junctions and symbolic links stay on each PC as well. A file counts as saved once the program that writes it has closed it. A change that a program makes through another hard link to the file can arrive later. The agent is told about files that the sync engine could not read.

Do not edit files that a running command reads or writes. Synchronization goes on in both directions while it runs. If your edit reaches the other PC before the command saves the same file, the version of the command replaces it on every PC without a conflict copy. [File activity](file-activity-and-conflicts.md#see-what-changed-in-a-file) keeps the recorded versions of text files.

## Limits

| Limit | Value |
| --- | --- |
| Commands of other PCs at the same time | 4 on each PC |
| Commands that one PC has open on others | 8 |
| Running time | 30 minutes by default, 6 hours at most |
| Waiting for files | Before the command, up to 15 minutes until the agent's PC has read your files and up to 15 more until they are on the other PC. After its end, up to 15 minutes until the other PC has read the results and up to an hour until they are here. Syncworking does not wait that long if nothing comes in any more. A command without its files is refused, and results that are left follow through normal synchronization. |
| Memory | What is free when the command starts, less 2 GiB or 10 % of the installed memory, whichever is more. All commands of other PCs share it. |
| CPU | All of it, at a lower priority than your own programs |
| Output | The last 1 MiB is kept while Syncworking runs, for the last 20 commands |

A PC with too little free memory refuses commands. So does one where Syncworking was started with **Run as administrator**, because the commands would get those rights as well. With User Account Control switched off, every program of an administrator has them, and so do the commands. Until a command has ended and this wait for its results is over, neither PC goes to sleep on its own and Syncworking does not install updates automatically. Windows can still put a laptop on battery to sleep, so plug it in for long commands.

A command gets no keyboard input. When it ends, everything that it has started ends too, and the agent is told about it. Programs from the Microsoft Store are not part of the memory limit and the reported usage. In rare cases one of them keeps running, namely when a program that has already ended had started it. PowerShell does not wait for programs with windows, such as `Unity.exe` or an installer, so agents start those with `cmd`. `cmd` cannot work in a network folder. If the connection breaks or either app closes, the command stops as well. The agent can still read its output up to then, unless the app on its own PC was closed. A command that is stopped before its end can leave the file that it was writing incomplete, and this file reaches the other PCs like any other change.

## If it does not work

| What the agent reports | What helps |
| --- | --- |
| No other PC is available | Open the project on both PCs with sync running. Both must be on the same LAN, and it must allow UDP 5353 and TCP 22256. |
| The other PC cannot run commands | It needs the current version of the desktop app for Windows. |
| The other PC does not allow it | On that PC, open the project, select **Manage** beside the device and choose **Allow commands**. |
| Nobody has answered | Answer the window on that PC, or allow the device there in advance. Syncworking asks again after ten minutes at the earliest. |
| Files do not arrive | Check that both PCs show the folder as up to date. The report names files that a program on the receiving PC keeps open. They arrive soon after you have closed it there. If you have changed only the upper and lower case of a directory's name, rename or delete the old one there. |
| Letters in the output are missing or wrong | `cmd` writes the text of its own commands, such as `echo` and `dir`, in the code page of that PC. Use PowerShell, the default, or bash. |
| A program is not found | Install it on the other PC, or name its full path. |
