sub init()
    for each id in ["video", "posterA", "posterB", "waiting", "waitLabel", "badge", "badgeLabel", "hintGroup", "hint", "sidecar"]
        m[id] = m.top.findNode(id)
    end for
    m.video.observeField("state", "onVideoState")
    m.video.observeField("errorCode", "onVideoError")
    m.video.observeField("streamingSegment", "onVideoSegment")
    m.videoFailures = 0
    m.videoStartedAt = 0
    m.lastVideoAttemptAt = 0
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
    if m.top.serverUrl = "" or (m.top.framePath = "" and m.top.streamPath = "") then
        m.badgeLabel.text = "no mirror configured"
        m.badge.visible = true
        return
    end if
    m.waiting.visible = true
    m.badge.visible = false
    ' Try the 30 fps stream first; the JPEG frames are the fallback.
    if m.top.streamPath <> "" and m.videoFailures < 3 then
        startVideo()
        return
    end if
    startFrames()
end sub

' ---------- H.264 stream ----------

' Starts the HLS stream. Any running frame task keeps going (the Posters
' sit above the Video node) until the stream reports "playing".
sub startVideo()
    if m.top.source = "video" then return
    c = CreateObject("roSGNode", "ContentNode")
    c.url = m.top.serverUrl + m.top.streamPath
    c.streamFormat = "hls"
    c.live = true
    c.title = "mirror"
    if m.top.token <> "" then
        c.HttpHeaders = ["Authorization: Bearer " + m.top.token]
    end if
    m.video.content = c
    m.video.visible = true
    m.video.control = "play"
    m.videoStartedAt = CreateObject("roDateTime").AsSeconds()
    m.lastVideoAttemptAt = m.videoStartedAt
    m.top.source = "video"
end sub

sub stopVideo()
    if m.video.control <> "stop" and m.video.control <> "none" then m.video.control = "stop"
    m.video.visible = false
    m.video.content = invalid
end sub

sub onVideoState()
    st = m.video.state
    print "PlaneScene: video "; st
    if st = "playing" then
        m.waiting.visible = false
        m.badge.visible = false
        m.videoFailures = 0
        m.top.online = true
        m.lastFrameAt = CreateObject("roDateTime").AsSeconds()
        m.top.frames = m.top.frames + 1
        stopFrames() ' the stream is on screen: the JPEG fallback can go
    else if st = "error" or st = "finished" then
        videoFailed(st)
    end if
end sub

' One line per 30 segments (about every 30 s): proof of life for the stream.
sub onVideoSegment()
    seg = m.video.streamingSegment
    if seg = invalid or seg.segSequence = invalid then return
    if seg.segSequence mod 30 = 0 then
        print "PlaneScene: segment "; seg.segSequence; " "; seg.segBitrateBps; " bps "; m.video.width; "x"; m.video.height
    end if
end sub

sub onVideoError()
    if m.video.errorCode <> 0 then videoFailed("error " + m.video.errorCode.ToStr())
end sub

' The stream broke: show JPEG frames; onTick retries the stream later.
sub videoFailed(why as String)
    if m.top.source <> "video" then return
    m.videoFailures = m.videoFailures + 1
    print "PlaneScene: stream "; why; " ("; m.video.errorMsg; ") -> frames"
    stopVideo()
    if m.task = invalid then
        startFrames()
    else
        m.top.source = "frames"
    end if
end sub

' ---------- JPEG frames ----------

sub startFrames()
    if m.task <> invalid then return
    if m.top.framePath = "" then
        m.badgeLabel.text = "stream failed, no frame fallback"
        m.badge.visible = true
        m.top.source = ""
        return
    end if
    m.top.source = "frames"
    t = CreateObject("roSGNode", "PlaneFrameTask")
    t.serverUrl = m.top.serverUrl
    t.token = m.top.token
    t.path = m.top.framePath
    ms = m.top.intervalMs
    if ms < 300 then ms = 300
    t.intervalMs = ms
    t.observeField("frame", "onFrame")
    t.observeField("error", "onTaskError")
    t.observeField("online", "onTaskOnline")
    m.task = t
    t.control = "RUN"
end sub

sub stopTask()
    stopFrames()
    stopVideo()
    m.top.source = ""
end sub

sub stopFrames()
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
    if m.top.source <> "video" then m.top.online = false
    ' Leftover tmp:/plane_*.jpg files are removed by the next PlaneFrameTask
    ' (roFileSystem is not available on the render thread).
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
    if m.top.source = "video" then
        ' Buffering for too long counts as a failure; a playing stream is fresh.
        if m.video.state = "playing" then
            m.lastFrameAt = now
        else if m.videoStartedAt > 0 and now - m.videoStartedAt > 20 then
            videoFailed("stuck in " + m.video.state)
        end if
    else if m.top.source = "frames" and m.top.streamPath <> "" then
        ' On the fallback: retry the stream after 20 s, then every 2 minutes.
        wait = 20
        if m.videoFailures >= 3 then wait = 120
        if now - m.lastVideoAttemptAt > wait then startVideo()
    end if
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
