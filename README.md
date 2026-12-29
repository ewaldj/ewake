# ewake

**Download (1.9.1):**
[macOS](https://github.com/ewaldj/ewake/releases/latest/download/ewake-macos.zip) ·
[Windows x64](https://github.com/ewaldj/ewake/releases/latest/download/ewake-windows-amd64.zip) ·
[Windows ARM64](https://github.com/ewaldj/ewake/releases/latest/download/ewake-windows-arm64.zip) ·
[SHA-256](https://github.com/ewaldj/ewake/releases/latest/download/SHA256SUMS)

Wake on LAN manager for macOS and Windows. Wakes, checks and shuts down many hosts from one window.

Written by Ewald Jeitler — <https://www.jeitler.cc>

![ewake main window](docs/img/main.png)

## Features

- Hosts in a tree of groups, with filter and multi-select
- Wake one host, a selection, a group or a pasted MAC list
- MAC addresses in any common format (`:` `.` `-` or no separator)
- Any number of broadcast addresses, globally or per host (default `255.255.255.255`)
- Status check via ICMP and up to 3 TCP ports per host (default 3389)
- Shutdown of Windows (WinRM or SSH) and Linux (SSH, sudo) hosts, with a button in the row of each online host
- Number of online hosts on the Dock icon (macOS) and the taskbar icon (Windows)
- Backup and restore of the configuration
- UI in English (default) and German

## Requirements

| System | Version |
|---|---|
| macOS | 13 or later, Apple Silicon and Intel |
| Windows | 10 or later, x64 or ARM64, WebView2 Runtime |

No admin rights needed to run ewake.

## Installation

Unzip and start, no installer. The programs are not signed by a registered developer, so the system may ask at the first start:

- macOS: System Settings › Privacy & Security › Open Anyway
- Windows: More info › Run anyway

## Build

Needs a Mac with Go 1.27.4 or later and the Xcode command line tools. No Node.js required.

```sh
git clone https://github.com/ewaldj/ewake.git
cd ewake
./build.sh
```

| Output in `dist/` | System |
|---|---|
| `ewake.app`, `ewake-macos.zip` | macOS, universal |
| `ewake-windows-amd64.exe`, `.zip` | Windows, Intel/AMD 64 bit |
| `ewake-windows-arm64.exe`, `.zip` | Windows, ARM64 |

The ZIP files and `SHA256SUMS` for the GitHub release are in `dist/release/`. The macOS app is signed ad hoc, not notarized. The Windows programs are not signed.

## MAC list

One MAC address per line. An IP or FQDN on the same line is used for the status check. `#` starts a comment.

```text
00:11:22:33:44:55
0011.2233.4456  192.168.1.10
001122334457;pc3.example.com;PC3;Reception
```

The list can be woken directly or imported as hosts.

## Broadcast addresses

| Entry | Meaning |
|---|---|
| `192.168.1.255` | UDP port 9 |
| `192.168.1.255:7` | other port |
| `192.168.1.0/24` | broadcast is calculated |

`255.255.255.255` is sent on every active interface. Each packet is sent 3 times.

## Status check

- A host is online if it answers ping or if at least one TCP port is open.
- Hosts are checked before waking; running hosts are not woken again.
- Default interval: 5 s (`0` = off).
- IPv4 only.
- The number on the app icon counts the online hosts and is hidden at 0. Windows shows "99+" above 99 and needs "Show badges on taskbar apps" turned on in the taskbar settings (default).

## Shutdown

| Target | Method | Default port | Command |
|---|---|---|---|
| Windows | WinRM (NTLM, encrypted messages) or SSH | 5985 / 22 | `shutdown /s /t 0` |
| Linux | SSH with password or key | 22 | `/sbin/shutdown -h now`, via `sudo` if not root |

Enable WinRM once on the Windows PC (PowerShell as administrator):

```powershell
Enable-PSRemoting -Force
```

WinRM uses a delayed automatic start by default: the service starts about 2 minutes after boot. Until then the host is already online, but shutdown via WinRM fails with "WinRM is not reachable".

To start WinRM without delay (PowerShell as administrator):

```powershell
sc.exe config WinRM start= auto
```

The space after `start=` is required. `sc.exe config WinRM start= delayed-auto` restores the default.

Check the setting (`DelayedAutoStart` should be `False`):

```powershell
Get-CimInstance Win32_Service -Filter "Name='WinRM'" | Select-Object Name, State, StartMode, DelayedAutoStart
```

The user needs administrator rights on the target.

## Backup and restore

Settings › Configuration:

- **Backup …** saves hosts, groups, settings and credentials (without passwords) as a JSON file.
- **Restore …** replaces the whole configuration. The previous data file is kept as `hosts.json.before-restore-<time>` and can be restored the same way.
- Passwords are not part of the backup. On another computer, enter them again under Credentials.

## Data and security

- Hosts and settings: plain text, readable only by the user on macOS
  - macOS: `~/Library/Application Support/WakeOnLAN/hosts.json`
  - Windows: `%AppData%\WakeOnLAN\hosts.json`
- Passwords: macOS keychain or Windows Credential Manager, never in `hosts.json`
- SSH: the host key fingerprint must be confirmed on first contact; a changed key is reported
- WinRM: uses HTTP; messages are encrypted, but the identity of the server is not verified

## Development

```sh
go test ./core                                    # tests
EWAKE_DATA=/tmp/hosts.json go run ./cmd/devserver # UI in a browser: http://127.0.0.1:8765
./build/icon/build.sh                             # rebuild icons and Windows resources
```

| Path | Content |
|---|---|
| `main.go` | app window ([Wails](https://wails.io)) |
| `core/` | Wake on LAN, checks, shutdown, storage |
| `frontend/` | UI in HTML, CSS and JavaScript; German texts in `lang.js` |
| `build/icon/` | icon generator |

## About

![About dialog](docs/img/about.png)

## License

Copyright (C) 2026 Ewald Jeitler. [GPL-3.0](LICENSE)
