# Install and update Syncworking

When an AI agent is helping your team adopt Syncworking, give it the instructions for connecting the project and recording how contributors will commit their work. [Setup guide for your project](../INSTALL.README.md)

## Windows x64

1. Download the `.msi` installer for the release you want. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
2. Run the installer. It installs Syncworking and Syncthing 2.x for your Windows account using standard user permissions.
3. Select **Launch Syncworking** when setup finishes, or open **Syncworking** from the Start menu.

If you have a portable ZIP, extract the entire archive and run `Syncworking.exe` from the extracted folder. To uninstall the MSI version, open **Settings → Apps → Installed apps** in Windows and select Syncworking.

### Check for updates

Open **Settings → General → Check for updates** in Syncworking. The app checks GitHub for the latest stable release when you select this button. If an update is available, review the current and new versions, then select **Confirm download**. Once the MSI has downloaded in your browser, quit Syncworking from the system tray and run the installer.

## macOS and Linux

Build the app for your platform and provide a Syncthing 2.x executable. [Build from source](build-and-release.md#build-from-source)

## Language and settings

Choose English, Korean, Japanese, or Simplified Chinese under **Settings → General → Language**. Syncworking remembers your choice between sessions.

Use **Search settings** to find an option such as your device name or Syncthing. To select a Syncthing executable yourself, open **Settings → Sync → Executable path** and select **Choose file**. Leave the field empty for automatic detection.
