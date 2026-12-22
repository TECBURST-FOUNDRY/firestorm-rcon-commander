# Google

Google does not send group memberships in the ID token. Use **bindings to people** (grant a waiting person a role) and, if you want to keep strangers out, the **allowed e-mail domains** list.

1. Google Cloud console, **APIs & Services > Credentials > Create credentials > OAuth client ID**, type **Web application**. **Authorized redirect URIs**: the exact redirect URI of this provider as shown on the Login providers page (`<public-url>/api/auth/callback/<provider id>`). Configure the consent screen (internal for a Workspace organisation).
2. In the commander: **Add OpenID Connect**. Issuer `https://accounts.google.com`, scopes `openid profile email`. Allowed e-mail domains: your Workspace domain. For Google the commander checks the account's Workspace domain (the `hd` claim), not the e-mail address: a consumer Google account can carry a verified company address and has no `hd`, so it is refused. Only verified addresses count. Leave the group claim as it is.
3. The commander asks for offline access with consent, so Google returns a refresh token. The hourly check then has nothing to read (no groups) and costs nothing.
4. New people appear as **Waiting** under Users; press **Grant access** and choose the role.
