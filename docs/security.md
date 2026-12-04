# Nova security model

Nova's port (default 8787) is meant to be published to the internet through a
Cloudflare Tunnel, so the web UI and API are treated as internet-facing.

## Who can do what

| Principal | How it authenticates | Role |
|---|---|---|
| master token | `api_token` in `nova.json`, `Authorization: Bearer` | admin |
| minted token | `nova_…` value shown once at creation; only its SHA-256 is stored | admin or agent |
| web user | username + password (bcrypt), optional TOTP 2FA, cookie session | admin or agent |
| Roku channel | its own agent token (`channel_token`), baked into the channel zip | agent |
| LAN client without token | **denied** unless `security.allow_lan_unauthenticated` is true | agent |

Everything under `/api/v1`, `/mcp` and `/channel.zip` requires one of these.
Public: `/healthz`, `/api/v1/ping`, `/api/openapi.json`, the login page and
static assets, `POST /api/v1/auth/login`.

**admin** can do everything. **agent** gets todos, notes, notifications,
sidecard, events, TV control, scripts (run and save), YouTube browse data.
Agent is refused (`403`) on: config, users, tokens, channel install/remove and
the zip, watchdog settings, updates, service status, mirror configuration,
schedules (creating or changing timed runs), the channel log, YouTube sign-in.
The check is in `adminOnly()` (`internal/api/auth.go`) and runs before every
handler.

## First run

On an empty database Nova creates user `admin` with a random password and
prints it to the console once together with the admin API token. That
password **must be changed at the first login**; until then the session can
only call the password endpoints. An admin-set password (Setup → Access →
set password) is temporary in the same way. Passwords: 8 characters minimum,
bcrypt cost 10.

## Sessions and CSRF

- Session id: 256 random bits, stored server-side, `HttpOnly`, `SameSite=Lax`,
  `Secure` when the request came over HTTPS (directly, or via
  `X-Forwarded-Proto` from a loopback peer when `trust_proxy_headers` is on).
- Idle expiry 7 days, absolute expiry 30 days, logout deletes the session;
  a password change ends every other session of that user.
- Every non-GET request made with a cookie must be same-origin:
  `Sec-Fetch-Site: same-origin`/`none`, else `Origin` (or `Referer`) must match
  the Host. Requests with none of these are rejected. Bearer tokens are exempt
  because a browser cannot attach them cross-site.
- A token in the query string (`?token=`) is accepted for GET only (images,
  EventSource).

## Brute force

Per client IP: 8 failed logins in 15 minutes lock `/login` for 15 minutes
(`security.login_*`); failed token authentications get five times that
budget. Locked requests answer `429` with `Retry-After`. Failures and lockouts
are logged. The client IP is the TCP peer unless the peer is loopback and
`trust_proxy_headers` is on, in which case `CF-Connecting-IP` /
`X-Forwarded-For` is used (that is how cloudflared on the same machine looks).

## Optional 2FA

Setup → Access → *Enable 2FA* returns a TOTP secret / `otpauth://` URL for
any authenticator app; it activates after one valid code. Login then needs
`code` as well; disabling needs password + code.

## Secrets

- `nova.json` holds the master token, channel token, Roku dev password,
  YouTube key/secret/refresh token and the optional GitHub token. It is
  written with mode 0600 and is gitignored. Rotate: change the value and
  restart (the channel token is re-minted automatically when missing).
- `GET /api/v1/config` returns `*_set: true/false` booleans, never the values.
  Tokens are listed by prefix only. The log file does not contain the token.
- The channel zip carries the agent-role channel token, never the admin token.

## Request surface

- Headers on every response: `X-Content-Type-Options: nosniff`,
  `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, a
  `Content-Security-Policy` with `script-src 'self'` (no inline scripts; the
  UI is plain files), `Cache-Control: no-store` on API responses.
- JSON bodies are capped at 1 MB; unknown fields are rejected on most
  endpoints; `ReadHeaderTimeout` 10 s, `ReadTimeout` 30 s, `IdleTimeout` 120 s,
  64 KB header cap. No directory listing, no pprof/debug endpoints.
- CORS allows any origin for bearer-token API use but never credentials, so
  cookies cannot be used cross-origin.

## TV, mirror, scripts, updater

- ECP requests only go to the configured TV IP. App ids must match
  `^[A-Za-z0-9_.:-]{1,64}$`; only `contentID`, `mediaType`, `nova`, `id`,
  `source` deep-link parameters (≤256 chars) are forwarded.
- Mirror URLs (plane mode) are admin configuration, never taken from a request.
- Scripts run in goja with no filesystem, network, shell, `require` or process
  access: the only globals are `tv`, `todos`, `notes`, `notifications`,
  `sidecard`, `schedule`, `console`, `sleep`. Deadline interrupt (10 s default,
  120 s max), call-stack cap, 500 host calls per run, log cap. Scheduling a
  script for later is admin-only.
- Updater: HTTPS only, hosts pinned to GitHub (API, release CDN), redirects
  checked, 200 MB cap, `SHA256SUMS` from the same release must match before
  the swap, and nothing downloaded is executed except the verified
  `nova.exe`. Repo must look like `owner/name`; default `drew7262/nova`.

## Deploying behind Cloudflare Tunnel

1. Keep `listen` on `127.0.0.1:8787` (or the firewall closed) and run
   `cloudflared` on the same machine pointing at `http://127.0.0.1:8787`.
   Nova then sees loopback peers and trusts `CF-Connecting-IP` and
   `X-Forwarded-Proto` (`security.trust_proxy_headers`, default on).
2. Put **Cloudflare Access** in front of the hostname as a second layer
   (email OTP / Google / GitHub identity). Nova's own login is still required.
3. The Roku TV talks to Nova over the LAN by IP. If `listen` is loopback only,
   add a second LAN listener or keep `listen: ":8787"` with the Windows
   firewall allowing only the LAN subnet.
4. Set `update.repo` to the public repo; no GitHub token is needed.

## What to rotate and when

- `api_token`: if it ever appeared in a log, chat or screenshot.
- Minted tokens: revoke in Setup → Access when an agent is retired.
- `channel_token`: delete the `roku-channel` token in Setup → Access; the next
  *Install / update on TV* mints a new one.
- Admin password / 2FA: on any suspicion; this ends all sessions.
- Roku dev password: on the TV (developer settings) and in Setup → Channel.

## CI

`go vet`, `go test ./...` (including the auth/CSRF/lockout/sandbox tests in
`internal/api/security_test.go` and `internal/scripts/sandbox_test.go`) and
`govulncheck ./...` run on every push and pull request.
