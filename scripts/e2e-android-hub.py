"""Exercise the Android peer on a disposable userdebug emulator with the debug APK installed."""

import contextlib
import getpass
import http.server
import json
import os
import pathlib
import re
import socket
import subprocess as sp
import sys
import tempfile
import threading
import time
import xml.etree.ElementTree as ET

B = os.path.abspath("bin/tailconnect")
if len(sys.argv) != 2 or not re.fullmatch(r"emulator-[0-9]+", sys.argv[1]):
    raise SystemExit(
        "Usage: python3 scripts/e2e-android-hub.py emulator-SERIAL (disposable API 30 x86_64 userdebug AVD)"
    )
adb = ["adb", "-s", sys.argv[1]]


def sh(*args):
    return sp.check_output(adb + ["shell", *args], text=True).strip()


def node(label, click=True, exact=True):
    for i in range(6):
        sh("uiautomator", "dump", "/sdcard/tc.xml")
        for n in ET.fromstring(sh("cat", "/sdcard/tc.xml")).iter("node"):
            t = n.get("text")
            if ((t == label) if exact else (label in t)) or n.get("class") == label:
                if click:
                    x, y, u, v = map(int, re.findall(r"\d+", n.get("bounds")))
                    sh("input", "tap", str((x + u) // 2), str((y + v) // 2))
                return t
    raise RuntimeError("UI missing " + label)


with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as st:
    d = pathlib.Path(tmp)
    env = dict(os.environ, TAILCONNECT_SOCKET=str(d / "sock"))
    arch = sh("getprop", "ro.product.cpu.abi")
    if arch != "x86_64":
        raise SystemExit("This fixture expects an x86_64 emulator")
    cc = (
        pathlib.Path(os.environ["ANDROID_NDK_HOME"])
        / "toolchains/llvm/prebuilt/linux-x86_64/bin/x86_64-linux-android26-clang"
    )
    sp.run(
        [
            "go",
            "build",
            "-buildmode=pie",
            "-o",
            str(d / "ssh-client"),
            "./scripts/testdata/androidssh",
        ],
        env=dict(
            os.environ, GOOS="android", GOARCH="amd64", CGO_ENABLED="1", CC=str(cc)
        ),
        check=True,
    )
    helper = "/data/local/tmp/tailconnect-test-" + d.name
    sp.run(adb + ["push", str(d / "ssh-client"), helper], check=True, stdout=sp.DEVNULL)
    st.callback(sh, "rm", helper)
    st.callback(sh, "am", "force-stop", "dev.tailconnect.app")
    st.callback(sh, "svc", "wifi", "enable")

    def cmd(*args):
        return sp.check_output([B, *args], env=env, text=True).strip()

    def process(args, name):
        log = st.enter_context(open(d / name, "a"))
        p = sp.Popen(args, stdout=log, stderr=log, env=env)
        st.callback(lambda: (p.terminate(), p.wait(timeout=10)))
        return p

    def joined():
        return json.loads(cmd("status", "--json"))["peers"]["phone"]["agent"][
            "connected"
        ]

    def wait(f):
        for i in range(150):
            try:
                if f():
                    return
            except sp.CalledProcessError:
                pass
            time.sleep(0.4)
        raise RuntimeError("timeout " + str(f))

    hub = process(
        [
            B,
            "server",
            "--json",
            "--operator-socket",
            env["TAILCONNECT_SOCKET"],
            "--peer-state",
            str(d / "db"),
        ],
        "log",
    )
    wait(lambda: (d / "sock").exists() and '"started"' in (d / "log").read_text())
    initial = next(
        json.loads(line)["code"]
        for line in (d / "log").read_text().splitlines()
        if '"started"' in line
    )
    (d / "primary-code").write_text(initial)
    ip = sp.check_output(["hostname", "-I"], text=True).split()[0]

    class Web(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"Tailconnect hub fixture")

        def log_message(self, *args):
            pass

    http = st.enter_context(http.server.HTTPServer(("127.0.0.1", 0), Web))
    threading.Thread(target=http.serve_forever, daemon=True).start()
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
        f"ListenAddress {ip}\nPort {port}\nHostKey {d}/host\nAuthorizedKeysFile {d}/identity.pub\nStrictModes no\nPasswordAuthentication no\nPidFile {d}/pid\n"
    )
    process(["/usr/sbin/sshd", "-D", "-e", "-f", str(config)], "sshdlog")
    process(
        [
            B,
            "agent",
            "--name",
            "linux",
            "--code-file",
            str(d / "primary-code"),
            "--operator-socket",
            str(d / "agent.sock"),
            "--gateway-allow",
            f"{ip}:{port}",
        ],
        "linux",
    )
    wait(
        lambda: json.loads(cmd("status", "--json"))["peers"]["primary"]["agent"][
            "connected"
        ]
    )
    (d / "known").write_text("fixture " + (d / "host.pub").read_text())
    live = sp.Popen(
        [
            "ssh",
            "-o",
            "BatchMode=yes",
            "-o",
            "HostKeyAlias=fixture",
            "-o",
            f"UserKnownHostsFile={d}/known",
            "-o",
            "StrictHostKeyChecking=yes",
            "-o",
            f"ProxyCommand={B} connect --peer linux %h %p",
            "-i",
            str(d / "identity"),
            "-p",
            str(port),
            ip,
            "cat",
        ],
        env=env,
        stdin=sp.PIPE,
        stdout=sp.PIPE,
    )
    st.callback(live.kill)

    def verify_session():
        sample = os.urandom(4096)
        live.stdin.write(sample)
        live.stdin.flush()
        assert live.stdout.read(len(sample)) == sample

    verify_session()
    code = cmd("peer", "add", "phone")
    cmd(
        "share",
        "--from",
        "hub",
        "--to",
        "phone",
        "--service",
        "web",
        "--scheme",
        "http",
        "--target",
        f"127.0.0.1:{http.server_port}",
    )
    cmd(
        "share",
        "--from",
        "linux",
        "--to",
        "phone",
        "--service",
        "ssh",
        "--target",
        f"{ip}:{port}",
    )
    sh("am", "force-stop", "dev.tailconnect.app")
    sh("am", "start", "-n", "dev.tailconnect.app/.MainActivity")
    node("Join hub")
    node("android.widget.EditText")
    sh("input", "text", code)
    sh("input", "keyevent", "4")
    node("Share this Wi-Fi")
    node("Connect")
    wait(joined)
    print("Android joined authenticated hub", flush=True)
    wait(
        lambda: "Tailconnect hub fixture"
        in sh("printf 'GET / HTTP/1.0\\r\\n\\r\\n' | toybox nc -w 4 127.0.0.1 24000")
    )
    print("Android HTTP bookmark port passed", flush=True)
    ssh_config = {
        "User": getpass.getuser(),
        "Key": (d / "identity").read_text(),
        "HostKey": (d / "host.pub").read_text(),
    }
    actual = sp.check_output(
        adb + ["shell", "-T", helper],
        input=json.dumps(ssh_config),
        text=True,
        timeout=16,
    )
    assert actual == "android-ssh-ok", actual
    print(
        "Android SSH client verified host key, authenticated and executed test command",
        flush=True,
    )
    sh("input", "swipe", "150", "540", "150", "140", "350")
    node("Open in browser")
    node("Tailconnect hub fixture", False, False)
    print("Android browser opened hub web page", flush=True)
    sh("input", "keyevent", "4")
    assert json.loads(cmd("discover", "--peer", "phone"))["peer"] == "phone"
    print(
        "Phone publishes:",
        [
            s["id"]
            for s in json.loads(cmd("status", "--json"))["peers"]["phone"].get(
                "services"
            )
            or []
        ],
        flush=True,
    )
    proxy = next(
        s["port"]
        for s in json.loads(cmd("status", "--json"))["peers"]["phone"]["services"]
        if s["id"] == "agent-lan"
    )
    assert (
        sp.check_output(
            [
                "curl",
                "--noproxy",
                "",
                "--socks5",
                f"127.0.0.1:{proxy}",
                "-fsS",
                "--max-time",
                "9",
                f"http://10.0.2.2:{http.server_port}",
            ]
        )
        == b"Tailconnect hub fixture"
    )
    print("Hub reached approved emulator Wi-Fi endpoint", flush=True)
    cmd(
        "share",
        "--from",
        "phone",
        "--to",
        "linux",
        "--service",
        "phone-web",
        "--target",
        f"10.0.2.2:{http.server_port}",
    )

    def linux_phone_request():
        return sp.run(
            [
                B,
                "connect",
                "--socket",
                str(d / "agent.sock"),
                "--peer",
                "phone",
                "10.0.2.2",
                str(http.server_port),
            ],
            input=b"GET / HTTP/1.0\r\n\r\n",
            capture_output=True,
            timeout=12,
        )

    wait(lambda: b"Tailconnect hub fixture" in linux_phone_request().stdout)
    print(
        "Second Linux peer reached the explicitly shared phone Wi-Fi service",
        flush=True,
    )
    verify_session()
    sh("svc", "wifi", "disable")
    time.sleep(2)
    sh("svc", "wifi", "enable")
    wait(
        lambda: joined()
        and not (
            json.loads(cmd("status", "--json"))["peers"]["phone"].get("services") or []
        )
    )
    assert linux_phone_request().returncode != 0
    print("Wi-Fi change cleared phone LAN approval", flush=True)
    wait(
        lambda: "Tailconnect hub fixture"
        in sh("printf 'GET / HTTP/1.0\\r\\n\\r\\n' | toybox nc -w 4 127.0.0.1 24000")
    )
    print("Stable bookmark after reconnect passed", flush=True)
    node("Share this Wi-Fi")
    node("Share")
    wait(
        lambda: any(
            s["id"] == "agent-lan"
            for s in (
                json.loads(cmd("status", "--json"))["peers"]["phone"].get("services")
                or []
            )
        )
    )
    sh("input", "keyevent", "KEYCODE_HOME")
    pid = sh("pidof", "dev.tailconnect.app")
    sh("su", "0", "kill", "-9", pid)
    wait(lambda: sh("pidof dev.tailconnect.app || true") not in ("", pid) and joined())
    wait(
        lambda: "Tailconnect hub fixture"
        in sh("printf 'GET / HTTP/1.0\\r\\n\\r\\n' | toybox nc -w 4 127.0.0.1 24000")
    )
    print(
        "Android foreground service recovered saved pairing and stable port after process death",
        flush=True,
    )
    assert not (
        json.loads(cmd("status", "--json"))["peers"]["phone"].get("services") or []
    )
    cmd("peer", "remove", "phone")

    verify_session()
    live.stdin.close()
    assert live.wait(timeout=10) == 0
    print(
        "Original Linux SSH session survived Android enrollment, network changes, process restart and removal."
    )
