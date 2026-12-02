# Use standard clients

For an SSH daemon behind a peer called lab, add a host alias to your user SSH configuration. Use an operator command with permission to the local hub socket. In the example, sudo must already be available noninteractively for the caller.

```sshconfig
Host lab-nas
    HostName 192.168.1.20
    User admin
    HostKeyAlias lab-nas
    ProxyCommand sudo -n /usr/local/bin/tailconnect connect --peer lab %h %p
```

Use `ssh lab-nas`, `sftp lab-nas`, `scp report.txt lab-nas:incoming/`, or `rsync -av ./data/ lab-nas:data/`. Git can use the same SSH alias. Check the host key normally. SSH credentials and server pairing credentials serve different purposes.

For a web or database client run `sudo tailconnect forward --peer lab 192.168.1.20 5432`. Use the printed loopback endpoint in the client. To keep a chosen port, pass `--listen 127.0.0.1:15432` before the destination. Stop the foreground command to close the listener. A named published service can replace the host and port. On a recipient Linux agent, use `--role agent` and the assigned share name, or use `--peer SOURCE IP PORT` for an explicitly shared endpoint.

For passive FTP/FTPS, read the selected peer's live agent-lan service port from status. Send both the control and passive data connections through SOCKS. A grant for the FTP control port alone does not cover the passive data range. A single-host rule such as `--gateway-allow 192.168.1.20:*` covers both.

```bash
curl --noproxy '' --socks5 127.0.0.1:1081 --ftp-pasv --ssl-reqd \
  --user operator --cacert server-ca.pem ftp://192.168.1.20/incoming/
```

Use the real proxy port and a certificate matching the server identity. For plain passive FTP omit the TLS options. Test a listing and a byte-identical upload/download using a disposable file.
