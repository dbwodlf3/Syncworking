# Send one secret to another Windows PC

Both users need the updated SyncWorking desktop, nearby discovery and a direct LAN connection for the same project folder. The transfer uses the direct invitation service on TCP 22256. It needs no SSH login. Restart the MCP connector after updating.

1. On the sender, make sure the **SyncWorking process** already has the environment variable. A variable set only in another terminal is invisible to the running app. Restart SyncWorking after changing a persistent variable.
2. Ask your agent to send the variable by name to a specific PC. For example, “Send EXAMPLE_TOKEN to the build PC for this folder.” Never paste its value. The agent resolves the PC with `list_peer_desktops` or `get_project` and calls `send_peer_secret` with `device_id` and `name`. The project connector also needs `project_id` and `folder_id`.
3. Check the variable name, folder ID and remote device ID on **both PCs**. Each person must approve their own SyncWorking dialog within 90 seconds. A late click is rejected even if the dialog is still visible. The sender must trust the recipient with the value. Neither approval grants future access.
4. A `stored` receipt confirms that the receiving PC saved the encrypted value. If delivery is unconfirmed, check the destination before retrying. Existing files are never replaced.

The PCs sign the offer and acceptance with their project device keys on one mutually authenticated TLS connection. Only after approval does the sender transmit the value. No secret is queued for offline delivery. Variable names and device IDs are visible to the agent. Values are limited to 16 KiB of nonempty UTF-8 text without NUL. Use a standard ASCII environment variable name up to 96 characters.

## Use the received value

The receiving app keeps a [Windows DPAPI](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) file under `%LOCALAPPDATA%\Syncworking\secrets\<folder_id>\env-<UPPERCASE_NAME>.dpapi`. Keep this directory private and outside synchronized folders. Programs running as this Windows user can decrypt the file. Receiving a secret does not change login settings, run a command or start an application.

To use it, run the reviewed [PowerShell helper](Import-SyncWorkingSecret.ps1) from a trusted copy. Replace the example folder ID with the one shown in the dialog. Start your intended application from that same PowerShell session.

```powershell
.\docs\Import-SyncWorkingSecret.ps1 -FolderId 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-01' -Name EXAMPLE_TOKEN
```

The helper sets the variable only in that process and refuses to overwrite an existing variable. Close the terminal when finished. To rotate or remove the saved copy, delete its specific DPAPI file on the receiver. Removing a copy cannot revoke a value already delivered. Rotate the original credential at its issuer if needed.
