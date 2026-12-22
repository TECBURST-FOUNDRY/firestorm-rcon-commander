# Keycloak

1. Realm, **Clients > Create client**: type OpenID Connect, a client id such as `rcon-commander`. Turn **Client authentication** on, keep **Standard flow**. **Valid redirect URIs**: the exact redirect URI of this provider as shown on the Login providers page (`<public-url>/api/auth/callback/<provider id>`, no wildcard). Keycloak sends the `iss` parameter on the way back; the commander checks it.
2. **Credentials** tab: copy the client secret.
3. Groups in the token: **Client scopes** > the client's dedicated scope > **Add mapper > By configuration > Group Membership**. Token claim name `groups`, **Full group path** off, **Add to ID token** on.
4. In the commander: **Add OpenID Connect**. Issuer `https://keycloak.example.org/realms/<realm>` (older versions: `https://host/auth/realms/<realm>`), the client id and secret, group claim `groups`.
5. Refresh: the standard flow returns a refresh token. Keep the SSO session idle and maximum times longer than an hour, or the hourly refresh fails and access ends at the grace time.
6. Bind `group:<provider id>:<group name>` (names as in the token, without a leading slash).
