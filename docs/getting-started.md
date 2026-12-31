<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Getting started at home

For you if you run a Firestorm game server on a PC at home and want to manage it from your browser or your phone.
You need to know how to unzip a file and double-click a program. Nothing else.

Words used here:

- **Commander** is this program. It shows your game server's players, chat and log in a web page, and lets you
  kick or ban.
- **RCON** is the remote control the game server offers. The commander uses it to talk to the game server.
- **Data folder** is the folder `data` next to the program. Your accounts and settings live there.

## 1. Download

On the releases page of the project, download the file for your computer:

| Your computer | File |
|---|---|
| Windows | `rcon-commander_<version>_windows_amd64.zip` |
| Linux, normal PC | `rcon-commander_<version>_linux_amd64.tar.gz` |
| Linux, Raspberry Pi or other ARM | `rcon-commander_<version>_linux_arm64.tar.gz` |

Download `SHA256SUMS` too if you want to check the file (see "Windows says the program is unknown", below).

## 2. Unzip

- **Windows:** right-click the zip file, choose **Extract All**, and open the new folder. Do not start the program
  from inside the zip file: it will not find its data.
- **Linux:** `tar xzf rcon-commander_*_linux_*.tar.gz`, then `cd` into the new folder.

Put the folder where it can stay, for example `C:\Users\<you>\rcon-commander` (inside your own profile folder) or
`~/rcon-commander`. The data folder will be made inside it. It holds the saved RCON passwords and the keys, and
Windows does not keep other accounts out of a folder the way file modes do on Linux, so use a folder in your own
profile and do not share it (no network share, no synced or public folder).

## 3. Start it

- **Windows:** double-click `rcon-commander.exe`.
- **Linux:** run `./rcon-commander` in a terminal.

A window opens and your web browser shows the setup page. **Leave the window open: closing it stops the
commander.** If the browser does not open, type the address the window shows (`http://127.0.0.1:8790`).

If the window says that the port is already in use, the commander is already running somewhere (another window, or
started with Windows). Close that one first.

## 4. Set it up

The setup page already has the setup code in it. Choose a username and a password (at least 12 characters), and
press **Create administrator**. You are signed in. You do this once.

If the page asks for the code, it is in the window of the commander, or in the file `setup-code` in the data folder.
(The browser is opened through a short-lived file that forwards to the setup page, so the code does not show in the
list of running programs. A browser that cannot read that file, such as one installed as a Snap or Flatpak, shows an
empty page or an error: open the address from the window and type the code from there.)

## 5. Add your game server

Press **Add server**. The form asks for three things from your game server. Tap **Where do I find this?** in the form
for the same help. They are in the folder of the game server, on the PC that runs it:

| Field | What to enter | Where to find it |
|---|---|---|
| Host | `127.0.0.1` if the game server runs on this same PC, else the address of that PC | |
| RCON port | usually `7777` | file `UDKRenegadeX.ini`, value `RconPort` under `[RenX_Game.Rx_Rcon]` |
| RCON password | the admin password of the game server | file `UDKGame.ini` in the folder `UDKGame/Config`, value `AdminPassword` |

In `UDKRenegadeX.ini`, `bEnableRcon=true` must be set in the same place, or the game server does not listen for the
commander. Restart the game server after you change a file.

After you add the server, its page shows **Online**, or what is wrong:

- *The commander cannot reach the game server:* the game server is not running, host or port is wrong, or
  `bEnableRcon=true` is missing. Fix it and the commander connects by itself within a minute.
- *The game server answered, but the RCON password is wrong:* correct `AdminPassword` under **Settings**.

## 6. Use it from your phone

Close the commander and start it again with phone access:

- **Windows:** double-click `Start for phone access.bat`.
- **Linux:** `./rcon-commander -lan`.

The window shows an address like `http://192.168.1.20:8790`. Type it into the browser of a phone that is on the same
Wi-Fi. On Windows, the first time, a firewall question appears: allow it for **private networks** only.

This is meant for your home network. The connection is not encrypted (plain HTTP), so anyone on that network who
knows the address can try to log in, and a password can be read by someone who listens on that network. Never open
the port in your router to the internet. More: [lan.md](lan.md).

