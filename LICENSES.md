# Syncworking license guide

| Component | License | Use and distribution |
| --- | --- | --- |
| **Syncworking's own code and documentation** | [MIT](LICENSE) | You may modify the code, keep your changes private, and sell products that use it. Include the original copyright notice and MIT license text in any copy containing all or a substantial portion of the software. |
| **Syncthing** (the separate executable Syncworking uses to sync files) | [Mozilla Public License 2.0 (MPL-2.0)](https://github.com/syncthing/syncthing/blob/main/LICENSE) | You may bundle the official executable with a commercial product. Keep the original notices and tell recipients where to get the MPL-covered source code for the version you distribute. If you distribute a modified version outside your organization, that source must include your changes. |

In the Windows installation folder, `syncthing/LICENSE.txt` contains Syncthing's license and `syncthing/AUTHORS.txt` lists its authors. The link in `syncthing/SOURCE.txt` points to the source code for the bundled version.

## Other components

| License | Components |
| --- | --- |
| MIT | Wails v3, Go Common File Dialog (included in Wails), `adrg/xdg`, `go-ole/go-ole`, `mattn/go-colorable`, `mattn/go-isatty` |
| BSD-3-Clause | Go runtime and standard library, `golang.org/x/sys`, `pmezard/go-difflib` |
| BSD-2-Clause | `godbus/dbus/v5` |
| ISC | `coder/websocket`, WebView2 loader (included in Wails) |

For each component's copyright notices and license text, as well as Go's additional patent grant, see the [third-party notices](THIRD_PARTY_NOTICES.txt).
