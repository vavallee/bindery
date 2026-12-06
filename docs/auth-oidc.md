# OIDC Authentication

Bindery supports native OpenID Connect (Authorization Code + PKCE), added in v1.0.0. Users sign in via Google, GitHub, Authelia, Authentik, Keycloak, or any OIDC-compliant provider. Local password login continues to work alongside OIDC.

## How it works

Bindery acts as an OIDC Relying Party. On login, it redirects to the provider, exchanges the code for tokens, validates the ID token, and maps the user by `(issuer, sub)` — not by email or username, which can change. On first login the user is auto-provisioned as a Bindery account.

Sessions are issued using the same HMAC-signed cookie as password login. OIDC sits in front of session issuance — the rest of Bindery is unaware of the auth path.

## Prerequisites

- Bindery is reachable at a stable base URL (needed for the callback URL).
- You have an OIDC application configured at your IdP with the redirect URI: `<BINDERY_OIDC_REDIRECT_BASE_URL>/api/v1/auth/oidc/<provider-id>/callback`.

## Environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `BINDERY_OIDC_REDIRECT_BASE_URL` | _(see resolution below)_ | Public base URL Bindery is reachable at (e.g. `https://bindery.example.com`). Used as the prefix for OIDC callback URLs. Required for path-prefix deploys; otherwise optional when behind a trusted proxy that sets `X-Forwarded-Proto` and `X-Forwarded-Host`. |
| `BINDERY_TRUSTED_PROXY` | _(unset)_ | Comma-separated CIDRs of reverse proxies whose `X-Forwarded-*` headers Bindery may trust. Required for the auto-derive fallback to kick in. |
| `BINDERY_LOCAL_AUTH_ENABLED` | `true` | Set to `false` to turn off the web login form and the login API: `POST /auth/login` returns 403 and the admin user-create API is also blocked. Use when all users must sign in to the web UI through OIDC. It does not turn off passwords for OPDS. A reading app still signs in with an account's username and password over HTTP Basic, see [What SSO-only mode leaves open](#what-sso-only-mode-leaves-open-opds). |
| `BINDERY_OIDC_AUTO_PROVISION` | `true` | Set to `false` to require that OIDC users already exist in Bindery's database. First-time OIDC logins from unknown `(issuer, sub)` pairs return 403 instead of creating an account. |
| `BINDERY_OIDC_EMAIL_LINK` | `false` | Set to `true` to link an unknown OIDC identity to an existing Bindery account if the email address matches. Runs before the auto-provision check. Useful for migrating from local accounts to OIDC without losing history. |
| `BINDERY_OIDC_DEFAULT_ROLE` | `user` | Role assigned to a freshly auto-provisioned OIDC user. Valid values: `user`, `admin`, `requester`. Any other value falls back to `user`. Set to `admin` for single-admin homelab deployments to skip the manual promotion step, or to `requester` so new logins can only browse and ask until an admin says otherwise. |
| `BINDERY_OIDC_ADMIN_GROUP` | _(unset)_ | When set, makes the IdP authoritative for the admin role. On **every** login, the user is promoted to `admin` if this group is listed in the group claim; an admin whose claim does not list it is demoted to the default role (or to `user` when the default is `admin`); anyone else keeps their role. If the claim is missing altogether the role is left unchanged. See [Group-based role mapping](#group-based-role-mapping). |
| `BINDERY_OIDC_GROUP_CLAIM` | `groups` | Top level claim name Bindery reads the user's groups from, looked up in the ID token first and then the userinfo document. A nested claim is not supported, so map the groups to a top level claim at the IdP — used for both `BINDERY_OIDC_ADMIN_GROUP` role mapping and the per-provider `allowed_groups` login filter. Override for IdPs that put groups under a non-standard claim (e.g. `roles`). |
| `BINDERY_OIDC_<ID>_CLIENT_SECRET` | _(unset)_ | Supplies the client secret for the provider with that id, so it never has to be stored in the database or its backups. See [Client secret from the environment](#client-secret-from-the-environment). |
| `BINDERY_OIDC_<ID>_ISSUER` | _(unset)_ | Optional. Binds that provider's environment secret to one issuer. Always set it next to the secret variable. See [Bind the secret to an issuer](#bind-the-secret-to-an-issuer). |
| `BINDERY_ALLOW_LAN_OIDC` | _(off)_ | Set to `true`/`1` to lift the SSRF guard on the OIDC discovery probe. A private LAN issuer such as an on-prem Keycloak on an RFC1918 address already works without this; the variable is only needed for a loopback, link-local or cloud-metadata address, which in practice means an OIDC provider running on the Bindery host itself. It restores the historical behaviour where any issuer URL an admin types is fetched verbatim. |

## Client secret from the environment

A provider's client secret can come from the environment instead of the Settings screen. This suits Docker and Podman secrets, Kubernetes Secrets and secret injectors, and keeps the secret out of the database and every backup.

The variable is `BINDERY_OIDC_<ID>_CLIENT_SECRET`. `<ID>` is the provider id in upper case, with every character that is not `A` to `Z` or `0` to `9` replaced by an underscore:

| Provider id | Variable |
|-------------|----------|
| `keycloak` | `BINDERY_OIDC_KEYCLOAK_CLIENT_SECRET` |
| `my-idp` | `BINDERY_OIDC_MY_IDP_CLIENT_SECRET` |
| `auth-entik2` | `BINDERY_OIDC_AUTH_ENTIK2_CLIENT_SECRET` |

How it behaves:

- When the variable is set and not empty, it wins over any stored secret everywhere the secret is used: the login redirect and the code exchange. It is read on each login, but an injected environment variable only changes when the process restarts. The value is sent exactly as given, so a trailing newline from a secret file is part of the secret; strip it when you create the file.
- Nothing is written to the database for that provider. A save from the Settings screen or `PUT /api/v1/auth/oidc/providers` ignores any `client_secret` in the request. A secret that was stored before the variable was set stays in the database, and in backups, until you delete and re-add the provider; it is left as it is while the issuer stays the same, so removing the variable later falls back to it. If you change the issuer of a provider that has the variable set, the stored secret is cleared, because it belongs to the old issuer.
- The provider list (admin only) reports `client_secret_from_env` and `client_secret_env_var`. The Settings form then shows the secret field disabled with "Set via environment variable" and the variable name. The secret itself is never returned to anyone.
- A provider with the variable set can be created through the API with no `client_secret`. The Settings form still asks for one when you add a provider, because it cannot know the id yet. Type any placeholder; it is discarded. Editing afterwards needs nothing.
- Two ids that become the same name, such as `my-idp` and `my_idp`, cannot both be saved: Bindery refuses the save, so one provider can never be handed another provider's secret. New provider ids are limited to `a-z`, `0-9`, `_` and `-` (up to 32 characters) and need at least one letter or digit.
- The `_CLIENT_SECRET` suffix keeps these names apart from the other `BINDERY_OIDC_*` settings, for example `BINDERY_OIDC_EMAIL_LINK`.

### Bind the secret to an issuer

Set `BINDERY_OIDC_<ID>_ISSUER` (same `<ID>` rule as above, for example `BINDERY_OIDC_KEYCLOAK_ISSUER`) to the issuer URL the secret belongs to. **Always set it when you set the secret variable.**

- **Unset: the secret is not bound.** Anyone who can save OIDC providers (an admin) can then point that provider at an issuer they control, and Bindery will send them the secret during the login code exchange. Stored secrets are protected from this, because changing the issuer demands a new secret; an environment secret is only protected when this variable is set.
- **Set:** the environment secret is used only while the provider's issuer equals this value. The comparison trims whitespace and one trailing slash on both sides, and is otherwise exact and case sensitive, so `https://kc.example.com/realms/home/` matches `https://kc.example.com/realms/home` but `https://KC.example.com/realms/home` does not.
- **On a mismatch** the environment secret is not used (Bindery falls back to the stored value, which is empty for a provider that never had one), and a warning naming the provider and the variable is logged once. The values are never logged.
- `PUT /api/v1/auth/oidc/providers` answers `400` for any provider, new or edited, whose issuer is not the bound one, and the error names the variable. To move a provider to another issuer, change this variable and restart Bindery first.
- The admin provider list reports `client_secret_issuer_bound` and `client_secret_issuer_env_var`, and the Settings form shows the issuer as read only with the variable name.

## Redirect URL construction

The callback URL registered in your IdP must exactly match what Bindery sends during the authorization redirect. Bindery constructs it as:

```
<base-url>/api/v1/auth/oidc/<provider-id>/callback
```

### Redirect base URL resolution

Bindery picks the `<base-url>` per request, in this order:

1. **`BINDERY_OIDC_REDIRECT_BASE_URL`** — if set, this wins unconditionally. Use this for path-prefix deploys (`https://example.com/bindery`) or any case where forwarded headers don't reflect the public URL the IdP will see.
2. **`X-Forwarded-Proto` + `X-Forwarded-Host`** — if `BINDERY_TRUSTED_PROXY` is configured *and* the immediate peer is in that CIDR list, Bindery uses the forwarded headers. Untrusted peers can't influence the URL — their headers are ignored.
3. **`r.Host`** — direct-access fallback. The scheme comes from the TLS connection only. `X-Forwarded-Proto` is ignored on this path on purpose, because an untrusted caller could otherwise downgrade the callback scheme. Suitable for development; not what you want behind a proxy.

Even from a trusted peer, the forwarded values must look right before they are used (#1640): `X-Forwarded-Proto` has to be `http` or `https`, and `X-Forwarded-Host` has to be a plain host with an optional port (`bindery.example.com`, `bindery.example.com:8443`, `[2001:db8::1]:8443`). A value with a path, userinfo, a scheme, spaces, a comma list or a bad port is ignored and the request's own `Host` is used instead. That matters when a proxy forwards a client supplied `X-Forwarded-Host` instead of setting it itself. If your redirect URL suddenly shows the internal hostname, check what your proxy sends, or set `BINDERY_OIDC_REDIRECT_BASE_URL`.

The preview in the OIDC settings reads `GET /api/v1/auth/oidc/redirect-base`, which needs an admin (a session, the API key, or an auth mode that admits you as the admin). Other users get `403`. The login page does not call it.

For typical reverse-proxy deploys (Traefik, nginx, Caddy, Kubernetes Ingress) where `BINDERY_TRUSTED_PROXY` already needs to be set for proxy-auth or X-Forwarded-For trust, you can leave `BINDERY_OIDC_REDIRECT_BASE_URL` unset and the redirect URL will track the public hostname automatically.

**Path-prefix example** (Bindery mounted at `/bindery/`):

```
BINDERY_OIDC_REDIRECT_BASE_URL=https://example.com/bindery
# → callback: https://example.com/bindery/api/v1/auth/oidc/<id>/callback
```

The auto-derive path doesn't know about path prefixes — when Bindery is mounted under a sub-path, set the env var explicitly.

### Pinning across the flow

The base URL Bindery resolves at `/login` is stored in the (HttpOnly, short-lived) flow cookie and replayed at `/callback`, so the `redirect_uri` in the token exchange always matches the value the IdP saw at the authorize request. If the proxy chain changes between the two hops (extremely unusual), the callback would still use the originally-resolved URL.

The flow cookie is signed with the install's session secret and is bound to the provider the login was started for, so a cookie Bindery did not mint is refused and a flow started for one provider cannot be completed against another. Two consequences worth knowing: a login already in flight when you upgrade, or when you rotate the session secret twice in quick succession, fails once and works on retry; and an install with no session secret cannot start an OIDC login at all, which is the same condition that already stops it issuing sessions.

**On HTTPS the flow cookie is named `__Host-bindery_oidc_flow`.** The prefix is what protects the login against being started by someone else. Signing only stops a cookie being forged, and forging was never required: the login endpoint has to be reachable without a session, because the trip to your IdP happens before you have one, so anyone can ask Bindery for a genuine flow cookie. The attack is to start a real login as the attacker, plant that real cookie in your browser, and send you the callback link, at which point you are signed in to their account and anything you save lands somewhere they can read.

A browser will not store a `__Host-` cookie unless it is `Secure`, has `Path=/`, and carries no `Domain`, and it will not let a plain HTTP response set one at all. That removes both ways the cookie could be planted: another host under your domain cannot scope a cookie onto Bindery, and a plaintext hop cannot inject one. On HTTPS, Bindery accepts the flow cookie **only** under the prefixed name, so a cookie planted under the old name is ignored.

`__Host-` requires `Path=/`, so on HTTPS the cookie is sent on every same-origin request rather than only under `/api/v1/auth/oidc`. It stays HttpOnly and expires after ten minutes.

**Plain HTTP installs cannot use this.** `__Host-` implies `Secure`, so an install served over HTTP keeps the old cookie name and remains open to the attack above. Put Bindery behind TLS if it is reachable by anyone you do not trust, or set `BINDERY_COOKIE_SECURE=always` if you terminate TLS at a proxy that Bindery cannot see.

For example, with `BINDERY_OIDC_REDIRECT_BASE_URL=https://bindery.example.com` and provider id `google`:

```
https://bindery.example.com/api/v1/auth/oidc/google/callback
```

## Adding a provider

Providers are configured in **Settings → General → Security → SSO / OIDC Providers** (admin only). Each provider has:

| Field | Description |
|-------|-------------|
| `id` | Short identifier used in callback URL path (e.g. `google`, `authelia`). |
| `name` | Display name shown on the login button. |
| `issuer` | OIDC discovery URL base (e.g. `https://accounts.google.com`). |
| `client_id` | From your IdP app registration. |
| `client_secret` | From your IdP app registration. Stored in the `settings` table, so treat the database as sensitive, or supply it from the environment instead (see [Client secret from the environment](#client-secret-from-the-environment)). |
| `scopes` | JSON array of scope strings (e.g. `["openid", "email", "profile"]`). The Settings form takes them space separated and converts. |
| `allowed_groups` | Optional JSON array of IdP groups or roles allowed to log in (e.g. `["bindery-users"]`). Omitted or empty allows every authenticated user. The Settings form takes one group per line. |

**Edit** on a saved provider opens the same form filled in, so you can change anything but the `id` in place. Leave the client secret blank to keep the saved one, unless you change the issuer: a new issuer needs its client secret again, and Bindery refuses the save without one rather than send the saved secret to a different IdP. Saving any change in this section sends every provider back with all its stored fields, and Bindery refuses a save that would clear a saved provider's `issuer` or `client_id`. A save that leaves the `allowed_groups` key out (or sends `null`) keeps the stored groups; only an explicit `[]` clears them, which the form sends when you empty the list. Earlier versions sent the other providers back with those fields blank, so adding or removing one provider in the form wiped the issuer, client id, scopes and `allowed_groups` of all the others: if a provider stopped working after such a change, edit it and fill them in again, with its client secret.

Providers can also be set directly via the `settings` table key `auth.oidc.providers` (JSON array) for scripted deploys.

## Auth policy controls

Three env vars govern who can log in and how accounts are created. All default to backwards-compatible values — existing deployments are unaffected.

### SSO-only mode (disable local password login)

```
BINDERY_LOCAL_AUTH_ENABLED=false
```

With this set, `POST /auth/login` returns `403 Forbidden` and the OIDC providers are the only way in to the web UI. The admin user-create API is also blocked. The login page hides the username/password form; if no OIDC providers are configured it shows "Contact your administrator for access".

**Before** setting this: ensure at least one OIDC provider is configured and working, and that you can authenticate through it. There is no break-glass override — if you lock yourself out, you must restart with `BINDERY_LOCAL_AUTH_ENABLED=true` to recover.

#### What SSO-only mode leaves open: OPDS

The flag covers the web login form and `POST /auth/login`. It does not cover the OPDS catalogue. Reading apps cannot follow an OIDC redirect, so `/opds` keeps accepting an account's username and password over HTTP Basic, and that is how readers work on an SSO-only install.

In practice this means an account that has a password can still browse the catalogue and download book files with that password, without going through your identity provider. Disabling or removing the person at the IdP stops their web sign in but not this.

Which accounts have a password:

- An account auto-provisioned on a first OIDC sign in has no password, so Basic can never match it.
- An account an admin created (`POST /api/v1/auth/users`), and the account from first-run setup, has the password it was given.
- Any account that an admin later ran **Reset password** on has that password.

Accounts with the `requester` role are refused by OPDS (`403`) whatever they sign in with.

To cut an account off from OPDS as well, do one of these:

- **Reset its password** to a long random value nobody keeps: the **Reset password** button on the **Users** page, or `PUT /api/v1/auth/users/{id}/reset-password`. The old password stops working at once and the account's existing sessions end. Bindery has no way to blank a password or to disable an account, so replacing the password is the closest thing.
- **Change its role to `requester`** on the **Users** page, if the person should keep requesting books but not read or download.
- **Delete the account** on the **Users** page, or `DELETE /api/v1/auth/users/{id}`.

OPDS also accepts the API key, which is unaffected by this flag. See the [OPDS sign in order](Calibre-Windows-Desktop-Wiki.md#how-opds-decides-who-may-in) for the full list of what `/opds` accepts.

### Preventing account self-registration via OIDC

```
BINDERY_OIDC_AUTO_PROVISION=false
```

By default, any user who authenticates via a configured OIDC provider gets a Bindery account created for them automatically. Setting this to `false` requires the admin to pre-create accounts (via `POST /api/v1/auth/users`) before users can log in for the first time. First-time logins from an unknown `(issuer, sub)` pair receive `403 access denied: account not provisioned`.

Useful for closed deployments where you control the user list explicitly.

### Linking OIDC identities to existing local accounts

```
BINDERY_OIDC_EMAIL_LINK=true
```

When `BINDERY_OIDC_EMAIL_LINK=true`, Bindery tries to match an unrecognised OIDC login to an existing account by email address before deciding whether to auto-provision or deny. If the IdP asserts `email_verified` is true and the email in the ID token matches a local account's email, the OIDC identity is permanently linked to that account (`oidc_issuer` / `oidc_sub` updated) and the user is logged in.

This is a one-time migration path: once linked, the `(issuer, sub)` pair is stored and subsequent logins bypass the email check. If the email doesn't match any account, the normal auto-provision / deny logic continues.

**Security note:** Bindery only links when the IdP asserts `email_verified` is true; an absent or false claim is treated as unverified and the login falls through to normal provisioning by subject. That guard still depends on the IdP being honest about verification, so only enable this for providers you trust to verify addresses.

### OIDC role mapping

By default every auto-provisioned OIDC user gets the `user` role and must be promoted to `admin` manually (via a local admin session or `PUT /api/v1/auth/users/{id}/role`). Three opt-in env vars remove that friction.

#### Default role for new OIDC users

```
BINDERY_OIDC_DEFAULT_ROLE=admin
```

Sets the role assigned at auto-provision time. Valid values are `user` (default), `admin` and `requester`; any other value falls back to `user`, silently, so check the spelling. Use `admin` for single-admin homelab deployments so the one operator is an admin immediately. Use `requester` for an instance shared with people who should only ask for books: see [Requester](multi-user.md#requester).

This only affects **new** accounts at creation time. It does not change the role of users who already exist.

#### Group-based role mapping

```
BINDERY_OIDC_ADMIN_GROUP=bindery-admin
BINDERY_OIDC_GROUP_CLAIM=groups
```

When `BINDERY_OIDC_ADMIN_GROUP` is set, the **IdP becomes authoritative for the admin role**. On every login Bindery reads the configured group claim and:

- promotes the user to `admin` if the group is listed in the claim,
- demotes an `admin` to the configured `BINDERY_OIDC_DEFAULT_ROLE` if the claim is present and does not list it (to `user` when that default is itself `admin`, so leaving the group always takes admin away),
- leaves a `user` or `requester` who is not in the group with the role they already have, or
- **leaves the role exactly as it is** if the claim is missing altogether.

The group decides admin and nothing below it. Whether a non admin is a `user` or a `requester` is set by the default role at their first login and by an admin afterwards, and group sync does not undo it: a requester outside the admin group stays a requester at every login.

That last case is the important one. A claim the IdP never sends says nothing about whether this user is an admin, so acting on it as a denial would take your own admin rights away the next time you logged in. Bindery logs `oidc: group claim absent, leaving role unchanged` instead — if you see that line, the IdP is not sending the claim and role mapping is doing nothing at all.

Bindery looks for the claim in the ID token first, then in the **userinfo document**. Several IdPs, Authelia and Okta and Auth0 among them, do not put `groups` in the ID token by default and serve it only from userinfo; requesting the `groups` scope is often not enough on its own. Where a claim appears in both, the ID token wins, because it is signed and bound to the login nonce. A userinfo document whose `sub` does not match the ID token's is discarded entirely.

`BINDERY_OIDC_GROUP_CLAIM` (default `groups`) names the top level claim; override it for IdPs that emit groups under a different name. A nested claim such as Keycloak's `resource_access.bindery.roles` cannot be reached, so map the groups to a top level claim at the IdP.

The group claim's value shape varies between IdPs — Bindery handles both forms:

- a **JSON array of strings** (`["bindery-admin","staff"]`) — Authentik, Keycloak with a groups mapper;
- a **single string** with several groups separated by spaces and/or commas (`"bindery-admin staff"` or `"bindery-admin,staff"`) — some Keycloak/Authelia role-string configs.

Group name matching is exact and case-sensitive.

> **Important:** while `BINDERY_OIDC_ADMIN_GROUP` is set it **overrides** any manual change to or from `admin` made via `PUT /api/v1/auth/users/{id}/role` for OIDC users. A manual promotion to admin, or demotion from it, is reverted on the user's next login to whatever the IdP group membership dictates. This is intentional: manage the admin role in the IdP, not in Bindery, when group mapping is enabled. A change between `user` and `requester` is kept. The last admin demotion guard is also bypassed for this IdP driven sync, so removing a user from the admin group always takes effect.

#### Avoiding the SSO-only lockout trap

If `BINDERY_LOCAL_AUTH_ENABLED=false` and Bindery has **zero admin users** at the time an OIDC user is being provisioned, that user is automatically promoted to `admin`. This mirrors the local-auth `PromoteFirstUser` behaviour and removes the trap where disabling local auth before promoting any admin leaves the instance with no way in.

The fallback is guarded by a one-shot flag (`auth.oidc.first_admin_promoted` in the settings table): once it fires, deleting every admin later will **not** silently re-promote the next OIDC login. The fallback also does nothing when local auth is still enabled (you have a recovery path) or when `BINDERY_OIDC_DEFAULT_ROLE=admin` (every new user is already an admin).

### Scenario: fully managed SSO deployment

```
BINDERY_LOCAL_AUTH_ENABLED=false
BINDERY_OIDC_AUTO_PROVISION=false
```

Only users who already exist can sign in to the web UI, and only through OIDC. **Create the accounts first.** `POST /api/v1/auth/users` is refused with `403 local accounts are disabled` while `BINDERY_LOCAL_AUTH_ENABLED=false`, so the working order is: start with local auth enabled, create every account (each needs a password of at least 8 characters; the web UI will not accept it once local auth is off, but OPDS still does, so treat it as a real credential, see [What SSO-only mode leaves open](#what-sso-only-mode-leaves-open-opds)), then set `BINDERY_LOCAL_AUTH_ENABLED=false` and restart. Setting both variables on a fresh install leaves no way in at all. First-run setup (`POST /api/v1/auth/setup`) is refused with `403` while local auth is disabled and an OIDC provider or proxy mode is configured, and `/auth/status` reports `setupRequired: false`, so the UI goes to the login page. With no provider configured setup stays available. Pair this with `allowed_groups` on the provider to further restrict who can authenticate.

### `client_secret` write-only semantics

`client_secret` is **never returned** by `GET /api/v1/auth/oidc/providers` — it is write-only. `PUT /api/v1/auth/oidc/providers` (admin only) replaces the whole provider array and uses secret-preservation semantics, so the Settings UI (which only fetches public config) cannot accidentally blank a secret it never had access to:

| `client_secret` in PUT body | Effect |
|-----------------------------|--------|
| Non-empty string | Secret updated to the new value |
| Empty string `""` or field absent | Existing secret preserved unchanged |
| Empty string on a provider id that is not already stored | Rejected with `400 client_secret required for new provider: <id>` |
| Empty string with an `issuer` other than the stored one | Rejected with `400 client_secret required when the issuer changes: <id>`, so the stored secret never goes to another IdP |

`allowed_groups` works the same way: left out (or `null`) on a stored provider keeps the stored groups, and only an explicit `[]` clears them. A PUT that blanks the `issuer` or `client_id` of a stored provider is rejected with `400`.

To rotate a secret, PUT the whole array back with the new value. There is no per-provider path and no POST:

```bash
curl -X PUT http://bindery:8787/api/v1/auth/oidc/providers \
  -H "X-Api-Key: <admin-key>" \
  -H "Content-Type: application/json" \
  -d '[{"id": "google", "name": "Google", "issuer": "https://accounts.google.com", "client_id": "<client-id>", "client_secret": "<new-secret>", "scopes": ["openid", "email", "profile"]}]'
```

Send every provider you want to keep in the array: omitting one deletes it. To update scopes or groups without disturbing a secret, omit `client_secret` from that provider entry entirely.

## Google

1. Go to [Google Cloud Console → APIs & Services → Credentials → Create OAuth 2.0 Client](https://console.cloud.google.com/apis/credentials).
2. Application type: **Web application**.
3. Authorized redirect URIs: `https://bindery.example.com/api/v1/auth/oidc/google/callback`.
4. Add provider in Bindery:

```json
{
  "id": "google",
  "name": "Google",
  "issuer": "https://accounts.google.com",
  "client_id": "<your-client-id>.apps.googleusercontent.com",
  "client_secret": "<your-client-secret>",
  "scopes": ["openid", "email", "profile"]
}
```

## GitHub (via Dex)

GitHub's OAuth2 implementation does not expose an OIDC discovery endpoint, so Bindery cannot use it directly. The recommended bridge is [Dex](https://dexidp.io/) with its GitHub connector.

**1. Register a GitHub OAuth App** at github.com → Settings → Developer settings → OAuth Apps. Set the callback URL to your Dex instance: `https://dex.example.com/callback`.

**2. Configure Dex:**

```yaml
# dex/config.yaml
issuer: https://dex.example.com

connectors:
  - type: github
    id: github
    name: GitHub
    config:
      clientID: <github-oauth-app-client-id>
      clientSecret: <github-oauth-app-client-secret>
      redirectURI: https://dex.example.com/callback
      orgs:
        - name: your-github-org   # optional: restrict to org members

staticClients:
  - id: bindery
    secret: <dex-client-secret>
    name: Bindery
    redirectURIs:
      - https://bindery.example.com/api/v1/auth/oidc/github/callback
```

**3. Add provider in Bindery:**

```json
{
  "id": "github",
  "name": "GitHub",
  "issuer": "https://dex.example.com",
  "client_id": "bindery",
  "client_secret": "<dex-client-secret>",
  "scopes": ["openid", "email", "profile"]
}
```

The `sub` claim in Dex's tokens is the GitHub user ID (numeric, stable — does not change on username rename).

## Authelia

Authelia exposes a native OIDC provider in v4.34+. Register a client:

```yaml
# authelia/configuration.yml
identity_providers:
  oidc:
    clients:
      - id: bindery
        secret: '$plaintext$<your-secret>'
        authorization_policy: one_factor
        redirect_uris:
          - https://bindery.example.com/api/v1/auth/oidc/authelia/callback
        scopes:
          - openid
          - email
          - profile
          - groups
```

Authelia serves `groups` and `preferred_username` from its userinfo endpoint but does not put them in the ID token unless you say so. Bindery reads userinfo too, so the config above is enough. If you would rather have the claims in the ID token as well, add a claims policy (Authelia 4.39+; check your version's docs, the key moved between releases):

```yaml
identity_providers:
  oidc:
    claims_policies:
      bindery:
        id_token:
          - groups
          - preferred_username
    clients:
      - client_id: bindery
        claims_policy: 'bindery'
        # ...rest of the client config unchanged
```

Without either the userinfo lookup or this policy, `allowed_groups` rejects every login and `BINDERY_OIDC_ADMIN_GROUP` can never promote anyone.

Bindery provider config:

```json
{
  "id": "authelia",
  "name": "Authelia",
  "issuer": "https://auth.example.com",
  "client_id": "bindery",
  "client_secret": "<your-secret>",
  "scopes": ["openid", "email", "profile", "groups"],
  "allowed_groups": ["bindery-users"]
}
```

## Authentik

1. In Authentik admin, create a **Provider → OAuth2/OpenID Provider**.
2. Set redirect URI: `https://bindery.example.com/api/v1/auth/oidc/authentik/callback`.
3. Create an **Application** linked to the provider.

```json
{
  "id": "authentik",
  "name": "Authentik",
  "issuer": "https://auth.example.com/application/o/<app-slug>/",
  "client_id": "<your-client-id>",
  "client_secret": "<your-client-secret>",
  "scopes": ["openid", "email", "profile"]
}
```

## Keycloak

1. In the Keycloak admin console, select your realm and go to **Clients → Create client**.
2. **Client type:** OpenID Connect. **Client ID:** `bindery`.
3. Enable **Client authentication** (confidential client).
4. Under **Valid redirect URIs**, add: `https://bindery.example.com/api/v1/auth/oidc/keycloak/callback`.
5. Save, then go to the **Credentials** tab and copy the client secret.
6. To restrict login to a specific group, create a Keycloak group (e.g. `bindery-users`), assign users to it, and map it to the token via **Client scopes → groups** mapper.

Add provider in Bindery:

```json
{
  "id": "keycloak",
  "name": "Keycloak",
  "issuer": "https://keycloak.example.com/realms/<your-realm>",
  "client_id": "bindery",
  "client_secret": "<your-secret>",
  "scopes": ["openid", "email", "profile", "groups"],
  "allowed_groups": ["/bindery-users"]
}
```

The `issuer` must include the realm path. Keycloak groups in the token are prefixed with `/` (e.g. `/bindery-users`) — match this exactly in `allowed_groups`.

## JWKS caching

Bindery caches the IdP's JWKS (public keys) to avoid a round-trip to the identity provider on every token validation. The cache is refreshed automatically on cache miss or key rotation. This means:
- Token validation is fast and does not hit the IdP per-request.
- If you rotate IdP signing keys, Bindery will re-fetch on the next cache miss (typically within minutes).

## Provider load status and recovery

Bindery performs OIDC discovery (`<issuer>/.well-known/openid-configuration`) when providers are loaded — at startup, whenever an admin saves the provider list, and again for any provider that failed (see below). If discovery fails for a provider (e.g. the IdP is briefly unreachable while Bindery's pod is starting), the provider is recorded as **failed** instead of being dropped silently. Two consequences:

1. `GET /api/v1/auth/oidc/providers` returns a `status` block per provider:

    ```json
    [
      {
        "id": "authentik",
        "name": "Authentik",
        "issuer": "https://auth.example.com/application/o/bindery/",
        "client_id": "...",
        "scopes": ["openid", "email", "profile"],
        "status": { "state": "ok" }
      },
      {
        "id": "google",
        "name": "Google",
        "issuer": "https://accounts.google.com",
        "client_id": "...",
        "scopes": ["openid", "email", "profile"],
        "status": {
          "state": "failed",
          "last_error": "oidc discovery for \"https://accounts.google.com\": context canceled",
          "last_attempt": "2026-05-05T22:25:42Z"
        }
      }
    ]
    ```

2. A failed provider recovers by itself. No restart and no settings save is needed:

    - Bindery retries discovery in the background, 5 seconds after the first failure and then with a delay that doubles up to 2 minutes, until it succeeds.
    - Reading the provider list (which the login page does) and following a sign in button also start a retry. Neither starts one within 10 seconds of the previous attempt, and only one attempt per provider runs at a time, so these unauthenticated routes cannot be used to hammer the identity provider. The list does not wait for the retry. The sign in button does.
    - Each discovery attempt gives up after 15 seconds, including the ones at startup.

    `last_error` and `last_attempt` are updated by each attempt for the admin to inspect.

On the login page a provider in `ok` state has a **Sign in with X** button. A failed one is listed under "Single sign on is temporarily unavailable" with a **Try again with X** button. If the identity provider is still unreachable, `GET /api/v1/auth/oidc/<id>/login` redirects back to `/login?sso=unavailable`, which shows a message and carries no error detail. This applies in SSO only mode too: "Contact your administrator for access" appears only when no sign in method is configured at all.

`GET /api/v1/auth/oidc/providers` is public so the login page can draw its buttons, and what it returns depends on who asks. An admin (a session, the API key, or an auth mode that admits the caller as the admin) gets everything shown above. Anyone else gets `id`, `name`, `issuer`, `client_id`, `scopes` and `status.state` only: no `allowed_groups`, and no `last_error` or `last_attempt`, because the error text is a raw lookup or connect failure that can name internal hosts. Read the discovery error from the settings screen, or call the endpoint with the API key.

## Multi-provider note: sub re-use

Two different IdPs can emit the same `sub` value for different users. Bindery's user mapping key is `(issuer, sub)`, not `sub` alone — so collisions across providers are impossible by design.

## Session and logout caveat

OIDC logout from the IdP does **not** immediately log the user out of Bindery. This is a known limitation.

Bindery issues its own HMAC-signed session cookie when OIDC login succeeds. That cookie is independent of the IdP session — revoking the IdP session, signing out of the IdP, or disabling the user in the IdP has no effect on the Bindery cookie until it expires naturally. An OIDC login always gets the long session, 30 days, because there is no "Remember me" choice on the provider round trip.

**Mitigations:**

- **Force global logout.** Rotate the session secret in **Settings → General → Security → Rotate session secret**. One rotation keeps the previous secret valid for a rotation window, so nobody is dropped mid session; rotate a second time to stop every cookie signed under the original secret. Use for security incidents.
- **Evict one user.** Reset that user's password with `PUT /api/v1/auth/users/{id}/reset-password`. It bumps their session epoch, which invalidates every cookie they hold without touching anyone else. A password change by the user themselves does the same thing.
- **Sign out one device.** Logging out of Bindery on that device revokes its session on the server, so a copy of the cookie stops working too, while the user's other devices stay signed in. Revoking some other device remotely, from a list of sessions, is not built.
- Session lifetime itself is fixed in the binary at 12 hours, or 30 days with "Remember me", and there is no setting for it.

## Client secret storage

OIDC client secrets entered in Settings are stored as plaintext in the `settings` table — the same posture as indexer API keys and download client passwords. This is an accepted trade-off for a self-hosted application: all sensitive values are in one place, and protecting the database file protects everything.

**What this means in practice:**
- Anyone with read access to `bindery.db` can extract OIDC client secrets.
- Protect the database file: `chmod 600 /config/bindery.db`, ensure the volume mount is not world-readable, and restrict `kubectl exec` / `docker exec` access to the container.
- The Bindery backup API (`POST /api/v1/backup`) creates a copy of the database — treat backup files with the same care.

To keep a client secret out of the database and its backups, supply it with `BINDERY_OIDC_<ID>_CLIENT_SECRET`, see [Client secret from the environment](#client-secret-from-the-environment).

## Helm / Kubernetes

```yaml
# values.yaml
env:
  BINDERY_OIDC_REDIRECT_BASE_URL: "https://bindery.example.com"
```

Provider configuration lives in the database (Settings UI or `settings` table), not in the Helm chart, to avoid storing client secrets in values files.

## Rollback

Migration `024_oidc.sql` is additive-only (nullable columns). Rolling back the binary is safe — the columns remain in place and are ignored by older versions.

## See also

- [docs/troubleshooting-auth.md](troubleshooting-auth.md) — consolidated symptom→cause→fix table for all auth phases

## Troubleshooting

| Symptom | Cause | Fix |
|---------|-------|-----|
| Browser loops between Bindery login and IdP without completing | `BINDERY_OIDC_REDIRECT_BASE_URL` mismatch — IdP receives a callback URL that doesn't match its registration | Set `BINDERY_OIDC_REDIRECT_BASE_URL` to the exact public URL your proxy exposes (including scheme, domain, and any path prefix). The value must match the redirect URI registered in your IdP character-for-character. See [Redirect URL construction](#redirect-url-construction). |
| `redirect_uri_mismatch` error from IdP on callback | Callback URL sent by Bindery does not match the URI registered in the IdP | Same cause as redirect loop. Confirm `BINDERY_OIDC_REDIRECT_BASE_URL` is set and correct. Copy the exact URL from the IdP error message and register it. |
| `missing flow cookie`, `invalid flow state` or `state mismatch` on callback, or `token exchange failed` with `nonce mismatch` in the log | The flow cookie set during the login redirect was lost or altered before the callback arrived | Two common causes: (1) reverse proxy strips `Set-Cookie` response headers — ensure `Set-Cookie` passes through unchanged; (2) login and callback served on different domains or subdomains — the session cookie won't be sent cross-domain. Both must use the same origin. With path-prefix deployments, verify the cookie `Path` attribute is not restricted. |
| `invalid_client` or `unauthorized_client` from IdP on callback | Client ID / secret mismatch, or redirect URI not registered | Verify the redirect URI in your IdP exactly matches `<BINDERY_OIDC_REDIRECT_BASE_URL>/api/v1/auth/oidc/<id>/callback`. Check client ID and secret. |
| Login button does not appear on login page | Provider not configured, or OIDC settings not saved | Check **Settings → General → Security → SSO / OIDC Providers**. Verify the provider record has `issuer`, `client_id`, `client_secret` set. |
| Callback answers `token exchange failed` and the log says `id token issued by a different provider` | Bindery's configured `issuer` does not match the `iss` claim in the ID token | The log line `oidc: token exchange failed` shows the expected and received issuer. For Keycloak, issuer includes the realm: `https://keycloak.example.com/realms/<realm>`. For Authentik, it includes the app slug. |
| Two different real users map to the same Bindery account | Two providers emitting the same `sub` for different people | This cannot happen — Bindery keys on `(issuer, sub)`, not `sub` alone. If it does occur, file a bug. |
| OIDC logout from IdP doesn't log out of Bindery | Session cookie is independent of IdP session; an OIDC cookie always has the 30 day TTL | Rotate the session secret in **Settings → General → Security** twice to invalidate every session signed under the old secret. To evict one account, reset that user's password, which bumps their session epoch. |
| `connection refused` or timeout fetching discovery URL | IdP not reachable from the Bindery container/pod | Check network policy / firewall. Bindery must reach `<issuer>/.well-known/openid-configuration`. The image has no shell or `curl`, so test from another container or pod on the same network. |
| JWKS fetch fails after IdP key rotation | Stale cached JWKS | No action needed: the key set re-fetches when it sees a key id it does not hold. If logins keep failing after a rotation, the IdP is serving a key the token was not signed with. Restarting Bindery does not change the behaviour. |
| `allowed_groups` filter blocks all users | Group claim name or format differs from config value | Read the log line `oidc: login rejected by AllowedGroups policy`: `claim_present=false` means the IdP sent no group claim, otherwise compare the names with `allowed_groups`. Keycloak groups are prefixed with `/` (e.g. `/bindery-users`); match this exactly. |
| Login page shows "Contact your administrator for access" with no login form | `BINDERY_LOCAL_AUTH_ENABLED=false` and no OIDC providers configured | Either configure an OIDC provider or restart with `BINDERY_LOCAL_AUTH_ENABLED=true` to restore local login. |
| OIDC login returns 403 "account not provisioned" | `BINDERY_OIDC_AUTO_PROVISION=false` and no account pre-created for this OIDC identity | Admin must create an account for this user first (`POST /api/v1/auth/users`, which needs `BINDERY_LOCAL_AUTH_ENABLED=true` at the time of the call), then ask the user to log in again. Or set `BINDERY_OIDC_AUTO_PROVISION=true` to allow self-registration. |
| First OIDC login creates a duplicate account instead of linking to existing local account | `BINDERY_OIDC_EMAIL_LINK=false` (default) | Set `BINDERY_OIDC_EMAIL_LINK=true` to link by email on first login. After enabling, the next login attempt will link if the email matches. Existing duplicate account must be removed manually if already created. |
