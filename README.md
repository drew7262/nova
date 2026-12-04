# Nova

Nova turns a Roku TV into a personal dashboard: a sideloaded SceneGraph
channel shows HDMI/app tiles, a todo list, notes and a big clock, and a small
Windows service (`nova.exe`) on the same LAN drives the TV over Roku ECP,
hosts the todo/notes API and web UI, and relaunches the dashboard whenever
the Roku home screen appears.

```
 phone / browser ──► http://<pc>:8787  (web UI + REST API + OpenAPI)
                          │  nova.exe (Go, single exe, SQLite)
                          │  ├─ watchdog: /query/active-app every 1 s → /launch/dev
                          │  └─ ECP: inputs, launch apps, volume, power
                          ▼
                  Roku TV :8060 (ECP)  ◄── Nova channel calls back to :8787 for data
                  Roku TV :80   (dev installer, receives channel.zip)
```

Tested on a TCL 55S41BR, Roku OS 15.3.4, Windows 11, Go 1.27.

## What the experiment showed

A channel **cannot** call ECP on its own TV: `http://127.0.0.1:8060`,
`localhost` and the TV's LAN IP all answer `403 ECP is not allowed from
loopback address`. So every input/volume/power action from the channel goes
through the PC server (`POST /api/v1/tv/...`), which is on the LAN and allowed.

## One-time TV setup

1. **Developer mode**: on the remote press Home ×3, Up ×2, Right, Left, Right,
   Left, Right. Enable the installer, accept the agreement, set a dev password.
   Note the IP the TV shows.
2. **Settings → System → Advanced system settings → Control by mobile apps →
   Network access = Default** (or Permissive). In "Limited" mode the TV refuses
   `/query/apps` and navigation keys; input switching and volume still work.
3. **Settings → System → Power**: Fast TV start = On, Power on = Home screen.
   The watchdog takes over from the home screen within ~2 s.

## Install on the Windows VM

1. Copy `dist\nova.exe` to a folder, e.g. `C:\Nova`.
2. Run it once: it writes `nova.json` next to itself and prints the API token
   and web UI URL. Edit `nova.json`:
   - `tv.ip`: the TV's IP (default `192.168.0.214`)
   - `tv.dev_password`: the developer-mode password
   - `listen`: default `:8787`
   - `watchdog`: `enabled`, `delay_ms` (default 1500), `poll_ms` (1000)
   - `pinned_apps`: tiles for apps, `[{"id":"12","label":"Netflix"}]`
   - `mirrors`: pages shown in plane mode, default `[{"name":"kauslive","url":"https://kauslive.com","interval_sec":1,"quality":75,"enabled":true,"stream_fps":30,"stream_width":1280,"stream_kbps":4000}]`;
     `browser_path` (blank = system Edge/Chrome), `ffmpeg_path` (blank = `ffmpeg.exe` next to `nova.exe` or on PATH;
     without ffmpeg the TV gets JPEG frames at a few fps instead of the 30 fps H.264 stream), `plane_mode_idle_minutes` (0 = off),
     `sidecar` `{x,y,w,h,alpha}` for the agent card over the map
3. Allow inbound TCP 8787 in Windows Firewall (Windows prompts on first run;
   the TV must be able to reach the server, so allow Private *and* Public).
4. Open `http://<vm-ip>:8787/` on your phone, paste the token when asked,
   go to **Setup → Install / update on TV**. The channel is uploaded via the
   Roku dev installer and launched. From now on the watchdog keeps it as the
   effective home screen.
