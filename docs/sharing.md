# Invite devices and manage access

Connect both computers to the same IPv4 LAN and open Syncworking on each. On the computer marked **Manager**, start sync for the project and open the gear next to its name. Under **Project settings → Project devices**, select **Invite PC**.

## Invite with a connection code

1. On the Manager, expand **Invite with a connection code**. Choose the **Network address** the other device can reach and select **Create connection code**. Copy the code and send it to your collaborator.
2. On the other computer, select **Join with a code**, choose a local project space, paste the code, and select **Request to join**.
3. On the Manager, review the computer name, LAN address, and Syncthing device ID in the pending request. Compare the ID with the one on the joining computer, then select **Approve editing access** or **Decline**.

A code accepts a request from one device and expires after 10 minutes. The code verifies the temporary HTTPS server's certificate. The joining device receives the folder list and starts syncing files only after approval. Syncthing authenticates sync connections using the approved device certificate. Joining requires no separate user account or password.

If the Manager is temporarily unreachable while approval is pending, Syncworking keeps checking until the request closes. If pairing or saving the approved folders fails, Syncworking stops that session to avoid syncing unregistered paths. Check the error, resolve it and request another invitation.

Approved PCs trust each other for shared project work. A chat on either PC can use the other's available background services. Windows SSH sign-in needs approval for the receiving account, and desktop sharing needs Moonlight/Sunshine pairing. [SSH pairing](installation.md#connect-to-a-peer-over-ssh) · [Desktop sharing](agent-handoffs.md#work-in-another-pcs-desktop)

## Invite a nearby device directly

The two computers can run different Syncworking releases. Direct invitations work when both running apps advertise the invitation protocol with two-digit approval codes. This also applies to projects created with **Link existing folder**. If a PC shows **Running an older invitation protocol** after an update on Windows, exit each Syncworking instance from that PC's system tray. Open `%LOCALAPPDATA%\Programs\Syncworking\Syncworking.exe` once. The send icon appears when the running app advertises the compatible protocol.

1. On the Manager, under **Invite nearby devices directly**, select **Send invitation** beside the intended computer.
2. On the invited computer, select **Accept** in the notification or under **Received invitations**. Give the two-digit approval code shown on that computer to the Manager.
3. On the Manager, enter those two digits in the pending request and select **Approve editing access**. The invited computer starts syncing the project's folders.

The direct invitation list omits recognized members of this project and devices already awaiting a response or approval. Devices with the same display name are distinguished by their IDs. For an older member without a shared discovery ID, the Manager can recognize it after observing an unambiguous live sync connection on the LAN.

## Device names and discovery

Open **Settings → Devices → Nearby devices** to see the names and IDs of other computers running Syncworking on the LAN. Under **My device → Set my name**, save the name you want people to see. An empty name uses the computer name.

The project member list shows this name first and the Syncthing computer name alongside it when they differ. When both computers run a version with project display names, changes reach existing members the next time the project syncs. A member without a shared display name appears under its Syncthing name or short device ID.

The nearby device ID comes from a signing key in the local app settings. Syncworking remembers IDs it has seen and flags two IDs using the same name, even if the first device is offline. Two computers with the same name or a computer that regenerated its key after its settings were cleared can trigger the warning.

## Manage project access

Approval grants two-way editing access to one project. Each computer stores its approval records locally. To share another project with the same device, invite and approve it for that project too. The Manager can end future sync with a device by selecting **Revoke access** under **Project devices**. Check the device name and ID before confirming. The device keeps the files it has already received.

## LAN ports

If a local firewall blocks a feature, allow its traffic on the LAN.

| Feature | Protocol and port |
| --- | --- |
| Nearby device discovery | UDP 5353 (mDNS multicast) |
| Direct invitation delivery | TCP 22256 |
| File sync | TCP 22001–22128, one port per project |
| Join requests | TCP 22257–22384, one port per project |

The Syncthing management API listens on the local computer's loopback interface. Before sending the control key, Syncworking authenticates the HTTPS connection with the certificate from that project's local Syncthing profile.
