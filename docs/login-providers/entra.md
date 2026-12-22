# Microsoft Entra ID

1. Entra admin center, **App registrations > New registration**, **Accounts in this organizational directory only** (single tenant). **Redirect URI**, platform **Web**: the exact redirect URI of this provider as shown on the Login providers page (`<public-url>/api/auth/callback/<provider id>`).
2. **Certificates & secrets**: new client secret (copy the value now). Copy the **Application (client) ID** and the **Directory (tenant) ID**.
3. Groups: use **App roles** rather than security groups. App registration > **App roles**: create roles such as `moderators` (allowed member types: users), then Enterprise application > **Users and groups** and assign people. The ID token carries them in the `roles` claim. (The `groups` claim holds object ids, and for users in more than 200 groups Entra sends no list at all, only a pointer; the commander does not follow it.)
4. In the commander: **Add OpenID Connect**. Issuer `https://login.microsoftonline.com/<tenant id>/v2.0`, the client id and secret, scopes `openid profile email offline_access`, group claim `roles`. Multi-tenant issuers (`common`, `organizations`) do not work: the issuer differs per tenant.
5. Bind `group:<provider id>:<role value>`.

**E-mail domains.** Entra sends no `email_verified` claim. The commander requires a verified address only where the provider says anything about it, so with an allowed-domains list an Entra address is accepted on its domain alone; its `email` claim is not proof that the person owns the address. The real restriction is the single-tenant issuer from step 4: only people of your tenant can log in at all. Do not use a multi-tenant issuer, and do not rely on the domain list to keep other tenants out.