5. Run at boot as a Windows service (recovery = restart on failure):

   ```powershell
   C:\Nova\nova.exe service install     # then: service start|stop|status|uninstall
   ```

   The service runs with `nova.json`, `nova.db` and `logs\` next to the exe.

Logs: console plus `logs\nova.log` (5 MB × 5 rolling). Data: `nova.db` (SQLite).

## Using it

**On the TV**
- Left rail: HDMI 1–4, Live TV, pinned apps, Roku Home, Settings. OK = switch.
- Centre: current todo list. OK toggles done, `*` opens details (mark done /
  delete), Play/Pause cycles lists, Replay refreshes.
- Right: clock, date, notes panel (quick text + pinned notes). Left/Right moves
  between rail, todos and notes. Back is swallowed (this is the home screen);
  the Roku Home tile pauses the watchdog for 60 s if you need the real menu.
- `*` anywhere else: settings dialog to change the server URL / token
  (stored in the channel registry; defaults come from the installing server).
- Screensaver: the channel registers as one (Settings → Theme → Screensaver →
  Nova Dashboard).

- Right column: agent **sidecard** (headline, bullets, key/value rows, feed
  with "updated N min ago") above the notes panel; `*` on it clears it.
- **Notifications** tile: history with read/unread; `*` marks all read.
- **Scripts** tile: runs a saved server-side script.
- **YouTube Browse** tile (when a YouTube API key is set): popular, your
  subscriptions/liked (after Google sign-in), configured channels, `*` to
  search. OK deep-links into the real YouTube app; nothing is streamed by Nova.
- Toasts pop up in the top-right corner (Back dismisses); urgent alerts take
  the whole screen, and with `interrupt` the TV is powered on and switched to
  the dashboard first, even from an HDMI input.

**Web UI** (`http://<server>:8787/`): Todos (quick-add syntax `#tag !high
@tomorrow`), Notes & quick text, Agent (sidecard editor, send/see
notifications, live toasts), Scripts (editor, saved scripts, schedules),
Remote (inputs, apps, volume, d-pad, type text, play a YouTube URL), Setup
(install channel, screenshot, watchdog, tiles and deep links, YouTube keys and
sign-in, users and tokens, updates, service). Sign in at `/login.html` with
a username/password or paste a token.

## Access control

Two roles. **admin**: everything (the master `api_token` in `nova.json` is
admin). **agent**: todos, notes, notifications, sidecard, TV control, scripts,
events; `403` on config, users/tokens, channel install, watchdog settings,
updates. Create agent credentials in Setup → Access, or:

```powershell
nova.exe token add meta-muse agent      # prints the bearer token once
nova.exe user add drew admin            # prompts for a password (web sign-in)
```

Agent-facing docs with curl examples: [docs/agent.md](docs/agent.md).

### First run and security

- Everything except the login page, `/healthz`, `/api/v1/ping` and the static
  files needs a token or a signed-in session. There is no default or empty
  token: an empty `api_token` is replaced by a random one on start.
- On an empty database Nova creates the web user `admin` with a random
  password and prints it to the console **once** together with the admin API
  token. The first web login forces a password change (8 characters minimum).
- Optional TOTP 2FA per user (Setup → Access → Enable 2FA, any authenticator
  app). Tokens are stored hashed and shown once; revoke them in Setup → Access.
- Repeated failed logins or token guesses lock the client IP out for 15
  minutes. Sessions expire after 7 idle days or 30 days.
- The Roku channel carries its own agent-role token, never the admin token.
  Devices on the LAN get nothing without a token unless
  `security.allow_lan_unauthenticated` is set.
- Publishing the port through a Cloudflare Tunnel (keep `listen` on loopback,
  put Cloudflare Access in front, what to rotate and when):
  [docs/security.md](docs/security.md).

## MCP

`POST http://<server>:8787/mcp` (Streamable HTTP, JSON-RPC 2.0) with the same
bearer token exposes todos, notes, notifications, sidecard, TV control and
scripts as typed tools (`tools/list`). Claude Desktop / any MCP client: add an
HTTP server with that URL and an `Authorization: Bearer ...` header.

## Scripts

`POST /api/v1/scripts/run {"source": "..."}` runs JavaScript (goja) in a
sandbox with a 10 s default timeout (max 120 s) and no filesystem, network,
shell or process access. Available: `tv.alert() tv.notify() tv.launch(appId,
contentId, mediaType) tv.input() tv.volume() tv.power() tv.key() tv.status()`,
`todos.*`, `notes.*`, `notifications.*`, `sidecard.*`, `schedule.at(when,
script)`, `schedule.every("30m" | "day@07:00", script)`, `console.log`,
`sleep(ms)`. Saved scripts (`POST /api/v1/scripts`) can be run from the web UI,
the TV tile, MCP or a schedule (persisted in SQLite). The Roku side never runs
dynamic code.

## YouTube

Setup → YouTube: paste a YouTube Data API v3 key (Google Cloud console) to get
search/popular/channel tiles. For subscriptions and liked videos create an
OAuth client of type *TV and Limited Input devices*, paste client id/secret,
press *Sign in with Google* and enter the code. Videos are opened in the Roku
YouTube app (`/tv/launch/837?contentID=<id>&mediaType=video`). Deep-link tiles
for other apps go in Setup → Tiles (Hulu 2285, Netflix 12, Disney+ 291097).

## Auto-update

