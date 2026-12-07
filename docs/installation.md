# Install and update Syncworking

When an AI agent is helping your team adopt Syncworking, give it the instructions for connecting the project and recording how contributors will commit their work. [Setup guide for your project](../INSTALL.README.md)

## Windows x64

1. Download the `.msi` installer for the release you want. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
2. Run the installer. It installs Syncworking and Syncthing 2.x for your Windows account using standard user permissions.
3. Select **Launch Syncworking** when setup finishes, or open **Syncworking** from the Start menu.

If you have a portable ZIP, extract the entire archive and run `Syncworking.exe` from the extracted folder. To uninstall the MSI version, open **Settings → Apps → Installed apps** in Windows and select Syncworking.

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
