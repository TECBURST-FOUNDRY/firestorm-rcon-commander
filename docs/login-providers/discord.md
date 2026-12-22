# Discord

No bot is needed. The commander asks for the scopes `identify` and `guilds.members.read` and reads the member's roles in one Discord server (guild). A person who is not a member of that server cannot log in and no account is made.

1. Discord developer portal, **New Application**. Under **OAuth2** copy the **Client ID** and **Reset Secret** for the **Client Secret**.
2. Under **OAuth2 > Redirects** add the redirect URI shown on the Login providers page: `<public-url>/api/auth/callback/discord`, for example `https://commander.example.org/api/auth/callback/discord`.
3. In Discord, Settings, Advanced: switch on **Developer Mode**. Right-click your server and choose **Copy Server ID**.
4. In the commander: **Login providers > Add Discord**: name, client id, client secret, server id. Test login, enable.
5. Roles: right-click a role (Server settings > Roles) and **Copy Role ID**. In **Groups and roles** choose the Discord provider and paste the role ID; the server ID comes from the provider. The checkbox "Every member of the Discord server" stands for everyone in the server (stored as `discord:<server id>:<server id>`).

**Only IDs count, never role names.** A name can be changed in Discord at any time and two roles can have the same name, so a binding by name could end up giving access to the wrong people. The form refuses anything but digits (5 to 25) and says how to copy the ID; the API refuses names and roles of another server too. The configuration file takes only ids as well (`discordRole`).

The role picker shows ids only: Discord gives role names only to a bot. The roles you hold are listed by Test login.

A member who is still in Discord's membership screening (rules not yet accepted, `pending`) counts as not being in the server until they pass it. If you delete the Discord provider and set it up again, the bindings of its roles apply again at once (they name the server, not the provider).
