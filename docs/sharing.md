# Invite devices and manage access

Connect both computers to the same IPv4 LAN and open Syncworking on each. On the computer marked **Manager**, start sync for the project and open the gear next to its name. Under **Project settings → Project devices**, select **Invite PC**.

## Invite with a connection code

1. On the Manager, select **Create connection code**. If the computer has several LAN addresses, choose the **Network address** the other device can reach before generating the code. Copy the code and send it to your collaborator.
2. On the other computer, select **Join with a code**, choose a local project space, paste the code, and select **Request to join**.
3. On the Manager, review the computer name, LAN address, and Syncthing device ID in the pending request. Compare the ID with the one on the joining computer, then select **Approve editing access** or **Decline**.

A code accepts a request from one device and expires after 10 minutes. The code verifies the temporary HTTPS server's certificate. The joining device receives the folder list and starts syncing files only after approval. Syncthing authenticates sync connections using the approved device certificate. Joining requires no separate user account or password.

## Invite a nearby device directly

Use versions of Syncworking that support two-digit approval codes on both computers.

1. On the Manager, under **Invite nearby devices directly**, select **Send invitation** beside the intended computer.
2. On the invited computer, select **Accept** in the notification or under **Received invitations**. Give the two-digit approval code shown on that computer to the Manager.
3. On the Manager, enter those two digits in the pending request and select **Approve editing access**. The invited computer starts syncing the project's folders.

## Device names and discovery

Open **Settings → Devices → Nearby devices** to see the names and IDs of other computers running Syncworking on the LAN. Under **My device → Set my name**, save the name you want people to see. An empty name uses the computer name.

The nearby device ID comes from a signing key in the local app settings. Syncworking remembers IDs it has seen and flags two IDs using the same name, even if the first device is offline. Two computers with the same name or a computer that regenerated its key after its settings were cleared can trigger the warning.

## Manage project access

Approval grants two-way editing access to one project. Each computer stores its approval records locally. To share another project with the same device, invite and approve it for that project too. The Manager can end future sync with a device by selecting **Revoke access** under **Project devices**. The device keeps the files it has already received.

## LAN ports

If a local firewall blocks a feature, allow its traffic on the LAN.

| Feature | Protocol and port |
| --- | --- |
| Nearby device discovery | UDP 5353 (mDNS multicast) |
| Direct invitation delivery | TCP 22256 |
| File sync | TCP 22001–22128, one port per project |
| Join requests | TCP 22257–22384, one port per project |

The Syncthing management API listens on the local computer's loopback interface.
