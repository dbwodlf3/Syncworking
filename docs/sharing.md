# Invite devices and manage access

Connect both computers to the same IPv4 LAN and open Syncworking on each. On the computer marked **Manager**, open the project and select **Start sync**. The ways to invite a PC are under **Project devices**. If they are not shown, select **Invite PC** there.

Invitations and requests from other PCs appear at the top of every page. If the window is closed or behind others, its taskbar button flashes.

## Invite a nearby device directly

1. On the Manager, select **Send invitation** beside the intended computer.
2. On the invited computer, select **Review invitation**. Check who sent it and where the files will be saved, then select **Accept invitation**. Give the two digits that appear there to the Manager.
3. On the Manager, select **Review request**, enter the two digits and select **Approve access**. The invited computer starts syncing the project's folders.

An invitation is open for about 10 minutes. The approval has to follow in that time too. Until the invitation is answered, the Manager can cancel it and cannot invite another PC to this project. The project page also shows if it was declined or has expired.

The list contains the PCs on this LAN that do not take part in the project yet. Devices with the same name are told apart by their IDs. A member that runs an older version can appear there until it has connected once. To invite a member again that removed the project or can no longer connect, select **Invite again** in its row. If it only stopped the project, accepting the invitation starts it again without another approval.

The two computers can run different Syncworking releases. If a PC is listed as running an earlier version after its update, a program from before the update is still open there. Select **Quit** in the menu of its tray icon and open Syncworking again.

A PC cannot send or receive direct invitations while another program or another signed-in Windows account uses its TCP port 22256. Syncworking tries to open the port again every few seconds. Connection codes work without it.

## Invite with a connection code

1. On the Manager, choose the **Network address** that the other device can reach under **Invite with a connection code** and select **Create connection code**. Copy the code and send it to your collaborator.
2. On the other computer, select **Join with a code**, paste the code and select **Request to join**. If that PC has more than one project space, choose the one for the project first.
3. On the Manager, select **Review request**. Enter the first seven characters of the device ID that the joining computer shows, then select **Approve access**. To refuse, select **Decline**.

A code accepts a request from one device and expires after 10 minutes. The code verifies the temporary HTTPS server's certificate. The joining device receives the folder list and starts syncing files only after approval. Syncthing authenticates sync connections using the approved device certificate. Joining requires no separate user account or password.

If the Manager is temporarily unreachable while approval is pending, Syncworking keeps checking until the request closes. If pairing or saving the approved folders fails, Syncworking stops that session to avoid syncing unregistered paths. Check the error, resolve it and request another invitation.

