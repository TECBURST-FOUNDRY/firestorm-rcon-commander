# Authentik

1. **Applications > Create with provider**, provider type **OAuth2/OpenID**. Client type **Confidential**. **Redirect URIs**: the exact redirect URI of this provider as shown on the Login providers page (`<public-url>/api/auth/callback/<provider id>`, strict matching). Copy client id and secret.
2. **Scopes**: keep `openid`, `profile`, `email`. The default `profile` scope mapping puts the user's group names in the `groups` claim. For refresh tokens also select the scope mapping **offline_access**.
3. In the commander: **Add OpenID Connect**. Issuer: the provider's **OpenID Configuration Issuer**, `https://authentik.example.org/application/o/<application slug>/` (the trailing slash belongs to it). Group claim `groups`. Add `offline_access` to the scopes.
4. Bind `group:<provider id>:<group name>`.
