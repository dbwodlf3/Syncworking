# Install and update Syncworking

When an AI agent is helping your team adopt Syncworking, give it the instructions for connecting the project and recording how contributors will commit their work. [Setup guide for your project](../INSTALL.README.md)

## Windows x64

1. Download the `.msi` installer for the release you want. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
2. Run the installer. It installs Syncworking and Syncthing 2.x for your Windows account using standard user permissions.
3. Select **Launch Syncworking** when setup finishes, or open **Syncworking** from the Start menu.

If you have a portable ZIP, extract the entire archive and run `Syncworking.exe` from the extracted folder. To uninstall the MSI version, open **Settings → Apps → Installed apps** in Windows and select Syncworking.

### Check for updates

The Windows desktop app checks GitHub Releases on startup and every six hours. You can also select **Settings → General → Check for updates**. It downloads the new app executable in the background and verifies its SHA-256. Keep working until you are ready, then select **Restart to apply**. Open projects reconnect after the restart. Choose **Later** to dismiss the notification and apply the prepared update from Settings when convenient.

For v1.0.1 and earlier, install the first MSI that includes in-app updates once. New installations and repairs also use the MSI, which includes Syncthing and its notices. In-app updates replace the Syncworking executable.

## macOS and Linux

For a Linux VM, server or container, use the amd64 or arm64 headless agent package and enroll it with a Manager connection code. [Linux agent setup](linux-agents.md)

Build the app for your platform and provide a Syncthing 2.x executable. [Build from source](build-and-release.md#build-from-source)

## Language and settings

Choose English, Korean, Japanese, or Simplified Chinese under **Settings → General → Language**. Syncworking remembers your choice between sessions.

Use **Search settings** to find an option such as your device name or Syncthing. To select a Syncthing executable yourself, open **Settings → Sync → Executable path** and select **Choose file**. Leave the field empty for automatic detection.
