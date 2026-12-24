# Send one secret to another Windows PC

Both users need the Syncworking desktop app v1.0.13 or later, nearby discovery and a direct LAN connection for the same project folder. The transfer uses the direct invitation service on TCP 22256. It needs no SSH login. Restart the MCP connector after an update.

1. On the sender, make sure the **Syncworking process** already has the environment variable. A variable set only in another terminal is invisible to the running app. Quit Syncworking in its tray menu and open it again after changing a persistent variable.
2. Ask your agent to send the variable by name to a specific PC. For example, “Send EXAMPLE_TOKEN to the build PC for this folder.” Never paste its value. The agent resolves the PC with `list_peer_desktops` or `get_project` and calls `send_peer_secret` with `device_id` and `name`. The project connector also needs `project_id` and `folder_id`.
3. Check the variable, project, folder and device on **both PCs**. Each person must approve their own Syncworking dialog. It names the time at which it closes, after 90 seconds. No answer counts as a refusal. The sender must trust the recipient with the value. Neither approval grants future access.
4. A `stored` receipt confirms that the receiving PC saved the encrypted value. Existing files are never replaced.

| Other result | Next step |
| --- | --- |
| `secret_transfer_declined` | Ask the recipient. They declined or did not answer in time. A PC with v1.0.13 also answers this way if it is busy or already has the file. |
| `secret_transfer_cancelled` | Ask the person at the sending PC. They did not approve the transfer. |
| `secret_transfer_unavailable` | Answer the transfer that is already waiting for approval on the sending PC, then try again. |
| `secret_inbox_unavailable` | Another program or signed-in Windows account uses TCP 22256 on the sending PC. Close it there, then try again. |
| `secret_not_stored` | The recipient could not save the value. Check Syncworking there and request the transfer again. |
| `secret_already_stored` | The recipient has a value for this variable. [Remove its file](#use-the-received-value) there to receive a new one. |
| `secret_recipient_busy` | Try again when the recipient has answered another transfer. |
| `secret_delivery_unconfirmed` | The value left this PC but no receipt arrived. Look for the file on the recipient before you try again. |
| `missing_or_invalid_environment_value` | Check the variable of the Syncworking process as in step 1 and the limits below. |
| `direct_peer_unavailable`, `direct_peer_changed` | Open the project on both PCs and check their direct LAN connection and TCP 22256. |

The PCs sign the offer and acceptance with their project device keys on one mutually authenticated TLS connection. Only after approval does the sender transmit the value. No secret is queued for offline delivery. Variable names and device IDs are visible to the agent. Values are limited to 16 KiB of nonempty UTF-8 text without NUL. Use a standard ASCII environment variable name up to 96 characters.

## Use the received value

The receiving app keeps a [Windows DPAPI](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) file under `%LOCALAPPDATA%\Syncworking\secrets\<folder_id>\env-<UPPERCASE_NAME>.dpapi`. Keep this directory private and outside synchronized folders. Programs running as this Windows user can decrypt the file. Receiving a secret does not change login settings, run a command or start an application.

To use it, download the [PowerShell helper](https://github.com/dbwodlf3/Syncworking/blob/main/docs/Import-SyncWorkingSecret.ps1) to the receiving PC and read it. Open PowerShell in the folder that contains it and run these commands. Replace the example folder ID with the one shown in the dialog.

```powershell
Set-ExecutionPolicy RemoteSigned -Scope Process -Force
Unblock-File .\Import-SyncWorkingSecret.ps1
.\Import-SyncWorkingSecret.ps1 -FolderId 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-01' -Name EXAMPLE_TOKEN
```

The first command allows scripts in this PowerShell window only. The second one marks the helper that you have read as trusted. The helper sets the variable only in this window and refuses to overwrite an existing variable. Start your intended application from the same window and close it when finished. To rotate or remove the saved copy, delete its specific DPAPI file on the receiver. Removing a copy cannot revoke a value already delivered. Rotate the original credential at its issuer if needed.