Tagging `v1.2.3` on GitHub runs `.github/workflows/release.yml`, which builds
`nova.exe` (version baked in via ldflags) plus `SHA256SUMS` and publishes a
Release. Nova checks `releases/latest` every 6 h and on *Check for updates*
(Setup → Updates; set a read-only token there for a private repo). *Update
now*: downloads `nova-new.exe`, verifies the SHA256, renames the running exe
to `nova.old.exe`, swaps, restarts (as a service: exits with code 3 and lets
service recovery restart it). If the new build does not come up healthy within
30 s it is rolled back to the previous exe. After a successful update the
embedded channel is pushed to the TV and a notification is shown. *Enable
auto-update* applies updates automatically outside the quiet-hours window
(default 18:00-23:30).

## API

Everything is under `/api/v1`, JSON, `Authorization: Bearer <api_token>`
(or `?token=`). Full spec: `GET /api/openapi.json`. Highlights:

| Method | Path | Purpose |
|---|---|---|
| GET/POST | `/lists`, `/lists/{id}/items` | lists and their items |
| GET/POST | `/items`, `PATCH/DELETE /items/{id}` | items (title, notes, due_at, priority, tags) |
| POST | `/items/{id}/toggle`, `/items/reorder` | complete / reorder |
| GET/POST | `/notes`, `PUT /quicktext` | notes and the TV scratchpad |
| POST | `/tv/input/hdmi1..4|dtv`, `/tv/launch/{appId}` | switch input / launch app |
| POST | `/tv/volume/up|down|mute`, `/tv/power/on|off|toggle` | volume, power |
| POST | `/tv/key/{Key}` | any ECP keypress |
| GET | `/tv/apps`, `/tv/active`, `/tv/info`, `/tv/tiles` | state |
| GET/PATCH | `/tv/watchdog` | watchdog status / enable / delay / pause |
| POST | `/tv/install`, `/tv/uninstall`, GET `/tv/screenshot` | channel lifecycle |
| POST/GET | `/notifications`, `/tv/alert` | toasts / full-screen alerts with history |
| GET/PUT/DELETE | `/sidecard`, POST `/sidecard/entries` | agent panel on the TV |
| GET/POST | `/tv/mode` | dashboard / plane mode switch (agents may call it) |
| GET | `/mirror/status`, `/mirror/{name}/frame.jpg`, `/mirror/{name}/hls/stream.m3u8` | plane-mode page mirror: status, JPEG frame (ETag/304), live H.264 HLS stream (needs ffmpeg) |
| GET/PATCH | `/config/plane` | mirrors, sidecar geometry, idle minutes (admin) |
| GET | `/events?since&wait`, `/events/stream` | long-poll / SSE event feed |
| POST | `/scripts/run`, `/scripts`, `/schedules` | sandboxed JS, saved scripts, schedules |
| GET | `/youtube/search|popular|feed|liked` | YouTube browse data |
| GET/POST | `/auth/login`, `/auth/tokens`, `/auth/users` | sessions, tokens, users |
| GET/POST | `/update`, `/update/check`, `/update/apply` | self-update |

Example:

```powershell
curl -X POST -H "Authorization: Bearer <token>" http://192.168.0.85:8787/api/v1/tv/input/hdmi1
```

## Build

```powershell
.\build.ps1 -Version 1.0.0      # → dist\nova.exe (needs Go, https://go.dev/dl)
```

The exe embeds the web UI (`internal/api/web`) and the channel source
(`channel/`); the zip is built at runtime with the server URL and token
injected as `config/server.json`. `GET /channel.zip` serves it.

Debugging the channel: `python tools\rokulog.py <tv-ip> 20` prints the
BrightScript console (telnet 8085). `GET /api/v1/tv/screenshot` grabs the
current frame. `GET /api/v1/channel/log` lists diagnostics the channel posted.

## Layout

```
cmd/nova            main: config, logging, HTTP server, watchdog, service/user/token subcommands
internal/config     nova.json
internal/ecp        ECP client (query/keypress/launch)
internal/store      SQLite (modernc, pure Go)
internal/api        REST handlers, auth, events, notifications, sidecard, MCP, OpenAPI, embedded web UI
internal/scripts    goja sandbox + scheduler
internal/update     GitHub release check, verified self-update with rollback
internal/svc        Windows service wrapper
internal/youtube    YouTube Data API client (key + device OAuth)
internal/watchdog   home-screen watchdog
internal/rokuinstall  dev-installer upload (HTTP digest)
channel/            Roku channel: manifest, source/, components/, images/
tools/              genimages (icons/splash/chime), rokulog.py
docs/agent.md       what an AI agent can do with Nova, with curl examples
.github/workflows   ci.yml (vet/test/build), release.yml (tag v* → Release with nova.exe + SHA256SUMS)
```
