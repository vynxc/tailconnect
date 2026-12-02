# Pair and share

On Linux the server unit owns the hub. Upgrade its binary and unit together; keep the existing pair-code, server.conf and agent.conf. The existing agent remains the primary peer. Its authenticated connection can be selected as `primary` or by its current display name. New identities and grants live in the hub's private systemd state directory. Back up that directory with the original pairing credential.

From the updated Tailconnect checkout, upgrade the host running each role separately. Set `role=agent` on the second Linux host. The unit restart reconnects that host and interrupts its current application sessions.

```sh
role=server
make build
sudo install -m 755 bin/tailconnect /usr/local/bin/tailconnect.new
sudo mv /usr/local/bin/tailconnect.new /usr/local/bin/tailconnect
sudo install -m 644 "deploy/systemd/tailconnect-$role.service" /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl restart "tailconnect-$role"
sudo tailconnect status --role "$role" --json
```

1. Run `sudo tailconnect status --json` on the hub. Use `sudo tailconnect peer add phone` to create a separate code. Repeating this command shows the same saved code in your terminal.
2. On Android tap **Join hub** and enter that code. Future joins can use the saved credential. **Share this Wi-Fi** enables access to TCP services on the current private Wi-Fi prefix and advertises LAN discovery. Wi-Fi changes and service restarts clear that approval. Tap **Share this Wi-Fi** to approve the new network. **Stop sharing Wi-Fi** keeps hub access available.
3. On the hub run `sudo tailconnect share --from vynxc-server --to phone --service roku --target 192.168.88.12:8060`. The source agent must allow this endpoint. A server using `--gateway-allow private` already allows private IPv4 TCP destinations. Each grant authorizes one recipient and destination. Use `--from hub` for a service running on the hub itself.
4. For a web service on a custom port add `--scheme http` or `--scheme https` when creating the share. Open the phone bookmark or use the displayed loopback port in an SSH client. It remains assigned to this grant across restarts. If the recipient reports a port conflict, repeat the same share command with `--local-port PORT` to assign another unprivileged port.
5. To share a phone Wi-Fi device with the other server, reverse the two peer names and specify the device endpoint. Update the recipient agent to a version that reads share announcements. Discovery is a separate capability from permission to connect.
6. Remove a lost phone with `sudo tailconnect peer remove phone`. This removes its credential and associated grants. Check that the original server remains connected.

With an older agent, the hub can still open services it publishes, including its approved agent-lan proxy. New recipient bookmarks need the updated client. For a foreground test use a private directory (mode 0700), `server --operator-socket DIR/control --peer-state DIR/peers.json`, and `TAILCONNECT_SOCKET=DIR/control` for local commands.
