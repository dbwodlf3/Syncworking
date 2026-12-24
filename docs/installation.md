# Install and update Syncworking

When an AI agent is helping your team adopt Syncworking, give it the instructions for connecting the project and recording how contributors will commit their work. [Setup guide for your project](../INSTALL.README.md)

## Windows x64

1. Download the `.msi` installer for the release you want. The `.exe` beside it is the same program for updates, which the app downloads by itself. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
2. Run the installer. It installs Syncworking and Syncthing 2.x for your Windows account using standard user permissions. Under **Optional remote access tools**, select **Moonlight** to view another PC, **Sunshine** to share this PC’s screen, or **Allow SSH sign-in to this PC** to host a remote shell.
3. Click **Finish**. Syncworking opens and asks before it sets up each selected feature. Screen tools use WinGet and SSH hosting uses Windows Optional Features. Windows may request internet access and administrator approval. Later, launch Syncworking from the Start menu. Opening it again while it runs brings its window forward.

The installer has no publisher signature, so Windows may warn before it runs. Compare the SHA-256 of your download with the one that GitHub shows beside the file. If they match, choose **More info** and **Run anyway** in the warning.

```powershell
Get-FileHash .\Syncworking-v1.0.0-windows-amd64.msi
```

You can also set up the screen tools later under **Settings → Devices**. On the PC sharing its screen, **Set up Sunshine** opens the local PIN page. Create a Sunshine account there on first use. On the viewing PC, choose **Open remote screen** beside the connected project device to start pairing. [Pair the PCs](agent-handoffs.md#work-in-another-pcs-desktop)

### Connect to a peer over SSH

1. On the receiving PC, select **Allow SSH sign-in to this PC** in the installer or **Settings → Devices → Set up SSH server**. Approve the Windows administrator prompt. Syncworking installs Windows OpenSSH Server if needed, enables automatic startup and checks which IPv4 port the service is listening on. If several ports are available, setup prefers 22 and otherwise uses the lowest. It repairs a missing firewall rule even on an existing installation. A new rule limits access to the Windows OpenSSH server on that port from the local subnet on private and domain networks. Existing SSH access restrictions still apply. Windows manages the accounts and authorized keys. [Microsoft OpenSSH setup](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse)
2. On the PC that connects, select **Open remote shell → Request connection** beside the device. This creates a key for the connection. To use a key that the receiving account already accepts, select **Choose existing public key** instead. If Windows has no OpenSSH client yet, Syncworking installs it first.
3. On the receiving PC, select **Review SSH request** at the top of the window and check the Windows account and the device ID. The requesting PC shows its own ID on the page of the same project, under **Project devices → This PC → Device ID**. If its version does not show that yet, update Syncworking there first.
   - On a standard account, **Allow SSH sign-in** registers the key. If the SSH server is not set up yet, this sets it up first.
   - On an administrator account, select **Set up SSH server** if the review shows this button. Windows protects the list of keys and Syncworking does not change it. The review then shows a command. Run it in a PowerShell opened as administrator, unless the key is registered already. Then select **Pair with an already registered key**. Windows may ask for approval to read the list. For a custom key store, use a native SSH terminal with your account's configuration. [Windows SSH key management](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_keymanagement)
4. When **SSH sign-in verified** appears, the terminal, agent and **Copy SSH command** use the approved host key, account and identity at the live LAN address. A changed host key blocks login until the receiver approves a new pairing. The account and folder paths are encrypted for the requesting device. Its private keys stay on that PC.

From a PowerShell session in a registered shared folder, you or an agent can use the installed executable directly. With the usual per-user install, use the following commands. The first line keeps device names in other languages readable. Substitute the device name from the list.

```powershell
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$syncworking = Join-Path $env:LOCALAPPDATA 'Programs\Syncworking\Syncworking.exe'
& $syncworking ssh list | Out-Host
& $syncworking ssh git-status 'Device name' | Out-Host
```

`git-status` requests first-time pairing, waits up to two minutes for approval and prints the remote Git output. After it finishes, `$LASTEXITCODE` holds the exit code. A synchronized folder can lack its own Git checkout. If the exit code is 128, read Git’s diagnostic on the requesting PC. [Git on each PC](git.md#why-each-pc-keeps-its-own-git)

Use `ssh check 'Device name'` to read both the service `status` and the `login` result. `ssh request 'Device name'` only asks for an approval.

| Result | Next step |
| --- | --- |
| The device is missing from `ssh list` | Open the same project on both PCs, start sync and check for a direct LAN connection. If two devices have the same name, select one by its full device ID. |
| `status=refused` or `status=no_ssh_banner` | No SSH server answers on this port. Run **Settings → Devices → Set up SSH server** on the receiving PC. |
| `status=timeout` or `status=unreachable` | Check the LAN connection and the firewall of the receiving PC. A public Windows network blocks the rule that Syncworking adds. |
| `login=pairing_required` | Request a connection and review the requesting device on the receiving PC. |
| `login=awaiting_approval` | Complete the existing request on the receiver. If the command timed out, run `git-status` again after approval. |
| `login=revoked` | The receiver declined the request or revoked its approval. Ask there before you request it again. |
| `login=invalid_pairing` | The files of this pairing cannot be used. Request a connection again. |
| `login=client_missing` | This PC has no OpenSSH client. Open the remote shell in Syncworking, which installs it. |
| `login=permission_denied` | The receiving account does not accept the key, or the key has a passphrase, which this check cannot ask for. If it has one, open the remote shell in Syncworking and enter it there. Agents can sign in once you add the key to the SSH agent of Windows. If it has none, request the connection again. On an administrator account, run the command that the new review shows. |
| `login=host_key_mismatch` | Confirm the receiver’s identity and review a new pairing there. |
| `login=login_failed` | The sign-in ended for another reason. Open the remote shell to read its message. |
| `login=not_checked` | The server did not answer, so its `status` tells what to do. |
| `login=authenticated` | Open the terminal or run the folder Git check using the verified account and key. |

For older hosts, choose **Enter the account and port** to connect with native SSH host-key verification. Change the profile of a public Windows network only if you trust the LAN.

Use **Manage → Revoke SSH pairing** beside a device on the receiving PC to disable the key that Syncworking registered for it. Disconnecting the project, revoking the device's access and following another Manager do the same. Keys that you registered yourself stay valid. This includes a key added with the command for an administrator account. To withdraw it, delete the line that ends in `Syncworking-` followed by a project and device ID from `%ProgramData%\ssh\administrators_authorized_keys`. SSH sessions that are already open continue.

The SSH server also accepts the passwords of this PC's Windows accounts unless you turn that off. [Limit or turn off SSH sign-in](sharing.md#limit-or-turn-off-ssh-sign-in)

### Check for updates

The Windows x64 desktop app checks the official GitHub release on startup and every six hours, including while running in the system tray. It downloads the release executable and verifies its size and SHA-256 against the release metadata. After a failure it tries again in five minutes, then at growing intervals. You can also select **Settings → General → Check for updates**.

A PC that joined another PC's project restarts into the new version by itself, one minute after announcing it. **Postpone for 6 hours** delays this version on this computer. A PC that manages all of its projects waits until you select **Restart to apply**.

The automatic restart waits while one of these applies.

- This PC runs a program, an app session or a review for another PC. It takes on no new work from others until the restart, unless a point below says otherwise.
- A [command](peer-commands.md) of another PC has not ended here, its results are still on their way there, or a window asks whether it may run. A command that this PC has started elsewhere counts until an agent has read its result, but at most until ten minutes after the wait for its files is over. Other PCs can still use this one meanwhile.
- A remote screen opened on this PC is in use. Other PCs can still use this one meanwhile. Syncworking cannot tell when another PC is viewing this one, so postpone the update for such a session.
- An optional tool is being installed or set up.
- Git commits are being pulled or pushed.
- A request to join a project or to send a secret waits for an answer.
- A project is about to [connect to the PC that invited this one](sharing.md#continue-when-the-manager-leaves), but the check for deleted items has not ended or asks what to do. Other PCs can still use this one meanwhile.
- The open window has text that is not saved yet. Other PCs can still use this one meanwhile.

**Restart to apply** works at any time and asks first if it would interrupt one of these.

After the restart, Syncworking reopens the projects that were syncing, using their saved device identities and folders. After an automatic restart, a window that was hidden in the tray stays there. The local task receiver resumes checking unfinished reports, including requests queued before the update. If you allow AI reviews in the background, unattended completion checks use a signed-in Claude Code or Codex CLI and the evidence available on the originating PC. [Automatic task verification](../INSTALL.README.md#what-each-agent-reports)

If the new version was not installed, for example because security software blocked it, Syncworking says so. An automatic restart is repeated after 30 minutes, 6 hours and 24 hours. After that the restart is up to you.

**Update with the installer.** Run the current MSI over the installed version if an update does not install or your version is too old to find one. Quit Syncworking in the menu of its tray icon first. If version 1.0.13 or earlier was ended by force instead, its sync engine can still run and hold the LAN port of the project. Restart the PC in that case. Registered projects and device identities are kept. Sync does not start by itself after such an update. **Home** offers to start the projects that are stopped. Windows shows the version of the last MSI under **Installed apps**. **Settings → General** shows the version that is running.

### Uninstall

Uninstalling removes the program, its Syncthing, the Start menu shortcut and the entry that starts Syncworking with Windows. Withdraw the access you gave to other PCs first. Afterwards you would have to do it by hand.

1. Open the settings of each project and select **Disconnect project**. This also disables the SSH keys that Syncworking registered for the project's devices and takes its entries out of the settings of Codex and Claude Code. Your files stay. [Disconnect a project](projects.md#disconnect-a-project-or-clean-up-its-local-copy)
2. Wait a few seconds for the client settings, then select **Quit and stop sync** in the menu of the tray icon.
3. In Windows, open **Settings → Apps → Installed apps** and uninstall Syncworking.

The following stays on the PC. Remove what you no longer need.

| What stays | Where to find it |
| --- | --- |
| Project files | Linked folders and, by default, `Syncworking` in your home directory |
| Device identities, project registrations, settings and logs | `%APPDATA%\Syncworking` and `%APPDATA%\Syncworking.exe` |
| Secrets received from other PCs | `%LOCALAPPDATA%\Syncworking\secrets`. Programs running under your Windows account can still read them. |
| Start with Windows | If **Installed apps** showed version 1.0.15 or earlier, the entry that this setting made. It now points to a missing program. Turn the setting off before you uninstall, or delete the value `Syncworking` in the registry under `HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run`. |
| SSH sign-in to this PC | If you set up the SSH server, it still starts with Windows and the firewall rule `Syncworking-OpenSSH-In-TCP` still allows connections. Keys that you authorized outside Syncworking stay valid. |
| Settings of AI clients | The `syncworking` MCP servers and task hooks that you added yourself, and those of projects that you did not disconnect. They now point to a missing program. [Where to remove them](../INSTALL.README.md#disconnect-a-client) |
| Moonlight and Sunshine | Their own entries under **Installed apps** |

If nothing else needs SSH sign-in to this PC, turn it off. [Limit or turn off SSH sign-in](sharing.md#limit-or-turn-off-ssh-sign-in)

If Syncworking is already gone, open `.ssh\authorized_keys` in your home directory and delete the lines that end in `Syncworking-` followed by a project and device ID.

## macOS and Linux

For a Linux VM, server or container, use the amd64 or arm64 headless agent package and enroll it with a Manager connection code. [Linux agent setup](linux-agents.md)

Releases contain no desktop app for macOS or Linux. Build it for your platform and provide a Syncthing 2.x executable. [Build from source](build-and-release.md#build-from-source)

## Language and settings

Syncworking starts in the language of the operating system if it supports it, and otherwise in English. To choose English, Korean, Japanese or Simplified Chinese yourself, select **Settings** at the bottom left. The language is the first setting. Syncworking remembers your choice between sessions.

On Windows, **Settings → General → Start with Windows** starts Syncworking when you sign in and continues to sync the projects that were syncing before. It is off until you turn it on. You can also switch it off in Windows under **Settings → Apps → Startup**. [Sync after a restart](projects.md#work-offline-or-switch-projects)

Use **Search settings** to find an option such as your device name or Syncthing. To select a Syncthing executable yourself, open **Settings → Sync → Syncthing executable** and select **Choose file**. Choose an installation outside every shared project folder. Leave the field empty for automatic detection.
