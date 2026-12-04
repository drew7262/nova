sub init()
    for each id in ["posterA", "posterB", "waiting", "waitLabel", "badge", "badgeLabel", "hintGroup", "hint", "sidecar"]
        m[id] = m.top.findNode(id)
    end for
    NovaFontSize(m.waitLabel, 30)
    NovaFontSize(m.badgeLabel, 22)
    NovaFontSize(m.hint, 20)
    m.posterA.observeField("loadStatus", "onLoadA")
    m.posterB.observeField("loadStatus", "onLoadB")
    m.front = ""
    m.pendingFile = ""
    m.task = invalid
    m.offlineSince = 0
    m.hintUntil = 0
    m.lastFrameAt = 0
end sub

' ---------- lifecycle ----------

sub onActive()
    if m.top.active then
        startTask()
        m.hintUntil = CreateObject("roDateTime").AsSeconds() + 6
        m.hintGroup.visible = true
    else
        stopTask()
    end if
end sub

sub startTask()
    stopTask()
    if m.top.serverUrl = "" or m.top.framePath = "" then
        m.badgeLabel.text = "no mirror configured"
        m.badge.visible = true
        return
    end if
    m.waiting.visible = true
    m.badge.visible = false
    t = CreateObject("roSGNode", "PlaneFrameTask")
    t.serverUrl = m.top.serverUrl
    t.token = m.top.token
    t.path = m.top.framePath
    ms = m.top.intervalMs
    if ms < 1000 then ms = 1000
    t.intervalMs = ms
    t.observeField("frame", "onFrame")
    t.observeField("error", "onTaskError")
    t.observeField("online", "onTaskOnline")
    m.task = t
    t.control = "RUN"
end sub

sub stopTask()
    if m.task <> invalid then
        m.task.unobserveField("frame")
        m.task.unobserveField("error")
        m.task.unobserveField("online")
        m.task.control = "STOP"
        m.task = invalid
    end if
    ' Release both textures.
    m.posterA.visible = false
    m.posterB.visible = false
    m.posterA.uri = ""
    m.posterB.uri = ""
    m.front = ""
    m.pendingFile = ""
    m.top.online = false
    fs = CreateObject("roFileSystem")
    for each f in fs.Find("tmp:/", "^plane_.*\.jpg$")
        fs.Delete("tmp:/" + f)
    end for
end sub

' ---------- frames (double buffer) ----------

sub onFrame(ev as Object)
    fr = ev.getData()
    if fr = invalid or fr.file = invalid then return
    ' Load into the poster that is not in front; it becomes visible once decoded.
    if m.front = "A" then
        back = m.posterB
    else
        back = m.posterA
    end if
    m.pendingFile = fr.file
    back.uri = fr.file
    m.lastFrameAt = CreateObject("roDateTime").AsSeconds()
end sub

sub onLoadA()
    if m.posterA.loadStatus = "ready" then swapTo("A")
    if m.posterA.loadStatus = "failed" then m.posterA.uri = ""
end sub

sub onLoadB()
    if m.posterB.loadStatus = "ready" then swapTo("B")
    if m.posterB.loadStatus = "failed" then m.posterB.uri = ""
end sub

sub swapTo(which as String)
    if which = "A" then
        show = m.posterA
        hide = m.posterB
    else
        show = m.posterB
        hide = m.posterA
    end if
    if show.uri = "" then return
    show.visible = true
    hide.visible = false
    hide.uri = "" ' free the previous frame's texture
    m.front = which
    m.waiting.visible = false
    m.top.frames = m.top.frames + 1
end sub

' ---------- status ----------

sub onTaskOnline()
    if m.task = invalid then return
    m.top.online = m.task.online
    if m.task.online then
        m.offlineSince = 0
        m.badge.visible = false
    else if m.offlineSince = 0 then
        m.offlineSince = CreateObject("roDateTime").AsSeconds()
    end if
end sub

sub onTaskError()
    if m.task = invalid then return
    if m.task.error <> "" then
        m.badgeLabel.text = m.task.error
    end if
end sub

' Once a second from MainScene.
sub onTick()
    now = CreateObject("roDateTime").AsSeconds()
    ' Show the badge after 5 s offline, or when frames stop arriving.
    stale = (m.lastFrameAt > 0 and now - m.lastFrameAt > 30)
    if (m.offlineSince > 0 and now - m.offlineSince > 5) or stale then
        if stale and (m.task = invalid or m.task.error = "") then m.badgeLabel.text = "mirror stalled"
        m.badge.visible = true
    end if
    if m.hintUntil > 0 and now > m.hintUntil then
        m.hintGroup.visible = false
        m.hintUntil = 0
    end if
    if now mod 30 = 0 then m.sidecar.tick = now
end sub

' ---------- sidecar passthrough ----------

sub onGeometry()
    m.sidecar.geometry = m.top.geometry
end sub

sub onCard()
    m.sidecar.card = m.top.card
end sub

sub onNotifs()
    m.sidecar.notifs = m.top.notifs
end sub

sub onHighlight()
    m.sidecar.highlightId = m.top.highlightId
end sub

sub onSidecarVisible()
    m.sidecar.visible = m.top.sidecarVisible
end sub

' Keys bubble up to MainScene (overlay "plane"); nothing is handled here.
function onKeyEvent(key as String, press as Boolean) as Boolean
    if press and key = "" then return true
    return false
end function
