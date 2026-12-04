' Plane mode: a full-screen live mirror of a web page (kasuslive.com) streamed
' as JPEG frames from the server, double-buffered between two Posters, with
' a translucent agent sidecar (headline + latest notifications) on top.

sub initPlane()
    for each id in ["planeScreen", "planeA", "planeB", "planeMsg", "planeSide", "psBg", "psTitle", "psTime", "psHead", "psList", "planeHint"]
        m[id] = m.top.findNode(id)
    end for
    NovaFontSize(m.planeMsg, 32)
    NovaFontSize(m.psTitle, 20)
    NovaFontSize(m.psTime, 20)
    NovaFontSize(m.psHead, 26)
    NovaFontSize(m.planeHint, 20)
    m.planeCfg = invalid
    m.planeMirror = ""
    m.planeFront = "A"
    m.planeNotifs = []
    m.planeSideOn = true
    m.mirrorTask = invalid
    m.lastActivity = CreateObject("roDateTime").AsSeconds()
    m.planeHintUntil = 0
end sub

sub onActivity()
    m.lastActivity = CreateObject("roDateTime").AsSeconds()
end sub

' The tiles response carries the plane settings (mirrors, sidecar geometry).
sub applyPlaneConfig(p as Object)
    m.planeCfg = p
    if p = invalid then return
    sc = p.sidecar
    if sc <> invalid then
        m.planeSide.translation = [sc.x, sc.y]
        m.psBg.width = sc.w
        m.psBg.height = sc.h
        alpha = 0.6
        if sc.alpha <> invalid then alpha = sc.alpha
        m.psBg.opacity = alpha
        if sc.color <> invalid and sc.color <> "" then m.psBg.blendColor = sc.color
        m.psTitle.translation = [18, 12]
        m.psTime.translation = [sc.w - 118, 12]
        m.psTime.width = 100
        m.psHead.translation = [18, 36]
        m.psHead.width = sc.w - 36
        m.psList.translation = [18, 0]
        if m.overlay = "plane" then paintPlaneSide()
    end if
    ' Screensaver launch: go straight to plane mode when configured.
    if m.top.isScreensaver and p.screensaver = true and p.enabled = true and m.overlay <> "plane" then
        enterPlane("", false)
    end if
end sub

function planeDefaultMirror() as String
    if m.planeCfg <> invalid and m.planeCfg.default_mirror <> invalid then return m.planeCfg.default_mirror
    return ""
end function

' Enter plane mode. report=true tells the server (the TV decided: tile, idle);
' false when the server asked (event, launch args) and already knows.
sub enterPlane(name as String, report as Boolean)
    if name = "" then name = planeDefaultMirror()
    if name = "" then
        showToast("No mirror configured (web UI > Setup > Plane mode)")
        return
    end if
    if m.overlay = "plane" and m.planeMirror = name then return
    if m.overlay = "notifs" or m.overlay = "yt" then closeOverlay()
    stopMirror()
    m.planeMirror = name
    m.overlay = "plane"
    m.planeA.uri = ""
    m.planeB.uri = ""
    m.planeA.opacity = 1
    m.planeB.opacity = 0
    m.planeFront = "A"
    m.planeMsg.text = "Loading " + planeLabel(name) + "..."
    m.planeMsg.visible = true
    m.planeScreen.visible = true
    m.planeSide.visible = m.planeSideOn
    clearToasts()
    paintPlaneSide()
    loadPlaneNotifs()
    showPlaneHint()
    m.planeScreen.setFocus(true)
    m.mirrorTask = CreateObject("roSGNode", "MirrorTask")
    m.mirrorTask.serverUrl = m.cfg.server_url
    m.mirrorTask.token = m.cfg.token
    m.mirrorTask.name = name
    m.mirrorTask.observeField("frame", "onPlaneFrame")
    m.mirrorTask.observeField("status", "onPlaneStatus")
    m.mirrorTask.control = "RUN"
    if report then apiCall("POST", "/api/v1/tv/mode", FormatJson({ mode: "plane", mirror: name, from_tv: true }), "mode")
