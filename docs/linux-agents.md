# Run Linux agents on a private network

Run one Syncworking agent per project workspace on a Linux VM or container. Each agent runs in the foreground, supervises Syncthing and gives local tools a directory of ordinary project files. The amd64 and arm64 agent archives bundle Syncthing 2.x. The agent runs without a display, GTK or WebKit.

## Install for the workload account

Choose the `Syncworking-agent-<version>-linux-amd64.tar.gz` or `linux-arm64.tar.gz` archive for the machine. From the directory containing the download, replace the example version and architecture with the archive you have. Run these commands as the account that will edit the project files.

```sh
archive=Syncworking-agent-v1.0.0-linux-amd64.tar.gz
agent_dir="$HOME/.local/lib/syncworking-agent"
install -d "$agent_dir" "$HOME/.config/systemd/user"
tar -xzf "$archive" --strip-components=1 -C "$agent_dir"
install -m 644 "$agent_dir/syncworking-agent@.service" "$HOME/.config/systemd/user/"
install -d -m 700 "$HOME/.config/syncworking-agent"
systemctl --user daemon-reload
systemctl --user enable --now syncworking-agent@22001.service
journalctl --user -u syncworking-agent@22001.service -f
```

The instance number is its stable TCP sync port. For a second independent agent on the same VM, start `syncworking-agent@22002.service`. To run user services from boot, an administrator can run `loginctl enable-linger <workload-account>`.

## Enroll each agent once

1. Start the project on its Syncworking Manager. If the project page does not show **Invite with a connection code** under **Project devices**, select **Invite PC** there. Choose the Manager's reachable private IPv4 address and select **Create connection code**.
2. Deliver the code through your provisioning system as `~/.config/syncworking-agent/22001.code` for the intended instance. Make the file readable only by the workload account and write or rename it into place when complete. A fresh service waits for its file.
3. On the Manager, select **Review request**, enter the first seven characters of the device ID in the instance journal and select **Approve access**. The journal prints the local project folder paths. Point the AI workload at the folder it should edit.
4. Remove the code file after approval. Keep `~/.local/state/syncworking-agent/22001` and `~/Syncworking/22001` on persistent storage. The service reopens its project and reconnects with the same device ID on subsequent starts.

You can provision and start all instances together. The Manager handles one ten-minute, single-device invitation per project at a time. Wait for one agent to receive its project before creating the next code for that project. After enrollment, all approved agents can sync concurrently. Fresh instances need their own state directories on first boot. Copying a running agent's state into a VM image would duplicate its device certificate.

## Update an agent

Agents do not update themselves. Download the archive of the new release for the machine and run these commands as the account that runs the agent.

```sh
archive=Syncworking-agent-v1.0.1-linux-amd64.tar.gz
agent_dir="$HOME/.local/lib/syncworking-agent"
systemctl --user stop syncworking-agent@22001.service
tar -xzf "$archive" --strip-components=1 -C "$agent_dir"
install -m 644 "$agent_dir/syncworking-agent@.service" "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user start syncworking-agent@22001.service
"$agent_dir/syncworking-agent" -version
```

All instances run the same program, so name each of them in the `stop` and `start` commands. The archive also replaces the bundled Syncthing. Each instance keeps its device identity and project in `~/.local/state/syncworking-agent` and its files in `~/Syncworking`, so it needs no new code or approval. Overrides made with `systemctl --user edit` stay in effect.

For a container, build the image with the new archive and mount the same state and workspace directories.

## Move an agent to another Manager

