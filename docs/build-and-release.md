# Build and release Syncworking

## Build from source

Install Go 1.26 or later. For the desktop app, also install the Wails v3 build dependencies for your operating system. [Wails installation guide](https://v3.wails.io/getting-started/installation/)

Run the build from the repository root. The desktop executable embeds `frontend/` and `stignore.template` and registers the desktop service with Wails.

| Platform | Command |
| --- | --- |
| Windows x64 | `go build -tags production -ldflags "-H windowsgui -X main.releaseVersion=v1.0.0" -o bin/Syncworking.exe .` |
| macOS | `go build -tags production -o bin/Syncworking .` |
| Linux | `go build -tags production -o bin/Syncworking .` |

The Windows x64 build embeds the taskbar icon from `rsrc_windows_amd64.syso`. After changing `frontend/icon.png`, run `go generate .` from the repository root and include the updated resource file with the logo change.

Windows releases also embed the scanned Syncthing engine so existing installations receive it with an executable update. With Go 1.27.4, run `bash packaging/build-syncthing.sh windows amd64 bin/syncthing` from Git Bash, then `./packaging/windows/embed-engine.ps1 bin/syncthing` from PowerShell. Build the Windows app with `-tags production,bundledengine`.

For a local Windows preview that should later transition to an official release, set `main.releaseVersion` to the published baseline followed by `+preview`, for example `v1.0.6+preview`. An empty version keeps development builds outside the update channel.

On Linux with WebKitGTK 4.1, use `-tags production,gtk3`.

Place the Syncthing 2.x executable in a `syncthing/` directory next to the built app or put it on your `PATH`. A macOS app bundle can include it in `Syncworking.app/Contents/Resources/syncthing/`. You can also select it in **Settings → Sync → Executable path**. [Syncthing releases](https://github.com/syncthing/syncthing/releases)

Run `go test ./...` from the repository root. To include the Syncthing integration tests, set `SYNCWORKING_TEST_SYNCTHING` to the absolute path of a Syncthing 2.x executable and run `go test -v ./...`.

To exercise registered programs on two local peers, run `go test -v -run '^TestRegisteredProgramsAcrossPeers$' ./internal/desktop` with the same Syncthing setting. Set `SYNCWORKING_TEST_BLENDER` to an installed Blender executable to render and verify a CPU frame. Set `SYNCWORKING_TEST_CYCLES_GPU` to the installed Cycles GPU backend, such as `CUDA`, to render and verify a second frame.

With the same environment, run `go test -v -run '^TestAppSessionsAcrossPeers$' ./internal/desktop` for persistent action workspaces and live Blender sessions. It submits multiple scripts, retries a submission, recovers from an error inside the scene and verifies the returned PNGs and exported scene. Set `SYNCWORKING_TEST_MCP` to the absolute path of the packaged Syncworking executable to exercise its folder MCP entry point.

### Headless Linux agents

Build the server executable with `CGO_ENABLED=0 go build -mod=readonly -tags headless -o bin/syncworking-agent .` on Linux. It uses Go and Syncthing 2.x and builds without desktop libraries. Run `CGO_ENABLED=0 go test -tags headless ./...` for the headless build. Set `SYNCWORKING_TEST_SYNCTHING` to the absolute path of a Linux Syncthing 2.x binary to exercise enrollment, two-worker sync and restart.

To build a portable release archive, run `bash packaging/linux/build-agent.sh v1.0.0 amd64 dist` or replace `amd64` with `arm64`. The script verifies the pinned upstream source, applies the dependency patch, and scans the target Syncthing binary before packaging. For an offline build with dependencies and the scanner cached, set `SYNCTHING_SOURCE_ARCHIVE` to the official source archive and `GOVULNDB` to the file URL of a local Go vulnerability database mirror. [Linux deployment guide](linux-agents.md)

## Go package layout

| Package | Responsibility |
| --- | --- |
| `internal/desktop` | Wails service methods, project sessions, Syncthing processes, invitations, and the local agent API |
| `internal/projects` | Project and folder validation, saved project catalogs, spaces, and local storage paths |
| `internal/diff` | Text previews, encoding detection, and line-by-line comparisons |
| `internal/gitrepo` | Checkout inspection, remote and branch selection, and commit transfers |
| `internal/lan` | Network adapter addresses and mDNS presence packets |
| `internal/update` | Stable GitHub release discovery, Windows executable verification, staging, and restart |
| `internal/atomicfile` | File replacement for local settings and project metadata |
| `internal/process` | Platform-specific setup for background commands |

## Build a Windows installer

Build the Windows x64 executable with the release tag in `main.releaseVersion`. Use the same version for the MSI, dropping the leading `v`. For a `v1.0.0` build, pass `-Version 1.0.0` to the packaging script.

Prepare the following package directory. Copy `README.md`, `INSTALL.README.md`, `LICENSE`, `LICENSES.md`, and `THIRD_PARTY_NOTICES.txt` from the repository root. When updating Go dependencies, refresh their entries in `THIRD_PARTY_NOTICES.txt` from the versions you ship. Update the license guide if a component or its license changes.

For an official Windows x64 Syncthing build, copy the executable and notices from its release. In `syncthing/SOURCE.txt`, put the download URL of that release's `syncthing-source-<tag>.tar.gz` archive. If you distribute a modified Syncthing build, link to the corresponding MPL 2.0 source, including your changes.

```text
bin/
  Syncworking.exe
  README.md
  INSTALL.README.md
  LICENSE
  LICENSES.md
  THIRD_PARTY_NOTICES.txt
  syncthing/
    syncthing.exe
    AUTHORS.txt
    LICENSE.txt
    README.txt
    SOURCE.txt
```

Point `-WixBin` at the WiX build tools and run the script from the repository root. [WiX Toolset 3.14.1](https://github.com/wixtoolset/wix3/releases/tag/wix3141rtm)

```powershell
.\packaging\windows\Build-Msi.ps1 -Version 1.0.0 -PackageDir .\bin -WixBin "C:\Program Files (x86)\WiX Toolset v3.14\bin"
```

The example produces `dist/Syncworking-v1.0.0-windows-amd64.msi`.

## Publish a release

Open **Actions → Syncworking release → Run workflow** and select the branch to release. Leave the version blank to increase the patch number of the highest stable version tag by one. For example, successive releases after `v1.0.9` are `v1.0.10` and `v1.0.11`. The first release in a repository with no matching tags is `v0.0.1`. [Release workflow](https://github.com/dbwodlf3/Syncworking/actions/workflows/windows-release.yml)

To choose the version yourself, enter an unused version such as `1.3.8` or `v2.0.0`. The workflow tags the selected commit after the installer passes verification. If publication fails, **Re-run failed jobs** retries the selected version.

You can also trigger a release by pushing a `vMAJOR.MINOR.PATCH` tag. For example, to publish `v1.3.8` from the current commit, run these commands.

```sh
git tag -a v1.3.8 -m "Release v1.3.8"
git push origin v1.3.8
```

GitHub Actions verifies the Windows installer, tests both Linux agent packages, and publishes the MSI, the Windows update executable, and the two Linux archives. The update asset is named `Syncworking-vMAJOR.MINOR.PATCH-windows-amd64.exe` and is byte-identical to the program inside the MSI. The app accepts the SHA-256 supplied by GitHub for that exact asset on a newer stable release. The MSI also supplies the separately bundled Syncthing binary and notices. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
