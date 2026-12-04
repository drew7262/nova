# Nova for agents

Nova is the server behind a Roku TV dashboard. As an agent you can put
things on the TV (popups, full-screen alerts, a persistent sidecard), manage
the household todo lists and notes, and control the TV (inputs, apps,
volume, power). Everything is plain JSON over HTTP on the LAN.

- Base URL: `http://<nova-host>:8787` (ask the owner; the web UI shows it under Setup).
- Auth: `Authorization: Bearer <token>`. Your token has the **agent** role.
- MCP: `POST http://<nova-host>:8787/mcp` (Streamable HTTP, JSON responses) with the same bearer token. Tools mirror the endpoints below.
- Spec: `GET /api/openapi.json`. Health: `GET /api/v1/ping` (no auth).
- Web UI login for you: `http://<nova-host>:8787/login.html` (username/password the owner created for you).

What the agent role **cannot** do: change `nova.json` config, manage users
or tokens, push the channel to the TV, run updates, change watchdog or mirror
settings, or create schedules. Those return `403`. Repeated bad tokens from
one address lock it out for 15 minutes (`429` + `Retry-After`), so keep the
token right. Details: `docs/security.md`.

Set once:

```bash
NOVA=http://192.168.0.85:8787
AUTH="Authorization: Bearer nova_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
```

## Get the user's attention

Popup (corner toast on the TV and in the web UI, kept in history):

```bash
curl -s -X POST $NOVA/api/v1/notifications -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"title":"Package delivered","body":"Left at the front door 2 min ago","level":"info","duration_s":15,"sound":true}'
```

Fields: `title` (required), `body`, `level` = `info` | `warn` | `urgent`,
`duration_s` (default 10), `sound` (chime), `icon` (short emoji/label),
`color` (hex accent), `interrupt` (power the TV on, bring the dashboard in
front of whatever is on, even an HDMI input), `fullscreen`. `urgent`
implies `interrupt` and full-screen.

Full-screen alert (same model, bigger, defaults to 20 s and full-screen):

```bash
curl -s -X POST $NOVA/api/v1/tv/alert -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"title":"Smoke detector","body":"Kitchen sensor tripped","priority":"urgent","sound":true,"interrupt":true}'
```

`priority`: `low` | `normal` | `high` | `urgent`.

History and state:

```bash
curl -s $NOVA/api/v1/notifications?unread=true -H "$AUTH"
curl -s -X POST $NOVA/api/v1/notifications/42/read -H "$AUTH"
curl -s -X POST $NOVA/api/v1/notifications/read-all -H "$AUTH"
```

Live feed of everything that happens (long-poll; `seq` increases):

```bash
curl -s "$NOVA/api/v1/events?since=0&wait=25" -H "$AUTH"
```

Event types: `notification`, `notification_read`, `notification_dismiss`,
`sidecard`, `data` (todos/notes changed), `tv`, `mode` (dashboard/plane
switch; carries the same payload as `GET /api/v1/tv/mode`).

## Your sidecard on the dashboard

A dark-blue panel on the right of the TV dashboard is yours. Replace it:

```bash
curl -s -X PUT $NOVA/api/v1/sidecard -H "$AUTH" -H "Content-Type: application/json" -d '{
  "headline": "Morning brief",
  "body": "Rain after 3 pm. Two meetings today.",
  "bullets": ["Dentist 10:30", "Pick up parcel"],
  "rows": [{"key":"Outside","value":"41°F"},{"key":"Commute","value":"22 min"}],
  "accent": "#4C8DFF",
  "timestamp": "7:05 AM"
}'
```

Append a short card to the feed under it (newest first, capped at 20):

```bash
curl -s -X POST $NOVA/api/v1/sidecard/entries -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"title":"Reminder","body":"Trash goes out tonight","accent":"#FFD27A"}'
```

Read / clear: `GET /api/v1/sidecard`, `DELETE /api/v1/sidecard`. The TV
shows "updated N min ago" from the server's timestamp.

## Plane mode (the TV shows the live-flights map)

The TV has two modes. `dashboard` is the todo/notes screen; `plane` fills
the screen with a mirror of a web page the Roku cannot render itself (by
default `https://kauslive.com`, rendered by the Nova server in headless
Edge and, when ffmpeg is installed, encoded as a 30 fps H.264 HLS stream;
without ffmpeg the TV polls JPEG frames at a few fps) and draws your
sidecar over it: the
sidecard headline plus the latest 3-4 notifications. Normal notifications
show up inside that card; `urgent` / `fullscreen` ones still take over the
whole screen. Back on the remote returns to the dashboard.

