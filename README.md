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
3. Allow inbound TCP 8787 in Windows Firewall (Windows prompts on first run;
   the TV must be able to reach the server, so allow Private *and* Public).
4. Open `http://<vm-ip>:8787/` on your phone, paste the token when asked,
   go to **Setup → Install / update on TV**. The channel is uploaded via the
   Roku dev installer and launched. From now on the watchdog keeps it as the
   effective home screen.
5. Run at boot: Task Scheduler → Create Task → "Run whether user is logged on
   or not", trigger *At startup*, action `C:\Nova\nova.exe`. Or NSSM/WinSW.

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

**Web UI** (`http://<server>:8787/`): Todos (quick-add syntax `#tag !high
@tomorrow`), Notes & quick text, Remote (inputs, apps, volume, d-pad, type
text), Setup (install channel, screenshot, watchdog, pinned apps, token).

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
cmd/nova            main: config, logging, HTTP server, watchdog
internal/config     nova.json
internal/ecp        ECP client (query/keypress/launch)
internal/store      SQLite (modernc, pure Go)
internal/api        REST handlers, OpenAPI, embedded web UI
internal/watchdog   home-screen watchdog
internal/rokuinstall  dev-installer upload (HTTP digest)
channel/            Roku channel: manifest, source/, components/, images/
tools/              genimages (icons/splash), rokulog.py
```