end sub

sub exitPlane(report as Boolean)
    if m.overlay <> "plane" then return
    stopMirror()
    m.planeScreen.visible = false
    m.planeA.uri = ""
    m.planeB.uri = ""
    m.overlay = ""
    m.planeMirror = ""
    onActivity()
    setArea(m.focusArea)
    if report then apiCall("POST", "/api/v1/tv/mode", FormatJson({ mode: "dashboard", from_tv: true }), "mode")
end sub

sub stopMirror()
    if m.mirrorTask <> invalid then
        m.mirrorTask.unobserveField("frame")
        m.mirrorTask.unobserveField("status")
        m.mirrorTask.control = "STOP"
        m.mirrorTask = invalid
    end if
end sub

function planeLabel(name as String) as String
    if m.planeCfg <> invalid and m.planeCfg.mirrors <> invalid then
        for each mm in m.planeCfg.mirrors
            if mm.name = name and mm.label <> invalid and mm.label <> "" then return mm.label
        end for
    end if
    return name
end function

' Switch to the previous/next configured mirror (left/right keys).
sub planeStep(dir as Integer)
    if m.planeCfg = invalid or m.planeCfg.mirrors = invalid or m.planeCfg.mirrors.Count() < 2 then return
    names = []
    for each mm in m.planeCfg.mirrors
        names.Push(mm.name)
    end for
    idx = 0
    for i = 0 to names.Count() - 1
        if names[i] = m.planeMirror then idx = i
    end for
    idx = (idx + dir + names.Count()) mod names.Count()
    enterPlane(names[idx], true)
end sub

' A new frame is on disk: load it into the hidden poster, swap when decoded.
sub onPlaneFrame(ev as Object)
    f = ev.getData()
    if f = invalid or f.path = invalid then return
    if m.planeFront = "A" then
        hidden = m.planeB
    else
        hidden = m.planeA
    end if
    hidden.unobserveField("loadStatus")
    hidden.observeField("loadStatus", "onPlaneLoaded")
    hidden.uri = f.path
end sub

sub onPlaneLoaded(ev as Object)
    st = ev.getData()
    if st = "loading" then return
    node = ev.getRoSGNode()
    node.unobserveField("loadStatus")
    if st <> "ready" then
        m.planeMsg.text = "Frame failed to decode"
        m.planeMsg.visible = true
        return
    end if
    if node.id = "planeA" then
        other = m.planeB
        m.planeFront = "A"
    else
        other = m.planeA
        m.planeFront = "B"
    end if
    node.opacity = 1
    other.opacity = 0
    m.planeMsg.visible = false
end sub

sub onPlaneStatus(ev as Object)
    s = ev.getData()
    if s = invalid or s = "" then return
    if m.planeMsg.visible or Left(s, 3) = "bad" then
        m.planeMsg.text = s
        m.planeMsg.visible = true
    end if
end sub

sub showPlaneHint()
    m.planeHint.visible = true
    m.planeHintUntil = CreateObject("roDateTime").AsSeconds() + 6
end sub

' ---------- sidecar ----------

sub loadPlaneNotifs()
    n = 4
    if m.planeCfg <> invalid and m.planeCfg.sidecar <> invalid and m.planeCfg.sidecar.max_items <> invalid then n = m.planeCfg.sidecar.max_items
    apiCall("GET", "/api/v1/notifications?limit=" + n.ToStr(), "", "planenotifs")
end sub

sub onPlaneNotifs(json as Object)
    if json = invalid or json.notifications = invalid then return
    m.planeNotifs = json.notifications
    if m.overlay = "plane" then paintPlaneSide()
end sub

