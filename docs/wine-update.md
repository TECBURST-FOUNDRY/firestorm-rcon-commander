<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Update command for a game server under Wine

The commander can stop an empty game server, run an **update command** and start the server again. This page sets up a
ready-made one for a Firestorm server that runs under Wine on Linux. The files are in
[`deploy/wine-update/`](../deploy/wine-update/) of the repository; they are not in the release downloads.

What it does: it copies the installation, patches the copy with the official patcher, checks it, takes over what your
server wrote meanwhile and swaps the two folders. The installation in use is never changed, and the version before is
kept. Copying and patching can happen while the server is still up, so that it is only offline for the last part.

Everything of the script lies in **one folder beside the game, `<game folder>.wine-update`**. It writes and deletes
only in there, so keep nothing of your own in it. Outside of it, it renames the game folder and touches nothing else:
a backup beside the game is safe, whatever its name is.

| In that folder | |
|---|---|
| `previous` | the version before the last update; the next update replaces it |
| `newer` | the version a rollback took out; only you delete it |
| `work` | the copy that is being patched |
| `undeletable.*` | rests of an old version that could not be deleted; delete them by hand |

> The method was used once by hand, from build 18775 to 18847 with patcher `v1.1.0-beta3`: about 90 seconds offline.
> The scripts here are tested with a fake game and a fake patcher only. Keep a backup of the game folder until your
> first update went well.

## When it fits

- The game server is a **systemd unit** on the **same machine** as the commander, and the commander controls it
  (runtime `systemd`).
- Commander, game server and update run as the **same user**, not as root. The update is a *user* unit
  (`systemctl --user`). If the game is a system unit, set `GAME_UNIT_USER=no`.
- `bash` 4.4 or later, `python3`, `flock` (util-linux) and GNU coreutils are there, as on any usual distribution.
- The folder above the game has room for a second and a third copy (the new one, and the previous version, which is
  deleted only after the next update succeeded), plus room for the patches. On btrfs or XFS with reflinks a copy
  takes almost no room at first.

It does **not** fit, and the script refuses it where it can see it:

- a commander in a container (it cannot reach the systemd of the host), or Windows;
- a game folder that is a mount point or a btrfs subvolume itself, or that has **anything mounted below it**, bind
  mounts of a file or folder included;
- folders of the game replaced by links, except `UDKGame/Logs` and `UDKGame/Stats`;
- two servers with the same game folder, or with one inside the other's.

A folder with the name `<game folder>.wine-update` that is not from the script is refused, too.

## Set it up

Every game server has a short name of yours (letters, digits, `_` and `-`); here it is `home`. A second server on the
same machine gets a second name with settings of its own. From a checkout of this repository, as the user the game
runs as:

```sh
mkdir -p ~/.local/lib/firestorm-wine-update/commands ~/.config/firestorm-wine-update ~/.config/systemd/user
cp deploy/wine-update/firestorm-wine-update ~/.local/lib/firestorm-wine-update/
cp deploy/wine-update/run-firestorm-wine-update ~/.local/lib/firestorm-wine-update/commands/
cp deploy/wine-update/*.service deploy/wine-update/*.timer ~/.config/systemd/user/
cp -n deploy/wine-update/firestorm-wine-update.conf ~/.config/firestorm-wine-update/home.conf
systemctl --user daemon-reload
```

