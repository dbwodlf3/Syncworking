# Build and release Syncworking

## Build from source

Install Go 1.26 or later and the Wails v3 build dependencies for your operating system. [Wails installation guide](https://v3.wails.io/getting-started/installation/)

Run the build from the repository root. The entry point in `main.go` embeds `frontend/` and `stignore.template` in the executable and registers the desktop service with Wails.

| Platform | Command |
| --- | --- |
| Windows x64 | `go build -tags production -ldflags "-H windowsgui -X main.releaseVersion=v1.0.0" -o bin/Syncworking.exe .` |
| macOS | `go build -tags production -o bin/Syncworking .` |
| Linux | `go build -tags production -o bin/Syncworking .` |

On Linux with WebKitGTK 4.1, use `-tags production,gtk3`.

Place the Syncthing 2.x executable in a `syncthing/` directory next to the built app or put it on your `PATH`. A macOS app bundle can include it in `Syncworking.app/Contents/Resources/syncthing/`. You can also select it in **Settings → Sync → Executable path**. [Syncthing releases](https://github.com/syncthing/syncthing/releases)

Run `go test ./...` from the repository root. To include the Syncthing integration tests, set `SYNCWORKING_TEST_SYNCTHING` to the absolute path of a Syncthing 2.x executable and run `go test -v ./...`.

## Go package layout

| Package | Responsibility |
| --- | --- |
| `internal/desktop` | Wails service methods, project sessions, Syncthing processes, invitations, and the local agent API |
| `internal/projects` | Project and folder validation, saved project catalogs, spaces, and local storage paths |
| `internal/diff` | Text previews, encoding detection, and line-by-line comparisons |
| `internal/gitrepo` | Checkout inspection, remote and branch selection, and commit transfers |
| `internal/lan` | Network adapter addresses and mDNS presence packets |
| `internal/update` | Release versions, GitHub update checks, and Windows installer URLs |
| `internal/atomicfile` | File replacement for local settings and project metadata |
| `internal/process` | Platform-specific setup for background commands |

## Build a Windows installer

Build the Windows x64 executable with the release tag in `main.releaseVersion`. Use the same version for the MSI, dropping the leading `v`. For a `v1.0.0` build, pass `-Version 1.0.0` to the packaging script.

Prepare the following package directory. Copy `README.md` from the repository root and use the executable and notices from the Windows x64 Syncthing release. Put that release's URL in `syncthing/SOURCE.txt`.

```text
bin/
  Syncworking.exe
  README.md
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

## Publish a Windows release

Tag a commit containing the Windows release workflow with a version in `vMAJOR.MINOR.PATCH` format. This example uses the Git remote `origin`. [Windows release workflow](../.github/workflows/windows-release.yml)

```sh
git tag -a v1.0.0 -m "Release v1.0.0"
git push origin v1.0.0
```

GitHub Actions tests the build, packages Syncthing with the app, verifies installation and removal, and attaches the Windows x64 MSI to the release for that tag. [Workflow runs](https://github.com/dbwodlf3/Syncworking/actions/workflows/windows-release.yml) · [GitHub Releases](https://github.com/dbwodlf3/Syncworking/releases)
