<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<!-- Copyright (C) 2026 TECBURST and contributors -->

# Reaching it from the LAN

`-listen` (env `PANEL_LISTEN`) takes several comma-separated addresses, so the
commander can serve loopback and one LAN address at once without binding
`0.0.0.0`, which would also expose it on a VPN interface or a virtual bridge:

```sh
rcon-commander -listen 127.0.0.1:8780,192.168.1.50:8780 -data ...
```

- All addresses are bound before anything is served; if one cannot be bound
  the start stops with an error naming it. Spaces are trimmed; an empty or
  repeated address is refused.
- Each listen host is added to the allowed `Host` names (`-allowed-hosts`), so
  `http://192.168.1.50:8780` works without further settings. An unspecified
  address (`0.0.0.0`, `[::]`) adds nothing.
- A non-loopback address logs one warning at start: the commander speaks plain
  HTTP, so passwords cross the network unencrypted. Put an HTTPS reverse proxy
  in front for anything beyond a trusted LAN.
- Give the host a stable address: a DHCP reservation in the router, so the
  listen address does not go stale.
- Passkeys and login with Discord or OIDC need HTTPS or `localhost`; over plain
  `http://192.168...` they are not available (password login works).
- To test a provider login from the host itself, start with
  `-public-url http://localhost:8780` and open `http://localhost:8780`.

## Add it to the home screen

The commander can sit on a phone's home screen and open like an app, without
browser bars. It needs no app store. Its name there is **FRC**, short for Firestorm RCON
Commander; an icon added before version 0.3.1 keeps its old name until you add it again.

- **iPhone (Safari):** open the address, tap Share, then Add to Home Screen.
  Since iOS 26 "Open as Web App" is on by default; turn it off there if you
  want a plain bookmark.
- **Android (Chrome):** open the address, open the menu (three dots), then Add
  to Home screen (or Install app).

Limits over plain `http://192.168...`: offline use, push notifications and
passkeys need HTTPS and are not available. The home screen app can keep its own
session, so it may ask for one more login.
