# Android gateway and wireless ADB

Tap **Start** on Android to use the phone as a gateway. Use its displayed pairing code with `tailconnect agent` on the computer. For reconnects, keep the phone’s persistent code and supply it through a private `--code-file`. The separate **Join hub** action connects a phone to an existing hub.

## Read the phone context

The phone sends a `PhoneContext` as soon as the agent connects. Use it:

| Field | How to use it |
| --- | --- |
| `phone` | Tell the user which device is paired |
| `network.address` / `prefix` | Know the phone's LAN. Use `prefix` to pick targets |
| `network.gateway` | Router/admin page target |
| `network.dns` | Phone-side DNS servers, if needed |
| `services` | Reverse services; the phone user taps these |
| `adb` | Wireless-debugging endpoints; use the printed local commands |
| `discovered` | mDNS services; use the host and port through SOCKS |

Prefer the discovered host/port over scanning. Do not scan networks without the
user's permission.

## Recipe: reach a service on the phone LAN

Start/keep the agent running with SOCKS:

```bash
tailconnect agent \
  --code ABCD-EFGH-JKMNP \
  --name "$(hostname)" \
  --socks 127.0.0.1:1080
```

Then use the local SOCKS proxy:

```bash
curl --socks5-hostname 127.0.0.1:1080 http://192.168.1.60:8060/
```

For a tool that does not speak SOCKS, create an explicit forward:

```bash
tailconnect agent \
  --code ABCD-EFGH-JKMNP \
  --forward 8060=192.168.1.60:8060
```

Then use `127.0.0.1:8060` locally.

## Recipe: wireless ADB against the phone or another device

If the context output contains:

```text
adb connect 127.0.0.1:42619 -> 192.168.1.50:5555
adb pair 127.0.0.1:44463   -> 192.168.1.50:37123 (pairing code required)
```

use those commands directly. The agent created those forwards from the phone's
mDNS discovery.

If discovery did not find the device, forward the two ports manually. Wireless
debugging uses a pairing port and a later debug port:

```bash
# Pair
tailconnect agent \
  --code ABCD-EFGH-JKMNP \
  --forward 37123=192.168.1.50:37123
adb pair 127.0.0.1:37123

# Connect
tailconnect agent \
  --code ABCD-EFGH-JKMNP \
  --forward 5555=192.168.1.50:5555
adb connect 127.0.0.1:5555
adb devices
```

For another phone, ask the user to enable **Wireless debugging**, then give you
the pairing code and the two ports shown there.

## Recipe: publish a local service to the phone

```bash
tailconnect agent \
  --code ABCD-EFGH-JKMNP \
  --name workstation \
  --expose web=127.0.0.1:3000 \
  --expose nas=192.168.1.20:5000
```

The phone app shows:

```text
web  http://localhost:3000/
nas  http://localhost:5000/
```

Tell the user to tap the bookmark. The phone can only request service IDs the
agent advertised; it cannot make the agent dial arbitrary targets.

HTTP and WebSocket work best. HTTPS services opened through `localhost` may show
a certificate warning.

## Recipe: TV, Roku, or other LAN device

Use SOCKS or a forward to the device's known IP and port. Example Roku:

```bash
# Device information
curl --socks5-hostname 127.0.0.1:1080 http://192.168.1.50:8060/query/device-info

# Active app
curl --socks5-hostname 127.0.0.1:1080 http://192.168.1.50:8060/query/active-app
```

Roku notes:

- `/query/apps` may be blocked by the Roku's **Limited mode** setting.
- The developer web UI may require a separate device password.
- The debug console on port 8085 is output-only; do not treat it as a shell.
- Prefer the services listed under `discovered` before probing ports.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| `invalid pairing code` | The code must be 13 characters, no ambiguous `0/1/I/L/O/U` |
| `no DERP region matches residue` | The persistent code's region residue is gone; rotate the phone code |
| Connected but no LAN | Phone is on a cellular connection, or LAN sharing is off; check the app's shared network |
| SOCKS connection failed | The target is outside the phone's allowlisted prefix |
| ADB auto-forward missing | Enable Wireless debugging; mDNS can miss on some devices; use manual forwards |
| `adb pair` works but `adb connect` fails | Use the debug port shown after pairing, not the pairing port |
| Phone user cannot open a service | Ensure the agent is still connected and the service is listed in the app |
| Code changed | The phone pressed **Rotate** or persistence is off; run `tailconnect save` again |