A PC that still has the project can use another invitation, for example after its access was revoked. Syncworking recognizes the project and keeps its folders where they are, including folders added or unshared meanwhile. Unless the two PCs are connected already, the app window asks for a confirmation first. Edits and deletions made on either side in the meantime are applied to both, so copy any files that you do not want to lose from these folders before you confirm. If the PC needs a new approval and items were deleted on it, you also decide whether the other PCs lose them. [Reconnect with existing folders](#continue-when-the-manager-leaves)

Approved PCs trust each other for shared project work. A chat on either PC can use the other's available background services. Running commands on a Windows PC needs the approval of the person there, Windows SSH sign-in needs approval for the receiving account, and desktop sharing needs Moonlight/Sunshine pairing. [Commands on another PC](peer-commands.md) · [SSH pairing](installation.md#connect-to-a-peer-over-ssh) · [Desktop sharing](agent-handoffs.md#work-in-another-pcs-desktop)

## Device names and discovery

Open **Settings → Devices → Nearby devices** to see the names and IDs of other computers running Syncworking on the LAN. Under **My device**, enter the name you want people to see and select **Save**. An empty name uses the computer name.

The project page shows this name first and the Syncthing computer name alongside it when they differ. When both computers run a version with project display names, changes reach existing members the next time the project syncs. A member without a shared display name appears under its Syncthing name or short device ID.

The nearby device ID comes from a signing key in the local app settings. Syncworking remembers up to 256 devices that it has seen in the last 90 days and marks one that uses the name of another, even if the other is offline. Two computers with the same name cause this mark too, and so does a computer whose settings were cleared, for example by reinstalling Windows. Compare the ID with the one under **Settings → Devices → My device** on that computer, then select **I checked this device** to remove the mark. A confirmed device that takes another name is checked again.

## Manage project access

Approval grants two-way editing access to one project. Each computer stores its approval records locally. To share another project with the same device, invite and approve it for that project too. The Manager can end future sync with a device by selecting **Manage → Revoke access** beside it. Check the device name and ID before confirming. The device keeps the files it has already received. If it could sign in to the Manager over SSH, the key that Syncworking added for it stops working. A key that you added yourself or with the command for an administrator account stays until you delete its line from the key list.

## Continue when the Manager leaves

The other devices exchange their edits through the Manager. If the Manager disconnects the project or stays off, each remaining PC keeps its files, but they no longer sync with each other. One of them can take over.

1. Update Syncworking on every PC that will continue. An older version cannot reconnect its existing folders and receives a second copy instead. If a PC already has two copies of the project, stop the one you no longer use.
2. Choose the PC with the most complete files and open the project there with sync running. When the Manager has been unreachable for 15 seconds, **Project devices** shows **Make this PC the Manager**. Select it, read the effect and confirm. The PC keeps its folders, files and device ID.
3. Invite each of the other PCs from the new Manager, directly or with a connection code. When a PC accepts, Syncworking recognizes the project and offers **Reconnect with existing folders**. Compare the name and ID of the inviting PC, confirm, then approve the request on the new Manager.

Syncworking combines the changes that both sides made in the meantime. If both edited the same file, you may find a conflict copy. A file that was deleted while one of the PCs was away can come back from that PC. A PC follows another Manager only while its own is not connected.

A PC that follows another Manager ends the access of the previous one. If that Manager could sign in to the PC over SSH, the key that Syncworking added for it stops working. A key that you added yourself or with the command for an administrator account stays until you delete its line from the key list.

Before it connects, Syncworking looks for items that were deleted or moved on the reconnecting PC, although the inviting PC still has them or the previous Manager last had them. If it finds any, the project page shows **Check before connecting** with their number in each folder and waits. **Delete them and connect** also removes these items from the other PCs. If you still need them, select **Keep them and disconnect**. This disconnects the project on that PC. When it joins with a new invitation, it receives every file in a new folder. If the inviting PC runs an earlier version, the number is an estimate that can include older deletions.

Until you answer, the previous Manager can still connect, unless it sent the invitation itself. If it connects first, the request ends, and these items are deleted on the other PCs too. The same applies after you select **Cancel request**.

**Make this PC the Manager** estimates the number of items deleted or moved on this PC from what the other PCs last reported, because they will also be deleted on the PCs you invite again. It names folders that can hold more of them, for example because their drive is unplugged or a scan is still running.

Once a PC that is already listed under **Project devices** has your request, the two PCs connect only through that request. If you cancel it, or it is declined or expires, the list shows **Needs a new invitation** beside the device. The two PCs then stay apart until a new invitation between them is approved.

To bring the former Manager back as a regular device, disconnect the project there if it still has it. Then invite it like any other PC. It receives the project in a new folder. Its previous folder stays where it was, so copy over anything that exists only there. Its earlier device stays in the list, marked **Joined again as a new device** while the PC is connected, until you select **Manage → Revoke access** beside it.

A PC cannot tell whether its Manager left the project, is switched off or revoked its access. If the former Manager was only switched off, it reconnects to the PC that took over and the project has two Managers. The same happens if you invite it while it still has the project. Each one invites and revokes devices separately. A device admitted by both keeps syncing until both revoke it. To end the former Manager's access, select **Manage → Revoke access** beside it.

If the Manager is the same but its LAN address changed, send a new invitation from it. The other PCs reconnect with their existing folders.

## LAN ports

If a local firewall blocks a feature, allow its traffic on the LAN.

| Feature | Protocol and port |
| --- | --- |
| Nearby device discovery, also for secret transfers and commands | UDP 5353 (mDNS multicast) |
| Direct invitations, [secret transfers](peer-secrets.md) and [commands on another PC](peer-commands.md) | TCP 22256 |
| File sync | TCP 22001–22128, one port per project |
| Join requests | TCP 22257–22384, one port per project |
| [Remote shell](installation.md#connect-to-a-peer-over-ssh) | The port of Windows OpenSSH Server, normally TCP 22 |
| [Desktop sharing](agent-handoffs.md#work-in-another-pcs-desktop) | The ports of Sunshine |

The Syncthing management API listens on the local computer's loopback interface and accepts only the control key, which stays in the project's local Syncthing profile. Syncthing's own web page asks for a password that nobody has, so other accounts on the computer cannot use it either. Before sending the key, Syncworking authenticates the HTTPS connection with the certificate from that profile.

## Limit or turn off SSH sign-in

**Set up SSH server**, like the SSH option of the installer, starts Windows OpenSSH Server now and whenever Windows starts. Syncworking pairs PCs with keys, but the default Windows configuration also accepts the passwords of this PC's Windows accounts over the network. The server stays on after you disconnect a project or uninstall Syncworking.

To accept keys only, open `%ProgramData%\ssh\sshd_config` as an administrator, change the line `#PasswordAuthentication yes` to `PasswordAuthentication no`, and restart the `sshd` service. To turn the server off, run these commands in PowerShell as an administrator.

```powershell
Stop-Service sshd
Set-Service sshd -StartupType Disabled
Remove-NetFirewallRule -Name Syncworking-OpenSSH-In-TCP
```

The last command reports an error if the firewall already allowed SSH before the setup. Syncworking added no rule in that case.
