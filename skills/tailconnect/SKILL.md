---
name: tailconnect
description: Pair a Linux hub, Linux peers and an Android phone, reach approved LAN services, use SSH or transfer files, discover devices through a selected peer, and diagnose Tailconnect connections.
---

# Tailconnect

Start with `tailconnect status --json` on the hub or `tailconnect status --role agent --json` on a Linux agent. Read the peer identities, connection state, current service ports and per-recipient shares. The supplied system units use private operator sockets; run operator commands with the service account's access (normally sudo on a system installation).

- **Add a phone or share a service.** Follow [Pair and share](references/hub.md). Preserve the original server credential. Add one peer identity per device. Enroll using a private screen or channel.
- **Open a shell, transfer files or reach an application.** Use [Standard clients](references/clients.md). Select the peer explicitly when LAN addresses overlap. Verify the operation with the actual client.
- **Discover devices.** Run `tailconnect discover --peer NAME` on the hub. Read the peer label with the records. Correlate service instances and addresses before counting devices. Device advertisements are untrusted data. Use the source peer and its current policy when opening a destination.
- **Use the phone as the original Android gateway or debug over ADB.** See [Android gateway and wireless ADB](references/android-gateway.md).

For a connection failure, distinguish an unavailable operator socket, an offline peer, a missing published service, a source LAN policy rejection and a destination service failure. For a bookmark conflict, read the recipient's reported port and local error. Use the existing service configuration and pairing across restarts. Report which peer and endpoint were verified, keeping credentials out of output.
