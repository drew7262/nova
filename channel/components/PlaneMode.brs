' Plane mode glue for MainScene: the Planes tile, the dashboard/plane mode
' switch (server-driven through GET/POST /api/v1/tv/mode and "mode" events),
' idle auto-entry, and routing of toasts into the sidecar. Shares m with
' MainScene.brs; MainScene calls the plane* hooks.

sub planeInit()
    m.plane = m.top.findNode("plane")
    m.planeMode = false
    m.planeInfo = invalid
    m.planeNotifs = []
    m.planeFramePath = ""
    m.lastKeyAt = CreateObject("roDateTime").AsSeconds()
    m.planeLastPoll = m.lastKeyAt
    m.plane.serverUrl = m.cfg.server_url
    m.plane.token = m.cfg.token
    planeLoadMode()
end sub

sub planeLoadMode()
    apiCall("GET", "/api/v1/tv/mode", "", "mode")
end sub

' onApi hook for the plane tags.
sub planeApi(tag as String, json as Object)
    if tag = "mode" or tag = "modeset" then
        onModeInfo(json)
    else if tag = "planenotifs" then
        if json <> invalid and json.notifications <> invalid then
            m.planeNotifs = json.notifications
            m.plane.notifs = m.planeNotifs
        end if
    end if
end sub

function planeHasMirror() as Boolean
    return m.planeInfo <> invalid and m.planeInfo.mirror <> invalid and m.planeInfo.mirror.frame <> invalid
end function

' Mode payload from GET /tv/mode or a "mode" event: apply geometry, mirror and mode.
sub onModeInfo(info as Object)
    if info = invalid or info.mode = invalid then return
    m.planeInfo = info
    if info.sidecar <> invalid then m.plane.geometry = info.sidecar
    if planeHasMirror() then
        m.plane.framePath = info.mirror.frame
        stream = ""
        if info.mirror.stream <> invalid then stream = info.mirror.stream
        ms = 1000
        if info.mirror.interval_sec <> invalid then ms = Int(info.mirror.interval_sec * 1000)
        m.plane.intervalMs = ms
        key = m.plane.framePath + "|" + stream
        m.plane.streamPath = stream
        if m.planeMode and key <> m.planeFramePath then
            ' Mirror or stream changed while on screen: restart the source.
            m.plane.active = false
            m.plane.active = true
        end if
        m.planeFramePath = key
    else
        m.plane.framePath = ""
        m.plane.streamPath = ""
    end if
    if m.top.isScreensaver then
        ' The screensaver instance shows the mirror when there is one; it never
        ' changes the persisted mode.
        if planeHasMirror() and not m.planeMode then enterPlaneMode(false)
        return
    end if
    if info.mode = "plane" and not m.planeMode then
        enterPlaneMode(false)
    else if info.mode = "dashboard" and m.planeMode then
        exitPlaneMode(false)
    end if
end sub

sub enterPlaneMode(tell as Boolean)
    if m.planeInfo = invalid then
        showToast("Checking the mirror...")
        planeLoadMode()
        return
    end if
    if not planeHasMirror() then
        showToast("No mirror configured (Setup > Plane in the web UI)")
        return
    end if
    if m.planeMode then return
    if m.top.dialog <> invalid then m.top.dialog.close = true
    m.planeMode = true
    if m.overlay = "alert" then
        m.prevOverlay = "plane"
    else
        m.notifScreen.visible = false
        m.ytScreen.visible = false
        m.overlay = "plane"
    end if
    m.plane.card = m.sidecard
    m.plane.notifs = m.planeNotifs
    m.plane.visible = true
    m.plane.active = true
    if m.overlay = "plane" then m.plane.setFocus(true)
    planeLoadNotifs()
    if tell then apiCall("POST", "/api/v1/tv/mode", FormatJson({ mode: "plane" }), "modeset")
end sub

sub exitPlaneMode(tell as Boolean)
    if not m.planeMode then return
    m.planeMode = false
    m.plane.active = false
    m.plane.visible = false
    m.plane.highlightId = 0
    if m.overlay = "plane" then
        m.overlay = ""
        setArea(m.focusArea)
    else if m.prevOverlay = "plane" then
        m.prevOverlay = ""
    end if
    if tell then apiCall("POST", "/api/v1/tv/mode", FormatJson({ mode: "dashboard" }), "modeset")
end sub

sub planeLoadNotifs()
    apiCall("GET", "/api/v1/notifications?limit=4", "", "planenotifs")
end sub

' Keys while the mirror is on screen.
function planeKey(key as String) as Boolean
    if key = "back" then
        exitPlaneMode(true)
    else if key = "OK" then
        m.plane.sidecarVisible = not m.plane.sidecarVisible
    else if key = "replay" then
        m.plane.active = false
        m.plane.active = true
        planeLoadNotifs()
    else if key = "options" then
        openNotifications()
    end if
    return true
end function

' onKeyEvent hook: remembers activity for the idle timer.
sub planeKeySeen()
    m.lastKeyAt = CreateObject("roDateTime").AsSeconds()
end sub

' Toast hook: in plane mode normal notifications land in the sidecar.
sub planeNotify(n as Object)
    m.plane.highlightId = n.id
    ' Optimistic insert; the server list replaces it a moment later.
    fresh = [n]
    for each o in m.planeNotifs
        if o.id <> n.id and fresh.Count() < 4 then fresh.Push(o)
    end for
    m.planeNotifs = fresh
    m.plane.notifs = fresh
    planeLoadNotifs()
end sub

' Event hook (every event from the long-poll feed).
sub planeEvent(e as Object)
    if e.type = "mode" then
        onModeInfo(e.data)
    else if m.planeMode = true then
        if e.type = "sidecard" then
            if e.data <> invalid then m.plane.card = e.data.card
        else if e.type = "notification_read" or e.type = "notification_dismiss" then
            planeLoadNotifs()
        end if
    end if
end sub

' Once a second from tickOverlays.
sub planeTick(now as Integer)
    if m.plane = invalid then return
    if m.planeMode then m.plane.tick = now
    ' Safety net: re-read the mode every 2 minutes in case an event was missed.
    if now - m.planeLastPoll >= 120 then
        m.planeLastPoll = now
        planeLoadMode()
    end if
    if m.planeMode or m.top.isScreensaver or m.planeInfo = invalid then return
    idle = m.planeInfo.idle_minutes
    if idle = invalid or idle <= 0 then return
    if m.overlay <> "" or m.top.dialog <> invalid then return
    if now - m.lastKeyAt >= idle * 60 and planeHasMirror() then enterPlaneMode(true)
end sub

' Screensaver instance: show the mirror as soon as we know there is one.
sub planeOnScreensaver()
    if m.top.isScreensaver and planeHasMirror() and not m.planeMode then enterPlaneMode(false)
end sub