```bash
curl -s $NOVA/api/v1/tv/mode -H "$AUTH"
curl -s -X POST $NOVA/api/v1/tv/mode -H "$AUTH" -H "Content-Type: application/json" -d '{"mode":"plane"}'
curl -s -X POST $NOVA/api/v1/tv/mode -H "$AUTH" -H "Content-Type: application/json" -d '{"mode":"toggle"}'
curl -s $NOVA/api/v1/mirror/status -H "$AUTH"
curl -s $NOVA/api/v1/mirror/kauslive/frame.jpg -H "$AUTH" -o frame.jpg     # ETag / If-None-Match supported
curl -s $NOVA/api/v1/mirror/kauslive/hls/stream.m3u8 -H "$AUTH"             # live HLS playlist (503 without ffmpeg)
```

The mode is persisted and arrives on the TV as a `mode` event. `412` means
no mirror is enabled. Which page is mirrored, how often, and where the
sidecar sits are **admin config only** (`GET/PATCH /api/v1/config/plane`,
or the Plane section of Setup in the web UI): an agent cannot point the
mirror at another URL.

## Todos and notes

```bash
curl -s $NOVA/api/v1/lists -H "$AUTH"
curl -s "$NOVA/api/v1/items?done=false" -H "$AUTH"
curl -s -X POST $NOVA/api/v1/items -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"title":"Buy milk","tags":["errand"],"priority":2,"due_at":"2026-12-05T18:00:00Z"}'
curl -s -X POST $NOVA/api/v1/items/7/complete -H "$AUTH"
curl -s -X PATCH $NOVA/api/v1/items/7 -H "$AUTH" -d '{"notes":"2%","priority":3}'
curl -s -X DELETE $NOVA/api/v1/items/7 -H "$AUTH"

curl -s -X POST $NOVA/api/v1/notes -H "$AUTH" -d '{"title":"WiFi","body":"guest: mlm-guest","pinned":true}'
curl -s -X PUT  $NOVA/api/v1/quicktext -H "$AUTH" -d '{"text":"Garbage day is Friday"}'
```

Pinned notes and the quick text appear on the TV's notes panel.

## TV control

```bash
curl -s -X POST $NOVA/api/v1/tv/input/hdmi1 -H "$AUTH"         # hdmi1..4, dtv
curl -s -X POST "$NOVA/api/v1/tv/launch/837?contentID=dQw4w9WgXcQ&mediaType=video" -H "$AUTH"  # YouTube video
curl -s -X POST $NOVA/api/v1/tv/launch/12 -H "$AUTH"            # Netflix; 2285 Hulu; 291097 Disney+
curl -s -X POST $NOVA/api/v1/tv/volume/up -H "$AUTH"            # up | down | mute
curl -s -X POST $NOVA/api/v1/tv/power/on -H "$AUTH"             # on | off | toggle
curl -s -X POST $NOVA/api/v1/tv/key/Play -H "$AUTH"
curl -s -X POST $NOVA/api/v1/tv/dashboard -H "$AUTH"            # bring Nova back
curl -s $NOVA/api/v1/tv/active -H "$AUTH"
curl -s $NOVA/api/v1/tv/apps -H "$AUTH"
curl -s $NOVA/api/v1/status -H "$AUTH"
```

## Scripts (sandboxed JavaScript on the server)

```bash
curl -s -X POST $NOVA/api/v1/scripts/run -H "$AUTH" -H "Content-Type: application/json" -d '{
  "source": "const open = todos.items({done:false}); if (open.length) tv.notify(\"Open todos\", open.length + \" left\"); open.length",
  "timeout_s": 10
}'
```

Sandbox API: `tv.alert()`, `tv.notify()`, `tv.launch(appId, contentId, mediaType)`,
`tv.input(name)`, `tv.volume(dir, steps)`, `tv.power(state)`, `tv.key()`,
`tv.status()`, `todos.*`, `notes.*`, `notifications.*`, `sidecard.*`,
`schedule.at(timeOrHHMM, scriptNameOrSource)`, `schedule.every("30m" | "day@07:00", ...)`,
`console.log`, `sleep(ms)`. No filesystem, network or shell.

Saved scripts: `GET/POST /api/v1/scripts`, `POST /api/v1/scripts/{id}/run`.

## MCP

Point an MCP client at `http://<nova-host>:8787/mcp` with header
`Authorization: Bearer <token>`. Tools: `notify`, `alert`,
`notifications_list`, `notifications_mark_read`, `sidecard_get/set/append/clear`,
`todos_lists/items/add/update/complete/delete`, `notes_list/add/update/delete`,
`quicktext_get/set`, `tv_status/input/launch/apps/key/volume/power/dashboard`,
`scripts_run`, `scripts_list`, `scripts_run_saved`.

## Errors

`401` bad token · `403` agent role not allowed · `404` not found ·
`412` YouTube not configured · `502/504` TV refused or unreachable.
Bodies look like `{"error":"...","status":403}`.