## 7. Start it with Windows (optional)

1. Press `Windows` + `R`, type `shell:startup` and press Enter. The Startup folder opens.
2. In the commander's folder, right-click `rcon-commander.exe` (or `Start for phone access.bat`), choose
   **Create shortcut**, and move the shortcut into the Startup folder.

The commander then opens a window each time you sign in to Windows. Your game server must also be running for
the commander to connect.

## 8. Start it with Linux (optional)

The service file `rcon-commander.service` is in the folder you unpacked, next to the program. Open a terminal **in
that folder** (the one that holds `rcon-commander`; whatever it is called and wherever you put it) and run:

```sh
mkdir -p ~/.config/systemd/user
sed "s|%h/rcon-commander|$PWD|g" rcon-commander.service > ~/.config/systemd/user/rcon-commander.service
systemctl --user daemon-reload
systemctl --user enable --now rcon-commander
loginctl enable-linger "$USER"
```

The second line writes your copy of the file with the real path of this folder in it, so the service finds the
program and the `data` folder. If you move the folder later, run these lines again from the new place. A folder name
with a space in it does not work for a service: rename it first.

A service has no window, so a first start shows no code: read it with `cat data/setup-code` (in the same folder) and
open `http://127.0.0.1:8790/setup`.

## 9. Update

Close the commander. Download the new version, unzip it, and copy its program over the old one
(`rcon-commander.exe` or `rcon-commander`). **Keep the `data` folder.** Start it again. Your accounts and settings
are still there.

This updates the commander, not the game. For a game server that runs under Wine on the same Linux machine there is a
ready-made update command that the commander can run when the server is empty: [wine-update.md](wine-update.md).

## 10. Back up

Close the commander, then copy the whole `data` folder somewhere safe. To restore, put it back (commander closed).
Copy it only while the commander is stopped: a copy made while it runs can be unusable.

The data folder holds the database with the player history in plain text, the saved RCON passwords (sealed) and the key
files that open them and the second-factor and login-provider secrets. Keep the backup as private as the passwords themselves. What is
stored about players and how to remove it: [player-data.md](player-data.md).

Only one commander can use a data folder at a time. If you double-click the program twice, the second window says
that the commander is already running with this data folder, and stops.

## You forgot your password

The commander can make a link with which you choose a new password. It works while the commander is running.

1. Open the folder with the program. On Windows, click into the address bar of the folder window, type `cmd` and press
   Enter: a black window opens. On Linux, open a terminal in that folder.
2. Type `rcon-commander -reset-password admin` and press Enter (on Linux with `./` in front). Use your own username in
   place of `admin` if you chose another one.
3. It prints a line that begins with `/invite#`. Put the address of your commander in front, for example
   `http://127.0.0.1:8790/invite#...`, and open it in your browser. The link works once, for 7 days.

Your old password stops working at once, you are logged out everywhere, and your API tokens end. If you lose the link,
run the command again: it makes a new link. A passkey of the account no longer logs in on its own after this; it
asks for the password too. If you also lost the phone with your login codes, or if somebody else had access to the
account, run `rcon-commander -reset-two-factor admin` as well.

## Windows says the program is unknown

The first time, Windows SmartScreen may show "Windows protected your PC". The program is not signed with a
publisher certificate (that costs money every year), so Windows has never seen it before. That does not mean it is
harmful, and it does not mean it is safe either. Check it came from the project:

1. Open the `SHA256SUMS` file from the same download page. Find the line for your zip file.
2. In PowerShell, in the folder of the zip: `Get-FileHash .\rcon-commander_<version>_windows_amd64.zip`
   (or `certutil -hashfile <file> SHA256` in a normal command prompt).
3. The long code must be the same as in `SHA256SUMS`. On Linux: `sha256sum -c --ignore-missing SHA256SUMS`.

If it matches, press **More info**, then **Run anyway**. The source code is open, so you can read what it does or
build it yourself (`make build`).

## Other ways to run it

The commander can also use a PostgreSQL database instead of its own file, or run in a container; see
[database.md](database.md) and [`deploy/`](../deploy/README.md). You do not need either at home.