**The patcher.** Download `tapatcher-linux-amd64` and `CHECKSUMS` from one release of
[TotemArts/totemarts-patcher-cli](https://github.com/TotemArts/totemarts-patcher-cli/releases) and compare them:

```sh
sha256sum -c --ignore-missing CHECKSUMS
install -m 755 tapatcher-linux-amd64 ~/.local/lib/firestorm-wine-update/tapatcher
```

**The settings** are in `~/.config/firestorm-wine-update/home.conf`, with an explanation of each. Set `GAME_DIR` (the
folder that holds `Binaries`, `Engine` and `UDKGame`) and `GAME_UNIT`, and `PATCHER_SHA256` when you took another
release than the one in the file. The file is not a shell script: one `KEY=value` per line, the value as it is,
without quotes or a remark behind it. A line that does not fit stops the script and is named. Then let it look, which
changes nothing:

```sh
~/.local/lib/firestorm-wine-update/firestorm-wine-update check home
```

**The commander.** Open the server's settings and set *Update command* to the full path, without `~`, and the name:

```
/home/<you>/.local/lib/firestorm-wine-update/commands/run-firestorm-wine-update home
```

The commander splits the command at spaces, so this path must not contain any (the game folder may). With two servers,
check that each has its own name here: the name decides which game is updated. If the commander runs with
`-update-command-dir`, that folder must be `.../firestorm-wine-update/commands`, or copy the file into the one you
have; a link to it does not count.

**After logout.** User units end with your last session unless lingering is on: `loginctl enable-linger "$USER"`.

Now *update when empty* in the commander does the whole thing.

## Prepare while the server is up (optional)

```sh
systemctl --user start firestorm-wine-update-prepare@home                # once, by hand
systemctl --user enable --now firestorm-wine-update-prepare@home.timer   # or look every ten minutes
```

This copies and patches with low priority. An update takes the prepared copy when it is of the newest build and of the
product that is installed, no file of it is missing, and none of your folders became a link since (or the other way
round). What you changed otherwise is carried over. A copy of an older build is patched further; one that does not fit,
or one the patcher was cut off in, is made again. The output says which.

If a preparation is under way when the update starts, the update waits for it for up to 20 minutes (`LOCK_WAIT`).
After a failed or cut-off preparation the timer leaves that build alone for six hours, so that it does not copy and
download the same again and again.
To try at once: `~/.local/lib/firestorm-wine-update/firestorm-wine-update prepare home`.

**Disk space under a running server.** While the copy is patched, the patches and the new files lie beside it: at worst
as much as the game itself, 20 GB for the client. `SPARE_GB` is only what must be free at the start. If the disk fills
up, your server cannot write its logs either, so on a small disk set it to the size of the game. After a failure the
patches are deleted; the next run downloads them again.

With *update automatically when empty* the commander may see a new version before the timer does. On an empty server
the update then does the copying and patching itself, with the server offline. To avoid that, leave the automatic
update off and press *update when empty* once the copy is prepared.

## Which files come from where

| Files | After the update |
|---|---|
| Files of the game: all that the patcher lists in `ta-manifest.json`, among them `UDKGame/Config/Default*.ini`, `CQ-*.ini` and, in the server package, everything in `UDKGame/Config/PCServer/` (also `Cooked/UDK*.ini`) | the version of the update |
| Everything else, as it is when the server has stopped: your settings (`UDK*.ini` directly in `UDKGame/Config`), logs (`UDKGame/Logs`), match records (`UDKGame/Stats`), maps you added | yours |

So a setting you made in a `UDK*.ini` directly in `UDKGame/Config` stays, and one you made in a file of the game is
replaced. `check` and the update name such files, and your version of them is in `previous`. Without
`ta-manifest.json` (the patcher never ran there) they cannot be told apart, and both say so. Two settings change the
rule; each takes one pattern and may be there several times:

- `KEEP_MINE`: files of the game where yours wins, for example `KEEP_MINE=UDKGame/Config/CQ-*.ini`, also when the update
  removes them. You then miss what the update changed in them.
- `LEAVE_BEHIND`: files that are not taken over from your installation since the copy.

The output names every file of yours that changed since the copy and is not taken over, except those of `LEAVE_BEHIND`.

Files that the server package keeps elsewhere (outside the game folder, such as the Wine prefix) are not touched.

## When something goes wrong

The commander's log shows `update command failed (exit code N)` and starts the server again, with the version that is
in place. The reason is in the commander's own log and in the journal:

```sh
journalctl --user -u firestorm-wine-update@home -n 50
```

| Code | Meaning | What to do |
|---|---|---|
| 1 | unexpected, for example copying failed | read the journal |
| 2 | a setting, a missing tool, or a folder that is refused | the message names it; fix it, run `check` |
| 3 | the game still runs | see whether the unit really stops the game |
| 4 | another run is busy | try again later |
| 5 | not enough space | make room |
| 6 | the newest version could not be read | network, or `PRODUCT` |
| 7 | the patcher failed | read the journal; the next run goes on with the same copy |
| 8 | the result is incomplete or has another build | try again: a version may have come out in between |
| 9 | the swap or the rollback failed, the version from before is back | read the journal |
| 10 | systemd could not be reached, or the unit is not installed | see "Set it up"; lingering |
| 11 | the unit was stopped or ran out of time | see below |

- **Time.** The commander gives stopping and updating 45 minutes together, then it starts the game. The unit ends
  after 40 minutes for that reason. If your line needs longer for the patches, prepare first.
- **The commander tries an automatic update once per version** (until it is restarted). After a failure, queue it by
  hand.
- **A crash or a power cut in the middle.** The swap is a single step where the file system can exchange two folders
  (ext4, XFS, btrfs). Elsewhere it is two renames, and a cut exactly between them leaves no folder with the game's
  name. A rollback always uses two renames. The script notes in its folder what it is doing, and the next run finishes
  or undoes it. After a power cut you can do that at once: `~/.local/lib/firestorm-wine-update/firestorm-wine-update
  recover home`.
- **"There is no installation"** although nothing was cut off: somebody moved or deleted the game folder. The script
  does not guess; it lists what its folder holds, and `rollback` puts the previous version in place.
- **Nothing to do.** The commander and the patcher ask different addresses for the newest version. If the commander
  offers an update and the script says that the newest is installed, the patcher does not have it yet.

## Go back to the version before

Only one version back is kept.

```sh
systemctl --user stop firestorm-wine-update-prepare@home.service firestorm-server
~/.local/lib/firestorm-wine-update/firestorm-wine-update rollback home && systemctl --user start firestorm-server
```

This also works when the game folder is damaged or gone. After an update or rollback that was cut off, it only
finishes or undoes that, says so and ends well. **After an interruption run `check home` first**: it says which build is
in place, or that `recover home` is needed. Another `rollback` may go back one version further than you want. If it
refuses, nothing has changed and the server stays off: start it again yourself. The version you leave becomes `newer`
in the script's folder, with everything the server wrote since the update (settings, logs, match records). Take what
you need from it and delete it; another rollback is refused while it is there.

**The build you left is not installed again by itself**, although the commander still offers it: the update command
then ends with code 2 and says so. A newer build is installed as usual. To install the same one after all, stop the
server and run `~/.local/lib/firestorm-wine-update/firestorm-wine-update apply home --again`. Only when the game
folder was so damaged that its build could not be read, the script cannot know which build to leave out: switch
*update automatically when empty* off then.

Players with the newer version of the game cannot be expected to join an older server.

## What is known about the patcher

Read in its source at `v1.1.0` and on its release page on 2026-12-31:

- The call is `tapatcher update <product> <folder> -U <products.json>`
  ([`cmd/tapatcher/main.go`](https://github.com/TotemArts/totemarts-patcher-cli/blob/v1.1.0/cmd/tapatcher/main.go)).
  There is a Linux build and a `CHECKSUMS` file in every release; its own checks run on Linux.
- It reads which product is installed from `ta-manifest.json` and refuses another one. `products.json` has two
  Firestorm entries, `firestorm` (the game, which can also run as a server) and `tsserver` ("Firestorm Server").
- It replaces files whose checksum is not the expected one, keeps downloaded patches after a failure (the script
  deletes them, see "Disk space")
  ([`lib/patcher`](https://github.com/TotemArts/totemarts-patcher-cli/tree/v1.1.0/lib/patcher)).
- It ends with 0 after an interruption, too. That is why the script also checks that it cleaned up, wrote its list, and
  that `GameVersionNumber` in `UDKGame/Config/DefaultRenegadeX.ini` is the expected build.

Check this yourself, nobody has confirmed it:

- that `v1.1.0`, the release in the example settings, updates a real installation (the one real update used
  `v1.1.0-beta3`);
- an update of the `tsserver` product with these scripts;
- how much room the patches of a usual update need: `SPARE_GB=10` is a guess;
- an installation that the patcher never touched before (made by the launcher): set `PRODUCT` by hand, and expect the
  first run to read every file.