If [another PC takes over](sharing.md#continue-when-the-manager-leaves), create a connection code there, save it as the instance's `.code` file and restart the service. On the new Manager, select **Review request**, enter the first seven characters of the device ID in the instance journal and select **Approve access**. The agent keeps its device ID and folders and ends the previous Manager's access. After its access was revoked, an agent returns the same way with a new code from its Manager.

The agent stays with its current Manager while that one is connected, and when the code is declined, expires or belongs to another project. It also stays if items were deleted in its workspace that the new Manager still has or the current one last had, because connecting would delete them everywhere. The journal reports the reason and the number of items. Update the new Manager first, because an earlier version cannot tell which files it has and the number then includes older deletions. If a disconnected agent has sent the request to its own Manager, the two stay apart until this or a later code connects them. To receive every file again, enroll a fresh instance with new state and workspace directories.

An agent cannot become the Manager. If only agents remain, copy the project folder from one of them to a desktop PC, create a project from it and enroll fresh instances.

## Restart sync of a folder without its marker

Each project folder has a `.stfolder` directory that marks it for sync. If the marker is gone, the agent stops sync of the folder, because other files can be missing too, for example after a volume was replaced. Compare the folder with another device before you create an empty `.stfolder` directory in it. The agent then deletes every file that is missing there on all devices. To receive the files again instead, enroll a fresh instance with new state and workspace directories.

## Private network rules

Use private IPv4 routes between the Manager and the workers. Keep the chosen IPs and sync ports stable across restarts. Limit inbound rules to the participating instances or their security groups.

| Destination | TCP port | Used for |
| --- | --- | --- |
| Manager | Project sync port, normally 22001 for the first project | Ongoing file sync |
| Manager | Project sync port + 256, normally 22257 | Initial invitation and approval |
| Each worker | Its instance port, e.g. 22001 | Ongoing file sync |

The Manager's project sync ports range from 22001 to 22128. Code-based enrollment uses direct unicast connections and needs no multicast discovery or public relay. Syncthing's management listener binds to an ephemeral loopback port on each worker. Files travel between each worker and the Manager, so the Manager's network and storage throughput matter when many workers change files at once.

## Foreground and container deployments

With a supervisor or container runtime, invoke the binary directly. Mount the instance state and workspace at stable, separate paths and make the selected sync port reachable at the worker's private address. Use a routable address per replica or preserve each instance's port through any port mapping. If the runtime limits the memory, the agent offers only what that limit leaves free. Send SIGTERM to stop cleanly.

```sh
exec "$HOME/.local/lib/syncworking-agent/syncworking-agent" \
  -state-dir /var/lib/syncworking/worker-01 \
  -workspace /srv/projects/worker-01 \
  -invite-file /run/secrets/syncworking/worker-01.code \
  -sync-port 22001 -name worker-01
```

The workload account needs write access to both directories. The invitation file is needed only for enrollment, for moving to another Manager and for returning to one that revoked the instance. The agent selects its bundled Syncthing or one on `PATH`. Use `-syncthing /absolute/path/to/syncthing` to select a specific executable. If enrollment expires or is declined, replace that instance's code with a fresh invitation and restart the service. To remove an instance from the project, revoke its device ID on the Manager and disable the unit with `systemctl --user disable --now syncworking-agent@22001.service`.

By default each instance chooses a free HTTPS port on `127.0.0.1` and records it in `<state-dir>/agent-api-port`. The same directory holds the pinned `agent-api-cert.pem`, reporting credential `agent-api-token` and project inspection credential `agent-api-management-token`. Set `-api-port 22255` for a fixed port or `-api-port 0` to disable the API, automatic client setup and the background conflict scan. [Local agent API](agent-api.md)

For the bundled systemd unit, run `systemctl --user edit syncworking-agent@22001.service` and enter this instance override. The empty `ExecStart=` clears the original command before the new one is applied.

```ini
[Service]
ExecStart=
ExecStart=%h/.local/lib/syncworking-agent/syncworking-agent -state-dir %h/.local/state/syncworking-agent/%i -workspace %h/Syncworking/%i -invite-file %h/.config/syncworking-agent/%i.code -sync-port %i -name %H-%i -api-port 22255
```

Restart that instance with `systemctl --user restart syncworking-agent@22001.service`. The existing identity and project are loaded from the same state directory.

After enrollment, the agent configures MCP and task hooks for signed-in native Codex and Claude Code clients running under the same OS account. Open a new session in the registered folder and complete the client's trust review. For manual setup, use `mcp -state-dir <absolute-instance-state-dir>` and append `-claude-project` for Claude Code. Each VM can advertise resources and receive targeted jobs in that folder. To allow background reviews through the service account's model provider, set `Environment=SYNCWORKING_ALLOW_MODEL_REVIEW=1` in the service's `[Service]` override and restart the instance. [MCP configuration](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md#connect-codex-or-claude-code-on-each-computer)
