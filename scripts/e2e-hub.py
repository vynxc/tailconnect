"""Run an isolated, three-transport relay test against bin/tailconnect."""

import contextlib
import secrets
import json
import os
from pathlib import Path
import socket
import socketserver
import subprocess as sp
import tempfile
import threading
import time

BIN = str(Path(__file__).resolve().parents[1] / "bin/tailconnect")


def wait(check, timeout=100):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(0.3)
    raise TimeoutError(check)


def run_test(d, resources):
    env = dict(os.environ, TAILCONNECT_SOCKET=str(d / "control"))

    def process(args, name):
        log = resources.enter_context(open(d / (name + ".log"), "a"))
        p = sp.Popen(args, stdout=log, stderr=log, env=env)

        def stop():
            p.terminate()
            p.wait(timeout=10)

        resources.callback(stop)
        return p

    def cli(*args):
        return sp.check_output([BIN, *args], env=env, text=True).strip()

    def state():
        return json.loads(cli("status", "--json"))["peers"]

    legacy = os.environ.get("TAILCONNECT_LEGACY_BIN")
    hub_args = [
        BIN,
        "server",
        "--json",
        "--operator-socket",
        env["TAILCONNECT_SOCKET"],
        "--peer-state",
        str(d / "db"),
    ]
    hub = process([legacy, "server", "--json"] if legacy else hub_args, "gateway")
    wait(lambda: '"started"' in (d / "gateway.log").read_text())
    code = next(
        json.loads(l)["code"]
        for l in (d / "gateway.log").read_text().splitlines()
        if '"started"' in l
    )
    (d / "primary").write_text(code)
    ip = sp.check_output(["hostname", "-I"], text=True).split()[0]
    # SSH uses a throwaway identity, host key and server on a nonprivileged port.
    for key in ("identity", "host"):
        sp.run(
            ["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(d / key)],
            check=True,
        )
    with socket.socket() as sock:
        sock.bind((ip, 0))
        port = sock.getsockname()[1]
    config = d / "sshd"
    config.write_text(
        f"ListenAddress {ip}\nPort {port}\nHostKey {d}/host\nAuthorizedKeysFile {d}/identity.pub\nStrictModes no\nPasswordAuthentication no\nPidFile {d}/pid\nSubsystem sftp internal-sftp\n"
    )
    process(["/usr/sbin/sshd", "-D", "-e", "-f", str(config)], "sshserver")

    class AfterEOF(socketserver.StreamRequestHandler):
        def handle(self):
            self.wfile.write(self.rfile.read())

    echo = resources.enter_context(
        socketserver.ThreadingTCPServer(("127.0.0.1", 0), AfterEOF)
    )
    threading.Thread(target=echo.serve_forever, daemon=True).start()
    resources.callback(echo.shutdown)
    ftp_args = []
    if os.environ.get("TAILCONNECT_TEST_FTP"):
        from pyftpdlib.servers import FTPServer
        from pyftpdlib.handlers import TLS_FTPHandler
        from pyftpdlib.authorizers import DummyAuthorizer

        cert = d / "ftp-cert"
        key = d / "ftp-key"
        sp.run(
            [
                "openssl",
                "req",
                "-x509",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-days",
                "1",
                "-subj",
                "/CN=fixture",
                "-addext",
                f"subjectAltName=IP:{ip}",
                "-keyout",
                str(key),
                "-out",
                str(cert),
            ],
            check=True,
            stderr=sp.DEVNULL,
        )
        directory = d / "files"
        directory.mkdir()
        password = secrets.token_hex(16)

        class Handler(TLS_FTPHandler):
            pass

        Handler.certfile = str(cert)
        Handler.keyfile = str(key)
        Handler.authorizer = DummyAuthorizer()
        Handler.authorizer.add_user("fixture", password, str(directory), perm="elrw")
        ftp = FTPServer((ip, 0), Handler)
        ftp_port = ftp.socket.getsockname()[1]
        resources.callback(ftp.close_all)
        threading.Thread(target=ftp.serve_forever, daemon=True).start()
        ftp_args = ["--gateway-allow", f"{ip}:{ftp_port}"]
    process(
        [
            legacy or BIN,
            "agent",
            "--code-file",
            str(d / "primary"),
            "--name",
            "linux",
            "--gateway-allow",
            f"{ip}:{port}",
            "--expose",
            f"echo=127.0.0.1:{echo.server_address[1]}",
            *ftp_args,
        ],
        "linux",
    )
    if legacy:
        wait(lambda: '"connected":true' in (d / "gateway.log").read_text())
        hub.terminate()
        hub.wait(timeout=10)
        hub = process(hub_args + ["--code-file", str(d / "primary")], "upgraded")
        wait(lambda: Path(env["TAILCONNECT_SOCKET"]).exists())
    wait(lambda: state()["primary"]["agent"]["connected"])
    sample = os.urandom(512000)
    result = sp.run(
        [BIN, "connect", "--peer", "linux", "echo"],
        env=env,
        input=sample,
        capture_output=True,
        timeout=20,
        check=True,
    )
    assert result.stdout == sample, "half-closed connection lost data"
    fw = sp.Popen(
        [BIN, "forward", "--peer", "linux", "echo"], env=env, stdout=sp.PIPE, text=True
    )
    resources.callback(fw.terminate)
    address, number = fw.stdout.readline().strip().split(":")

    def check_forward():
        with socket.create_connection((address, int(number)), timeout=10) as conn:
            conn.sendall(sample)
            conn.shutdown(socket.SHUT_WR)
            assert conn.makefile("rb").read() == sample

    check_forward()
    (d / "known").write_text(f"test-host {(d/'host.pub').read_text()}")
    common = [
        "-o",
        "BatchMode=yes",
        "-o",
        "HostKeyAlias=test-host",
        "-o",
        f"UserKnownHostsFile={d}/known",
        "-o",
        "StrictHostKeyChecking=yes",
        "-i",
        str(d / "identity"),
    ]
    proxy = ["-o", f"ProxyCommand={BIN} connect --peer linux %h %p"]
    ssh = ["ssh", *common, *proxy, "-p", str(port), ip]
    live = sp.Popen(ssh + ["cat"], stdin=sp.PIPE, stdout=sp.PIPE, env=env)
    resources.callback(live.kill)

    def check_live():
        chunk = os.urandom(4096)
        live.stdin.write(chunk)
        live.stdin.flush()
        assert live.stdout.read(len(chunk)) == chunk

    check_live()
    (d / "phone").write_text(cli("peer", "add", "phone"))
    assert cli("peer", "add", "phone") == (d / "phone").read_text()

    def phone():
        return process(
            [
                BIN,
                "agent",
                "--operator-socket",
                str(d / "mobile.sock"),
                "--json",
                "--no-auto-adb",
                "--gateway-allow",
                f"{ip}:*",
                "--code-file",
                str(d / "phone"),
            ],
            "phone-agent",
        )

    mobile = phone()
    wait(lambda: state()["phone"]["agent"]["connected"])
    if ftp_args:

        def ftp_curl(peer):
            proxy_port = next(
                s["port"] for s in state()[peer]["services"] if s["id"] == "agent-lan"
            )
            return [
                "curl",
                "-fsS",
                "--max-time",
                "15",
                "--noproxy",
                "",
                "--socks5",
                f"127.0.0.1:{proxy_port}",
                "--user",
                "fixture:" + password,
            ]

        url = f"ftp://{ip}:{ftp_port}/"
        denied = sp.run(ftp_curl("primary") + [url], capture_output=True)
        assert (
            denied.returncode != 0
        ), "policy must also govern the passive data channel"
        for tls in ([], ["--ssl-reqd", "--cacert", str(cert)]):
            curl = ftp_curl("phone") + tls
            payload = os.urandom(32000)
            sp.run(curl + ["-T", "-", url + "blob"], input=payload, check=True)
            assert b"blob" in sp.check_output(curl + [url])
            assert sp.check_output(curl + [url + "blob"]) == payload
        assert (
            sp.run(
                ftp_curl("phone") + ["--ssl-reqd", url], capture_output=True
            ).returncode
            == 60
        )
        print(
            "Passive FTP and verified FTPS round trips passed; untrusted certificate and blocked data port rejected."
        )
    check_live()
    # No transfer grant is inherited by a newly connected recipient.
    assert not json.loads(cli("status", "--json")).get("shares")
    denied = sp.run(
        [BIN, "connect", "--socket", str(d / "mobile.sock"), ip, str(port)],
        input=b"",
        capture_output=True,
        timeout=15,
    )
    assert b"SSH-" not in denied.stdout
    cli(
        "share",
        "--from",
        "linux",
        "--to",
        "phone",
        "--service",
        "shell",
        "--target",
        f"{ip}:{port}",
    )
    local = json.loads(cli("status", "--json"))["shares"][0]["port"]

    def forwarded():
        return (
            sp.run(
                ["ssh", *common, "-p", str(local), "127.0.0.1", "true"],
                stderr=sp.DEVNULL,
                timeout=15,
            ).returncode
            == 0
        )

    wait(forwarded)
    mobile.terminate()
    mobile.wait(timeout=10)
    check_live()
    mobile = phone()
    wait(forwarded)
    active = sp.Popen(
        ["ssh", *common, "-p", str(local), "127.0.0.1", "cat"],
        stdin=sp.PIPE,
        stdout=sp.PIPE,
    )
    resources.callback(active.kill)
    active.stdin.write(b"revocation check\n")
    active.stdin.flush()
    assert active.stdout.readline() == b"revocation check\n"
    cli("peer", "remove", "phone")
    assert active.wait(timeout=15) != 0
    check_live()
    assert "phone" not in state()
    assert not forwarded()
    live.stdin.close()
    assert live.wait(timeout=15) == 0
    payload = os.urandom(64000)
    (d / "source").write_bytes(payload)
    sp.run(
        ["sftp", *common, *proxy, "-P", str(port), "-b", "-", ip],
        env=env,
        input=f"put {d}/source {d}/uploaded\nget {d}/uploaded {d}/downloaded\n",
        text=True,
        check=True,
    )
    assert (d / "downloaded").read_bytes() == payload
    print(
        "SSH survived peer enrollment, reconnect and revocation; SFTP round trip passed."
    )

    ssh_config = d / "ssh_config"
    ssh_config.write_text(
        f"Host fixture\n HostName {ip}\n Port {port}\n IdentityFile {d}/identity\n HostKeyAlias test-host\n UserKnownHostsFile {d}/known\n StrictHostKeyChecking yes\n BatchMode yes\n ProxyCommand {BIN} connect --peer linux %h %p\n"
    )
    sp.run(
        ["scp", "-F", str(ssh_config), str(d / "source"), f"fixture:{d}/scp-copy"],
        env=env,
        check=True,
    )
    assert (d / "scp-copy").read_bytes() == payload
    sp.run(
        [
            "rsync",
            "-e",
            f"ssh -F {ssh_config}",
            str(d / "source"),
            f"fixture:{d}/rsync-copy",
        ],
        env=env,
        check=True,
    )
    assert (d / "rsync-copy").read_bytes() == payload
    repo = d / "git-fixture"
    sp.run(["git", "init", "--quiet", str(repo)], check=True)
    sp.run(
        [
            "git",
            "-C",
            str(repo),
            "-c",
            "user.name=Fixture",
            "-c",
            "user.email=fixture@localhost",
            "commit",
            "-qm",
            "fixture",
            "--allow-empty",
        ],
        check=True,
    )
    ref = sp.check_output(
        ["git", "-C", str(repo), "rev-parse", "HEAD"], text=True
    ).strip()
    assert (
        sp.check_output(
            ["git", "ls-remote", f"fixture:{repo}", "HEAD"],
            env=dict(env, GIT_SSH_COMMAND=f"ssh -F {ssh_config}"),
            text=True,
        ).split()[0]
        == ref
    )
    print("SCP, rsync and Git verified through the same SSH alias.")
    mobile.terminate()
    mobile.wait(timeout=10)
    (d / "phone").write_text(cli("peer", "add", "phone"))
    assert cli("peer", "add", "phone") == (d / "phone").read_text()
    phone()
    cli(
        "share",
        "--from",
        "primary",
        "--to",
        "phone",
        "--service",
        "shell",
        "--target",
        f"{ip}:{port}",
    )
    wait(forwarded)
    hub.terminate()
    hub.wait(timeout=10)
    process(hub_args + ["--code-file", str(d / "primary")], "restored")
    wait(lambda: Path(env["TAILCONNECT_SOCKET"]).exists())
    wait(
        lambda: state()["primary"]["agent"]["connected"]
        and state()["phone"]["agent"]["connected"]
    )
    wait(forwarded)
    check_forward()
    print("Both saved identities and the stable grant recovered after a hub restart.")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as resources:
        run_test(Path(tmp), resources)
