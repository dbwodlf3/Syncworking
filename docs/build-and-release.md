# Build and release Syncworking

## Build from source

Install Go 1.26 or later. For the desktop app, also install the Wails v3 build dependencies for your operating system. [Wails installation guide](https://v3.wails.io/getting-started/installation/)

Run the build from the repository root. The desktop executable embeds `frontend/` and `stignore.template` and registers the desktop service with Wails.

| Platform | Command |
| --- | --- |
| Windows x64 | `go build -tags production -ldflags "-H windowsgui" -o bin/Syncworking.exe .` |
| macOS | `go build -tags production -o bin/Syncworking .` |
| Linux | `go build -tags production -o bin/Syncworking .` |

The Windows x64 build embeds the taskbar icon from `rsrc_windows_amd64.syso`. After changing `frontend/icon.png`, run `go generate .` from the repository root and include the updated resource file with the logo change.

Windows releases also embed the scanned Syncthing engine so existing installations receive it with an executable update. Use the Go toolchain pinned in `go.mod` for both builds. Run `bash packaging/build-syncthing.sh windows amd64 bin/syncthing` from Git Bash, then `./packaging/windows/embed-engine.ps1 bin/syncthing` from PowerShell. Build the Windows app with `-tags production,bundledengine`.

For a local Windows preview that should later transition to an official release, set `main.releaseVersion` to the published baseline followed by `+preview`, for example `v1.0.6+preview`. An empty version keeps development builds outside the update channel.

On Linux with WebKitGTK 4.1, use `-tags production,gtk3`.

Place the Syncthing 2.x executable in a `syncthing/` directory next to the built app or put it on your `PATH`. A macOS app bundle can include it in `Syncworking.app/Contents/Resources/syncthing/`. You can also select it in **Settings → Sync → Executable path**. [Syncthing releases](https://github.com/syncthing/syncthing/releases)

### Tests

Run `node --test tests/frontend.test.mjs` with Node.js 22.7 or later to check project filtering, status, translations and control references. The browser smoke test, `node tests/desktop-ui.cjs`, uses an installed Playwright package and Chrome. It simulates the Wails bridge and exercises the four languages at the default and minimum window sizes without touching a desktop profile. Set `UI_BROWSER` to a different installed Chromium channel or `UI_SCREENSHOTS` to an output directory to save screenshots.

Run `go test -mod=readonly ./...` from the repository root. On Windows use a normal local temporary directory for `TEMP` and `TMP`. The suite exercises hard links, directory renames, loopback sockets and a helper process that restarts the test executable. To include the Syncthing integration tests, set `SYNCWORKING_TEST_SYNCTHING` to the absolute path of a Syncthing 2.x executable and run `go test -v ./...`.

To exercise registered programs on two local peers, run `go test -v -run '^TestRegisteredProgramsAcrossPeers$' ./internal/desktop` with the same Syncthing setting. Set `SYNCWORKING_TEST_BLENDER` to an installed Blender executable to render and verify a CPU frame. Set `SYNCWORKING_TEST_CYCLES_GPU` to the installed Cycles GPU backend, such as `CUDA`, to render and verify a second frame.

With the same environment, run `go test -v -run '^TestAppSessionsAcrossPeers$' ./internal/desktop` for persistent action workspaces and live Blender sessions. It submits multiple scripts, retries a submission, recovers from an error inside the scene and verifies the returned PNGs and exported scene. Set `SYNCWORKING_TEST_MCP` to the absolute path of the packaged Syncworking executable to exercise its folder MCP entry point.

### Headless Linux agents

Build the server executable with `CGO_ENABLED=0 go build -mod=readonly -tags headless -o bin/syncworking-agent .` on Linux. It uses Go and Syncthing 2.x and builds without desktop libraries. Run `CGO_ENABLED=0 go test -tags headless ./...` for the headless build. Set `SYNCWORKING_TEST_SYNCTHING` to the absolute path of a Linux Syncthing 2.x binary to exercise enrollment, two-worker sync and restart.

To build a portable release archive, run `bash packaging/linux/build-agent.sh v1.0.0 amd64 dist` or replace `amd64` with `arm64`. The script verifies the pinned upstream source, applies the dependency and file watcher patches, and scans the target Syncthing binary before packaging. For an offline build with dependencies and the scanner cached, set `SYNCTHING_SOURCE_ARCHIVE` to the official source archive and `GOVULNDB` to the file URL of a local Go vulnerability database mirror. [Linux deployment guide](linux-agents.md)

## Go package layout

| Package | Responsibility |
| --- | --- |
| Repository root | Selects the desktop or headless entry point, serves embedded frontend assets and dispatches the MCP and SSH subcommands |
| `internal/desktop` | Connects Wails and the HTTP API to project sessions, Syncthing, invitations, activity recording and device operations |
| `internal/projects` | Owns the local project catalog, space and folder names, storage paths and folder ownership checks |
| `internal/conflicts` and `internal/diff` | Find Syncthing conflict copies and validate original/copy pairs, then read and compare bounded text previews |
| `internal/agentapi` and `internal/taskmcp` | Define local API credentials, TLS and request types, and provide the folder and management MCP clients, task hooks and peer CLI |
| `internal/agentsetup` and `internal/agentworker` | Configure local clients and discover signed-in agent executables for approved work |
| `internal/handoff` and `internal/hostload` | Route jobs, stage and verify artifacts, manage persistent app sessions and sample worker capacity |
| `internal/manifest` and `internal/atomicfile` | Read and publish shared metadata and replace local files atomically |
| `internal/lan`, `internal/gitrepo` and `internal/recycle` | Discover LAN peers, exchange Git commits and move disconnected local copies to the Windows Recycle Bin |
| `internal/process` and `internal/update` | Run native processes and verify, stage and apply executable updates |

`frontend/app.js` connects navigation, project polling and user actions. Home and the sidebar share the project list model in `frontend/project.js`. The folder views, add-folder dialog and notices each own their DOM state. The activity, agent and peer message catalogs feed the shared translator in `frontend/i18n.js`. On the Go side, `activity_audit.go` consumes complete Syncthing events, `activity_publication.go` persists the signed batch and cursor, and `project_activity.go` reads the shared history. Both app sessions and batch programs use `internal/handoff/program_workspace.go` for input staging and output publication.

## Build a Windows installer

Prepare the engine first. Run `packaging/build-syncthing.sh` and `packaging/windows/embed-engine.ps1` as described under [Build from source](#build-from-source). The build script verifies the upstream archive, applies the repository’s patches, scans the resulting binary and records the source URL, toolchain version and patches in `SOURCE.txt`.

Build the Windows x64 executable with the release tag in `main.releaseVersion`. For example, this PowerShell command embeds the prepared engine and marks the executable as version `v1.0.0`.

```powershell
go build -mod=readonly -trimpath -tags production,bundledengine -ldflags "-H windowsgui -X main.releaseVersion=v1.0.0" -o bin/Syncworking.exe .
```

Copy `README.md`, `INSTALL.README.md`, `LICENSE`, `LICENSES.md` and `THIRD_PARTY_NOTICES.txt` to the package directory. When updating Go dependencies, refresh their entries in the notices file and check the license guide.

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

Pass the matching MSI version without its leading `v`. Point `-WixBin` at the WiX build tools and run the script from the repository root. [WiX Toolset 3.14.1](https://github.com/wixtoolset/wix3/releases/tag/wix3141rtm)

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
