# Build and release Syncworking

## Build from source

Install Go 1.26 or later. For the desktop app, also install the Wails v3 build dependencies for your operating system. [Wails installation guide](https://v3.wails.io/getting-started/installation/)

Run the build from the repository root. The desktop executable embeds `frontend/` and `stignore.template` and registers the desktop service with Wails.

For a synchronized checkout, check each PC's `.stignore` before the first build. Keep `/bin`, `/dist`, `/syncthing` and `/internal/desktop/engine-bundle.zip` local in this repository. Keep the checked-in icon resource shared. Save test reports in `outputs/checks/<run>/` and set `UI_SCREENSHOTS` to a fresh `outputs/qa/<run>/` directory. [Sharing selected results](projects.md#builds-tests-and-qa)

| Platform | Command |
| --- | --- |
| Windows x64 | `go build -tags production -ldflags "-H windowsgui" -o bin/Syncworking.exe .` |
| macOS | `go build -tags production -o bin/Syncworking .` |
| Linux | `go build -tags production -o bin/Syncworking .` |

The Windows x64 build embeds the taskbar icon and the program details from `rsrc_windows_amd64.syso`. After changing `frontend/icon.png` or `packaging/windows/winres.json`, run `go generate .` from the repository root and include the updated resource file with the change. The generator takes the version from `RELEASE_TAG`. Commit the file generated without that variable. The release workflow adds the version.

Windows releases also embed the scanned Syncthing engine so existing installations receive it with an executable update. Use the Go toolchain pinned in `go.mod` for both builds. Run `bash packaging/build-syncthing.sh windows amd64 bin/syncthing` from Git Bash, then `./packaging/windows/embed-engine.ps1 bin/syncthing` from PowerShell. Build the Windows app with `-tags production,bundledengine`. The app keeps the embedded engine in its installation folder, or in `%LOCALAPPDATA%\Syncworking\engine` where it cannot write there, and checks the checksum before every start. Both paths stay the same across updates because Windows Firewall ties its permission to the path.

For a local Windows preview that should later transition to an official release, set `main.releaseVersion` to the published baseline followed by `+preview`, for example `v1.0.6+preview`. An empty version keeps development builds outside the update channel.

On Linux with WebKitGTK 4.1, use `-tags production,gtk3`.

Place the Syncthing 2.x executable in a `syncthing/` directory next to the built app or put it on your `PATH`. A macOS app bundle can include it in `Syncworking.app/Contents/Resources/syncthing/`. You can also select it in **Settings → Sync → Syncthing executable**. [Syncthing releases](https://github.com/syncthing/syncthing/releases)

### Tests

Run `node --test tests/frontend.test.mjs` with Node.js 22.7 or later to check project filtering, status, translations and control references. The browser smoke test, `node tests/desktop-ui.cjs`, uses an installed Playwright package and Chrome. It simulates the Wails bridge and exercises the four languages at the default and minimum window sizes without touching a desktop profile. Set `UI_BROWSER` to a different installed Chromium channel or `UI_SCREENSHOTS` to an output directory to save screenshots.

Run `go test -mod=readonly ./...` from the repository root. On Windows use a normal local temporary directory for `TEMP` and `TMP`. The suite exercises hard links, directory renames, loopback sockets and a helper process that restarts the test executable.

To compare background work, window refreshes and long text comparisons, run the benchmarks on the same machine and drive. They use temporary projects without a running sync engine.

```sh
go test -mod=readonly -run '^$' -bench '^Benchmark(WorkRefresh|ActivityRefresh|LongComparison)$' -benchmem -benchtime=10x -count=3 ./internal/desktop ./internal/diff
```

The work fixture has four folders, 400 task reports and 4,000 history files. The activity fixture indexes 10,000 edits in 400 batches and asks for the latest six. An unchanged pass over those batches should report zero SQLite rows written. The comparison changes the first and last lines of a 4,000-line file. `B/op` measures the bytes allocated during one operation, including temporary objects.

After a change to `internal/desktop/agent-instructions.md`, add the digest that `TestReleasesRecogniseTheSections` prints to `internal/desktop/released-instructions.txt`. The app uses that list to renew the sections that nobody edited.

Tests that need another program skip themselves and name the variable that supplies it. Run `go test -v ./...` to see them.

| Variable | Value | Adds |
| --- | --- | --- |
| `SYNCWORKING_TEST_SYNCTHING` | Absolute path of a Syncthing 2.x executable | Invitations, sync, folder changes and jobs between two local peers |
| `SYNCWORKING_TEST_CODEX` | Path of the native Codex CLI | Codex reads the MCP entry that Syncworking writes |
| `SYNCWORKING_TEST_CLAUDE` | Path of the native Claude Code CLI | Claude Code registers the MCP server in a temporary profile |
| `SYNCWORKING_TEST_WASI_ESBUILD` | Path of the WASI build of the esbuild CLI | A portable TypeScript build |
| `SYNCWORKING_TEST_BLENDER` | Path of an installed Blender executable | Rendering on the CPU and live Blender sessions |
| `SYNCWORKING_TEST_CYCLES_GPU` | Cycles GPU backend, such as `CUDA` | A second frame rendered on the GPU |
| `SYNCWORKING_TEST_MCP` | Absolute path of the packaged Syncworking executable | Its folder MCP entry point |
| `SYNCWORKING_TEST_RECYCLEBIN` | `1` on an interactive Windows desktop | The real Recycle Bin |

The Windows jobs for pull requests and releases run `.github/scripts/test-windows.ps1`. It runs every package, so a new test needs no entry anywhere. A skipped test fails the job unless it names a missing variable from this list.

To exercise registered programs on two local peers, run `go test -v -run '^TestRegisteredProgramsAcrossPeers$' ./internal/desktop` with the Syncthing, Blender and GPU settings that apply.

With the same environment, run `go test -v -run '^TestAppSessionsAcrossPeers$' ./internal/desktop` for persistent action workspaces and live Blender sessions. It submits multiple scripts, retries a submission, recovers from an error inside the scene and verifies the returned PNGs and exported scene.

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
| `internal/realpath` | Finds the physical place of a path, so that links, mounted volumes and mapped drives cannot give one folder two names |
| `internal/process` and `internal/update` | Run native processes and verify, stage and apply executable updates |

`frontend/app.js` connects navigation, project polling and user actions. Home and the sidebar share the project list model in `frontend/project.js`. For both and for the project page, `frontend/project-now.js` reads what the agents do, which files changed last and what the connected devices still lack. The folder views, add-folder dialog and notices each own their DOM state. `frontend/work.js` decides which agent tasks and requests are open or need attention. The `frontend/messages*.js` catalogs feed the shared translator in `frontend/i18n.js`, and `frontend/app-errors.js` translates the errors of the app. On the Go side, `activity_audit.go` consumes complete Syncthing events, `activity_publication.go` persists the signed batch and cursor, `activity_index.go` indexes the shared history for the window and the API, and `activity_cleanup.go` deletes the history of folders that are no longer shared. Both app sessions and batch programs use `internal/handoff/program_workspace.go` for input staging and output publication.

## Build a Windows installer

Prepare the engine first. Run `packaging/build-syncthing.sh` and `packaging/windows/embed-engine.ps1` as described under [Build from source](#build-from-source). The build script verifies the upstream archive, applies the repository’s patches, scans the resulting binary and records the source URL, toolchain version and patches in `SOURCE.txt`.

Build the Windows x64 executable with the release tag in `main.releaseVersion`. For example, these PowerShell commands embed the prepared engine and mark the executable as version `v1.0.0`, also in the program details that Windows shows. The last one restores the committed resource file.

```powershell
$env:RELEASE_TAG = 'v1.0.0'
go generate .
go build -mod=readonly -trimpath -tags production,bundledengine -ldflags "-s -w -H windowsgui -X main.releaseVersion=$env:RELEASE_TAG" -o bin/Syncworking.exe .
git restore rsrc_windows_amd64.syso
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

GitHub Actions runs every Go test with the engine it built and tests both Linux agent packages. It installs the MSI over an earlier version, starts the installed app and has it open its window. Then it publishes the MSI, the Windows update executable, and the two Linux archives. The update asset is named `Syncworking-vMAJOR.MINOR.PATCH-windows-amd64.exe` and is byte-identical to the program inside the MSI. The app accepts the SHA-256 supplied by GitHub for that exact asset on a newer stable release. The MSI also supplies the separately bundled Syncthing binary and notices. [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
