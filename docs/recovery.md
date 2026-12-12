# Project state and recovery

Each PC keeps its own project catalog. The catalog records the project ID, role, local folder paths and changes waiting for publication. The shared manifest names folders by ID. Syncthing keeps a separate device identity and index for each local project profile.

## Folder changes

For a running project, [folder edits](../internal/desktop/project_edit.go) and [received changes](../internal/desktop/project_session.go) hold the folder ownership lock through configuration and catalog save. The file system, Syncthing and the catalog can fail independently.

| Boundary | Recovery |
| --- | --- |
| Local folder added while stopped | Save the path and pending folder ID. Publish the addition when the engine opens the project. |
| New folder received | Prefer paths already bound to that ID. Allocate a fresh directory for an unknown ID. A retry can reuse an allocation while the session still recognizes the same directory identities. |
| Folder configuration or catalog save fails | Reapply the previous folder set. Stop the engine if that also fails. |
| Publishing a local folder change fails | Restore the previous catalog entry and engine configuration. Stop if either cannot be restored. |
| Joining fails after engine setup begins | Stop the guest engine before releasing the ownership lock. The user can join again after correcting the problem. |
| Restart finds an obsolete folder ID or path | Start paused. Redirect the obsolete index to a private reset directory before dropping it, so Syncthing leaves the former path's marker alone. |

An interruption can leave directories on disk. A later session treats unregistered directories as occupied. Never infer that an existing directory is safe to share from its name alone.

The Manager checks the configured folder IDs and absolute paths, including the manifest, before submitting [one configuration update](../internal/desktop/syncthing_api.go) with both device and folder membership. If a response is lost, inspect current membership before assuming whether the change took effect.

## Session ownership

- `Desktop.mu` protects the map of sessions, reservations and errors. Take a snapshot before inspecting individual sessions. Release this mutex before waiting for an `App` lock or the file-based folder lock.
- `Desktop.sessionMu` prevents a new session from starting during an edit to a project without a session. For an existing session, release it before acquiring `App.mu`.
- `App.mu` protects admission and project state. The [desktop monitor](../internal/desktop/desktop_sessions.go) publishes a refresh outcome under this lock and checks that the session is still current. A late refresh cannot restore an error cleared by a newer stop.
- An engine exit leaves the saved project available for inspection and restart. A failed first-time admission releases its port when the final session user finishes. Registered projects keep their ports while stopped.

## Verification

Run the [test suite](build-and-release.md#tests) with a Syncthing 2.x executable for the cross-device cases. `TestDesktopProjectsAreIndependent` uses temporary projects and reassigns a disconnected path before rejoining. The normal test moves the fixture inside its temporary root. On an interactive Windows desktop, setting `SYNCWORKING_TEST_RECYCLEBIN=1` exercises the real Recycle Bin instead.

The fault tests cover catalog failure after approval, failed rollback, replacement of a pending directory, a lost engine while another project is selected, and a membership update rejected before any partial write.
