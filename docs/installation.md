# Install and update Syncworking

When an AI agent is helping your team adopt Syncworking, give it the instructions for connecting the project and recording how contributors will commit their work. [Setup guide for your project](../INSTALL.README.md)

## Windows x64

1. Download the `.msi` installer for the release you want. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
2. Run the installer. It installs Syncworking and Syncthing 2.x for your Windows account using standard user permissions. Under **Optional remote access tools**, select **Moonlight** to view another PC, **Sunshine** to share this PC’s screen, or **Allow SSH sign-in to this PC** to host a remote shell.
3. Click **Finish**. Syncworking opens to set up the selected features. Screen tools use WinGet and SSH hosting uses Windows Optional Features. Windows may request internet access and administrator approval. If you skipped optional setup, you can launch Syncworking from the Start menu.

You can also set up the screen tools later under **Settings → Devices**. On the PC sharing its screen, **Set up Sunshine** opens the local PIN page. Create a Sunshine account there on first use. On the viewing PC, choose **Open remote screen** beside the connected project device to start pairing. [Pair the PCs](agent-handoffs.md#work-in-another-pcs-desktop)

If you have a portable ZIP, extract the entire archive and run `Syncworking.exe` from the extracted folder. To uninstall the MSI version, open **Settings → Apps → Installed apps** in Windows and select Syncworking.

### Connect to a peer over SSH

1. On the receiving PC, select **Allow SSH sign-in to this PC** in the installer or **Settings → Devices → Set up SSH server**. Approve the Windows administrator prompt. Syncworking installs Windows OpenSSH Server if needed, enables automatic startup and checks which IPv4 port the service is listening on. If several ports are available, setup prefers 22 and otherwise uses the lowest. It repairs a missing firewall rule even on an existing installation. A new rule limits access to the Windows OpenSSH server on that port from the local subnet on private and domain networks. Existing SSH access restrictions still apply. Windows manages the accounts and authorized keys. [Microsoft OpenSSH setup](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse)
2. Select **Open remote shell → Request connection** beside the connected device. In the receiving PC's project device list, open **Review SSH request**. The receiving user approves access to the Windows account shown. Approval can also start server setup if you skipped the installer option.
3. For a standard Windows account, **Allow SSH sign-in for this device** registers the dedicated public key. **Pair an already authorized key** checks the receiving account's standard Windows OpenSSH key list. This check also applies when you select an **existing public key** on the requesting PC. Windows may request approval to read its protected administrator key list. For a custom key store, use a native SSH terminal with your account's configuration. [Windows SSH key management](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_keymanagement)
4. When **SSH sign-in verified** appears, the terminal, agent and **Copy SSH command** use the approved host key, account and identity at the live LAN address. A changed host key blocks login until the receiver approves a new pairing. The account and folder paths are encrypted for the requesting device. Its private keys stay on that PC.

From a PowerShell session in a registered shared folder, an agent can use the installed executable directly. With the usual per-user install, use the following commands. Substitute the device name from the list.

```powershell
$syncworking = Join-Path $env:LOCALAPPDATA 'Programs\Syncworking\Syncworking.exe'
& $syncworking ssh list | Out-Host
& $syncworking ssh git-status 'Device name' | Out-Host
```

`git-status` requests first-time pairing, waits up to two minutes for approval and prints the remote Git output. After it finishes, `$LASTEXITCODE` holds the exit code. A synchronized folder can lack its own Git checkout. If the exit code is 128, read Git’s diagnostic on the requesting PC. [Git on each PC](git.md#why-each-pc-keeps-its-own-git)

Use `ssh check 'Device name'` to read both the service `status` and the `login` result.

| Result | Next step |
| --- | --- |
| The device is missing from `ssh list` | Open the same project on both PCs, start sync and check for a direct LAN connection. If two devices have the same name, select one by its full device ID. |
| `status=ready`, `login=pairing_required` | The server answered. Request a connection and review the requesting device on the receiving PC. |
| `login=awaiting_approval` | Complete the existing request on the receiver. If the command timed out, run `git-status` again after approval. |
| `login=host_key_mismatch` | Confirm the receiver’s identity and review a new pairing there. |
| `login=authenticated` | Open the terminal or run the folder Git check using the verified account and key. |

Older hosts can use **Manual connection settings** with native SSH host-key verification. A service timeout on a public Windows network can indicate a firewall profile restriction. Change the network profile only if the LAN is trusted.

Use **Revoke SSH pairing** beside a device on the receiving PC to disable login keys created for that pairing. Removing the project on this PC or revoking its guest also withdraws the corresponding local pairings. Existing Windows-authorized keys remain under the account owner's control. Windows manages any SSH sessions already open.

### Check for updates

The Windows x64 desktop app checks the official GitHub release on startup and every six hours, including while running in the system tray. It downloads the release executable and verifies its size and SHA-256 against the release metadata. Network failures are retried after five minutes. You can also select **Settings → General → Check for updates**.

On a PC with an approved guest project, a prepared update gets a one-minute grace period and then applies automatically. An outstanding project admission postpones the restart. **Postpone for 6 hours** delays this version on this computer. A PC with only host projects can use **Restart to apply** whenever convenient.

After the restart, Syncworking reopens the projects that were syncing, using their saved device identities and folders. The local task receiver resumes checking unfinished reports, including requests queued before the update. With `SYNCWORKING_ALLOW_MODEL_REVIEW=1` set before launch, unattended completion checks use a signed-in Claude Code or Codex CLI and the evidence available on the originating PC. [Automatic task verification](../INSTALL.README.md#what-each-agent-reports)

**First transition on existing installations.** Once a newer stable release is published, v1.0.6 downloads it and offers **Restart to apply**. Select that once on each PC running that version. Versions through v1.0.1 and older unversioned development builds need a one-time installation of an update-capable build. Existing project registrations and device identities are reused. A preview marked `vMAJOR.MINOR.PATCH+preview` accepts official stable releases newer than the version preceding `+preview`.

## macOS and Linux

For a Linux VM, server or container, use the amd64 or arm64 headless agent package and enroll it with a Manager connection code. [Linux agent setup](linux-agents.md)

Build the app for your platform and provide a Syncthing 2.x executable. [Build from source](build-and-release.md#build-from-source)

## Language and settings

Choose English, Korean, Japanese, or Simplified Chinese under **Settings → General → Language**. Syncworking remembers your choice between sessions.

Use **Search settings** to find an option such as your device name or Syncthing. To select a Syncthing executable yourself, open **Settings → Sync → Executable path** and select **Choose file**. Choose an installation outside every shared project folder. Leave the field empty for automatic detection.