sub paintPlaneSide()
    if m.planeCfg = invalid or m.planeCfg.sidecar = invalid then return
    sc = m.planeCfg.sidecar
    enabled = true
    if sc.enabled = false then enabled = false
    m.planeSide.visible = enabled and m.planeSideOn
    if not m.planeSide.visible then return
    accent = "#4C8DFF"
    head = ""
    if m.sidecard <> invalid then
        if m.sidecard.accent <> invalid and m.sidecard.accent <> "" then accent = m.sidecard.accent
        if m.sidecard.headline <> invalid then head = m.sidecard.headline
    end if
    m.psTitle.color = accent
    m.psHead.text = head
    y = 36
    if head <> "" then y = 76
    ' Rebuild the notification rows.
    while m.psList.getChildCount() > 0
        m.psList.removeChildIndex(0)
    end while
    m.psList.translation = [18, y]
    maxItems = 4
    if sc.max_items <> invalid and sc.max_items > 0 then maxItems = sc.max_items
    avail = sc.h - y - 10
    rowH = 56
    if maxItems > 0 and avail / maxItems < rowH then rowH = Int(avail / maxItems)
    if rowH < 30 then rowH = 30
    w = sc.w - 36
    shown = 0
    now = CreateObject("roDateTime").AsSeconds()
    for each n in m.planeNotifs
        if shown >= maxItems or (shown + 1) * rowH > avail + 4 then exit for
        g = m.psList.createChild("Group")
        g.translation = [0, shown * rowH]
        bar = g.createChild("Rectangle")
        bar.width = 4
        bar.height = rowH - 8
        bar.color = levelColor(n)
        t = g.createChild("Label")
        t.translation = [14, -2]
        t.width = w - 14
        t.color = "#E6EEFF"
        t.font = "font:MediumBoldSystemFont"
        NovaFontSize(t, 24)
        ttl = n.title
        if n.icon <> invalid and n.icon <> "" then ttl = n.icon + " " + ttl
        if n.read_at = invalid then ttl = "• " + ttl
        t.text = ttl
        if rowH >= 44 then
            b = g.createChild("Label")
            b.translation = [14, 26]
            b.width = w - 14
            b.color = "#8FA6CC"
            b.font = "font:SmallestSystemFont"
            NovaFontSize(b, 19)
            meta = timeAgo(now - isoToSeconds(n.created_at))
            if n.body <> invalid and n.body <> "" then meta = n.body + "   ·   " + meta
            b.text = meta
        end if
        shown = shown + 1
    end for
    if shown = 0 and head = "" then
        e = m.psList.createChild("Label")
        e.width = w
        e.color = "#8FA6CC"
        e.font = "font:SmallestSystemFont"
        NovaFontSize(e, 21)
        e.text = "No notifications"
    end if
end sub

' Clock in the sidecar title row; called from onTick.
sub tickPlane(now as Integer)
    if m.overlay <> "plane" then
        ' Idle auto-enter from the dashboard.
        if m.planeCfg <> invalid and m.planeCfg.auto_enter_min <> invalid and m.planeCfg.auto_enter_min > 0 and m.overlay = "" and not m.top.isScreensaver then
            if now - m.lastActivity >= m.planeCfg.auto_enter_min * 60 and planeDefaultMirror() <> "" then enterPlane("", true)
        end if
        return
    end if
    m.psTime.text = m.clock.text + " " + m.ampm.text
    if m.planeHintUntil > 0 and now >= m.planeHintUntil then
        m.planeHint.visible = false
        m.planeHintUntil = 0
    end if
end sub

function planeKey(key as String) as Boolean
    if key = "back" then
        exitPlane(true)
    else if key = "OK" then
        m.planeSideOn = not m.planeSideOn
        paintPlaneSide()
        showPlaneHint()
    else if key = "left" then
        planeStep(-1)
    else if key = "right" then
        planeStep(1)
    else if key = "replay" then
        name = m.planeMirror
        m.planeMirror = ""
        enterPlane(name, false)
    else if key = "options" then
        showPlaneHint()
    end if
    return true
end function
