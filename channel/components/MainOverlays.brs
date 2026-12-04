' Overlays and live features of the Nova scene: event stream, toasts,
' full-screen alerts, notifications screen, agent sidecard, YouTube browse,
' saved scripts. Shares m with MainScene.brs.

' ---------- events (long-poll task) ----------

sub startEvents()
    if m.cfg.server_url = "" then return
    if m.events <> invalid then
        m.events.control = "STOP"
    end if
    t = CreateObject("roSGNode", "EventTask")
    t.serverUrl = m.cfg.server_url
    t.token = m.cfg.token
    t.observeField("batch", "onEvents")
    t.observeField("connected", "onEventsConnected")
    m.events = t
    t.control = "RUN"
end sub

sub onEventsConnected()
    if m.events <> invalid and m.events.connected and m.eventsWasDown = true then
        ' Reconnected after an outage: resync everything we might have missed.
        loadSidecard()
        loadUnread()
        refreshData()
    end if
    m.eventsWasDown = not m.events.connected
end sub

sub onEvents(ev as Object)
    batch = ev.getData()
    if batch = invalid or batch.events = invalid then return
    dataDirty = false
    for each e in batch.events
        if e.type = "notification" then
            if e.data <> invalid then showNotification(e.data)
        else if e.type = "notification_read" then
            loadUnread()
            if m.overlay = "notifs" then loadNotifs()
            if m.overlay = "plane" then loadPlaneNotifs()
        else if e.type = "notification_dismiss" then
            if e.data <> invalid and e.data.id <> invalid then
                if e.data.id = 0 then
                    clearToasts()
                    if m.alertScreen.visible then hideAlert(false)
                else
                    removeToastById(e.data.id)
                    if m.alertId = e.data.id then hideAlert(false)
                end if
            end if
            loadUnread()
        else if e.type = "sidecard" then
            if e.data <> invalid then onSidecard(e.data)
        else if e.type = "mode" then
            if e.data <> invalid then
                if e.data.mode = "plane" then
                    name = ""
                    if e.data.mirror <> invalid then name = e.data.mirror
                    enterPlane(name, false)
                else
                    exitPlane(false)
                end if
            end if
        else if e.type = "plane" then
            if e.data <> invalid then applyPlaneConfig(e.data)
        else if e.type = "data" then
            if e.data = invalid or e.data.kind <> "scripts" then dataDirty = true
        end if
    end for
    if dataDirty then refreshData()
end sub

' ---------- notifications: toasts + full-screen ----------

function levelColor(n as Object) as String
    if n.color <> invalid and n.color <> "" then return n.color
    if n.level = "urgent" then return "#FF6B6B"
    if n.level = "warn" then return "#FFD27A"
    return "#4C8DFF"
end function

sub showNotification(n as Object)
    if n = invalid or n.id = invalid then return
    if n.dismissed_at <> invalid then return
    if n.sound = true then playChime()
    if n.fullscreen = true then
        showAlert(n)
    else if m.overlay = "plane" then
        ' In plane mode normal notifications land in the sidecar, not as toasts.
        loadPlaneNotifs()
    else
        addToast(n)
    end if
    loadUnread()
end sub

sub playChime()
    if m.chimeContent = invalid then
        c = CreateObject("roSGNode", "ContentNode")
        c.url = "pkg:/sounds/chime.wav"
        m.chimeContent = c
        m.chime.content = c
    end if
    m.chime.control = "stop"
    m.chime.control = "play"
end sub

function hasToast(idStr as String) as Boolean
    for each t in m.toastList
        if t.id.ToStr() = idStr then return true
    end for
    return false
end function

sub addToast(n as Object)
    now = CreateObject("roDateTime").AsSeconds()
    dur = 10
    if n.duration_s <> invalid and n.duration_s > 0 then dur = n.duration_s
    g = CreateObject("roSGNode", "Group")
    bg = g.createChild("Rectangle")
    bg.width = 480
    bg.height = 118
    bg.color = "#1B3870"
    bar = g.createChild("Rectangle")
    bar.width = 8
    bar.height = 118
    bar.color = levelColor(n)
    title = g.createChild("Label")
    title.translation = [26, 14]
    title.width = 430
    title.color = "#E6EEFF"
    title.font = "font:MediumBoldSystemFont"
    NovaFontSize(title, 28)
    ttl = n.title
    if n.icon <> invalid and n.icon <> "" then ttl = n.icon + "  " + ttl
    title.text = ttl
    body = g.createChild("Label")
    body.translation = [26, 52]
    body.width = 430
    body.height = 56
    body.wrap = true
    body.maxLines = 2
    body.color = "#8FA6CC"
    body.font = "font:SmallestSystemFont"
    NovaFontSize(body, 22)
    body.text = n.body
    m.toasts.appendChild(g)
    m.toastList.Push({ id: n.id, node: g, until: now + dur })
    while m.toastList.Count() > 3
        dismissToast(0, false)
    end while
    layoutToasts()
end sub

sub layoutToasts()
    y = 0
    for each t in m.toastList
        t.node.translation = [0, y]
        y = y + 130
    end for
end sub

sub dismissToast(idx as Integer, markRead as Boolean)
    if idx < 0 or idx >= m.toastList.Count() then return
    t = m.toastList[idx]
    m.toasts.removeChild(t.node)
    m.toastList.Delete(idx)
    layoutToasts()
    if markRead then apiCall("POST", "/api/v1/notifications/" + t.id.ToStr() + "/read", "", "nread")
end sub

sub removeToastById(id as Integer)
    for i = m.toastList.Count() - 1 to 0 step -1
        if m.toastList[i].id = id then dismissToast(i, false)
    end for
end sub

sub clearToasts()
    while m.toastList.Count() > 0
        dismissToast(0, false)
    end while
end sub

sub showAlert(n as Object)
    now = CreateObject("roDateTime").AsSeconds()
    dur = 20
    if n.duration_s <> invalid and n.duration_s > 0 then dur = n.duration_s
    m.alertId = n.id
    m.alertUntil = now + dur
    m.alertBar.color = levelColor(n)
    kicker = "ALERT"
    if n.level = "urgent" then kicker = "URGENT"
    if n.level = "warn" then kicker = "WARNING"
    if n.kind = "notification" and n.level = "info" then kicker = "NOTIFICATION"
    if n.source <> invalid and n.source <> "" then kicker = kicker + "   ·   from " + n.source
    if n.icon <> invalid and n.icon <> "" then kicker = n.icon + "   " + kicker
    m.alertKicker.text = kicker
    m.alertKicker.color = levelColor(n)
    m.alertTitle.text = n.title
    m.alertBody.text = n.body
    m.alertScreen.visible = true
    m.prevOverlay = m.overlay
    m.overlay = "alert"
    m.alertScreen.setFocus(true)
end sub

sub hideAlert(markRead as Boolean)
    if not m.alertScreen.visible then return
    m.alertScreen.visible = false
    id = m.alertId
    m.alertId = 0
    m.alertUntil = 0
    if markRead and id > 0 then apiCall("POST", "/api/v1/notifications/" + id.ToStr() + "/read", "", "nread")
    if m.prevOverlay <> invalid and m.prevOverlay <> "" then
        m.overlay = m.prevOverlay
        if m.overlay = "plane" then m.planeScreen.setFocus(true)
        if m.overlay = "notifs" then m.notifGrid.setFocus(true)
        if m.overlay = "yt" then m.ytGrid.setFocus(true)
    else
        m.overlay = ""
        setArea(m.focusArea)
    end if
    m.prevOverlay = ""
end sub

' Called once a second from onTick.
sub tickOverlays(now as Integer)
    if m.alertUntil > 0 and now >= m.alertUntil then hideAlert(false)
    for i = m.toastList.Count() - 1 to 0 step -1
        if now >= m.toastList[i].until then dismissToast(i, false)
    end for
    if now mod 15 = 0 then paintSideAge()
end sub

' ---------- unread badge ----------

sub loadUnread()
    apiCall("GET", "/api/v1/notifications?unread=true&limit=99", "", "unread")
end sub

sub onUnread(json as Object)
    if json = invalid or json.notifications = invalid then return
    m.unread = json.notifications.Count()
    if m.rail.content <> invalid then
        for i = 0 to m.rail.content.getChildCount() - 1
            c = m.rail.content.getChild(i)
            if c.kind = "notifications" then c.title = notifTileLabel()
        end for
    end if
end sub

function notifTileLabel() as String
    if m.unread > 0 then return "Notifications  (" + m.unread.ToStr() + ")"
    return "Notifications"
end function

' ---------- notifications screen ----------

sub openNotifications()
    m.overlay = "notifs"
    m.notifScreen.visible = true
    m.notifSub.text = "Loading..."
    loadNotifs()
    m.notifGrid.setFocus(true)
end sub

sub loadNotifs()
    apiCall("GET", "/api/v1/notifications?limit=60", "", "notifs")
end sub

sub onNotifs(json as Object)
    if json = invalid or json.notifications = invalid then return
    m.notifs = json.notifications
    content = CreateObject("roSGNode", "ContentNode")
    unread = 0
    for each n in m.notifs
        c = content.CreateChild("ContentNode")
        c.title = n.title
        c.description = n.body
        isUnread = (n.read_at = invalid)
        if isUnread then unread = unread + 1
        c.addFields({ when: timeAgo(isoToSeconds(n.created_at)), unread: isUnread, accent: levelColor(n), nid: n.id })
    end for
    keep = m.notifGrid.itemFocused
    m.notifGrid.content = content
    if keep >= 0 and keep < m.notifs.Count() then m.notifGrid.jumpToItem = keep
    m.notifEmpty.visible = (m.notifs.Count() = 0)
    if m.notifs.Count() = 0 then
        m.notifSub.text = ""
    else
        m.notifSub.text = m.notifs.Count().ToStr() + " recent   ·   " + unread.ToStr() + " unread"
    end if
end sub

sub onNotifSelected()
    idx = m.notifGrid.itemSelected
    if idx < 0 or idx >= m.notifs.Count() then return
    n = m.notifs[idx]
    c = m.notifGrid.content.getChild(idx)
    if c.unread then
        c.unread = false
        apiCall("POST", "/api/v1/notifications/" + n.id.ToStr() + "/read", "", "nread")
    else
        ' Already read: show it big again.
        n.fullscreen = true
        showAlert(n)
    end if
end sub

' ---------- sidecard ----------

sub loadSidecard()
    apiCall("GET", "/api/v1/sidecard", "", "sidecard")
end sub

sub onSidecard(json as Object)
    if json = invalid then return
    card = json.card
    entries = json.entries
    if entries = invalid then entries = []
    m.sidecard = card
    m.sideEntries = entries
    if m.overlay = "plane" then paintPlaneSide()
    empty = true
    if card <> invalid then
        if card.headline <> invalid and card.headline <> "" then empty = false
        if card.body <> invalid and card.body <> "" then empty = false
        if card.bullets <> invalid and card.bullets.Count() > 0 then empty = false
        if card.rows <> invalid and card.rows.Count() > 0 then empty = false
    end if
    if entries.Count() > 0 then empty = false
    m.sideGroup.visible = not empty
    if empty then
        if m.focusArea = "side" then setArea("notes")
        layoutRight()
        return
    end if
    accent = "#4C8DFF"
    if card <> invalid and card.accent <> invalid and card.accent <> "" then accent = card.accent
    m.sideBar.color = accent
    m.top.findNode("sideTitle").color = accent
    head = ""
    if card <> invalid and card.headline <> invalid then head = card.headline
    m.sideHead.text = head
    if head = "" then
        m.sideBody.translation = [22, 50]
        m.sideBody.height = 330
    else
        m.sideBody.translation = [22, 120]
        m.sideBody.height = 260
    end if
    txt = ""
    if card <> invalid then
        if card.body <> invalid and card.body <> "" then txt = card.body + Chr(10)
        if card.bullets <> invalid and card.bullets.Count() > 0 then
            if txt <> "" then txt = txt + Chr(10)
            for each b in card.bullets
                txt = txt + "•  " + b + Chr(10)
            end for
        end if
        if card.rows <> invalid and card.rows.Count() > 0 then
            if txt <> "" then txt = txt + Chr(10)
            for each r in card.rows
                txt = txt + r.key + ":  " + r.value + Chr(10)
            end for
        end if
    end if
    if entries.Count() > 0 then
        if txt <> "" then txt = txt + Chr(10) + "──────────────" + Chr(10)
        for each e in entries
            line = UCase(e.title)
            if line <> "" then line = line + "   ·   "
            txt = txt + line + timeAgo(isoToSeconds(e.created_at)) + Chr(10)
            if e.body <> "" then txt = txt + e.body + Chr(10)
            txt = txt + Chr(10)
        end for
    end if
    m.sideBody.text = txt
    m.sideUpdated = 0
    if card <> invalid then
        if card.updated_at <> invalid then m.sideUpdated = isoToSeconds(card.updated_at)
        m.sideStamp = card.timestamp
    end if
    if m.sideUpdated = 0 and entries.Count() > 0 then m.sideUpdated = isoToSeconds(entries[0].created_at)
    paintSideAge()
    layoutRight()
end sub

sub paintSideAge()
    if not m.sideGroup.visible then return
    s = ""
    if m.sideUpdated > 0 then s = "updated " + timeAgo(m.sideUpdated)
    if m.sideStamp <> invalid and m.sideStamp <> "" then
        if s <> "" then s = m.sideStamp + "   ·   " + s else s = m.sideStamp
    end if
    m.sideAge.text = s
end sub

' Notes panel takes the whole right column when the sidecard is empty.
sub layoutRight()
    if m.sideGroup.visible then
        setNotesBox(620, 360)
    else
        setNotesBox(196, 784)
    end if
end sub

sub setNotesBox(y as Integer, h as Integer)
    m.notesGroup.translation = [1380, y]
    m.notesPanel.height = h
    m.notesFocus.height = h + 8
    m.notes.height = h - 70
end sub

sub confirmClearSidecard()
    dlg = CreateObject("roSGNode", "StandardMessageDialog")
    dlg.title = "Clear the agent sidecard?"
    dlg.message = ["The headline, bullets and feed entries are removed from the TV and the web UI."]
    dlg.buttons = ["Clear", "Cancel"]
    dlg.observeField("buttonSelected", "onClearSideButton")
    m.top.dialog = dlg
end sub

sub onClearSideButton()
    dlg = m.top.dialog
    if dlg = invalid then return
    if dlg.buttonSelected = 0 then apiCall("DELETE", "/api/v1/sidecard", "", "clearside")
    dlg.close = true
end sub

' ---------- YouTube browse ----------

sub openYouTube()
    m.overlay = "yt"
    m.ytScreen.visible = true
    if m.ytSources = invalid then
        m.ytSources = [{ label: "Popular", path: "/api/v1/youtube/popular" }, { label: "Subscriptions", path: "/api/v1/youtube/feed" }, { label: "Liked", path: "/api/v1/youtube/liked" }]
        for each ch in m.ytChannels
            m.ytSources.Push({ label: ch.label, path: "/api/v1/youtube/channel/" + ch.id })
        end for
    end if
    ytLoad()
    m.ytGrid.setFocus(true)
end sub

sub ytLoad()
    paintYtTabs()
    m.ytMsg.visible = true
    m.ytMsg.text = "Loading..."
    m.ytGrid.content = CreateObject("roSGNode", "ContentNode")
    if m.ytQueryText <> "" then
        m.ytQuery.text = "Search: " + m.ytQueryText
        apiCall("GET", "/api/v1/youtube/search?limit=24&q=" + urlEnc(m.ytQueryText), "", "yt")
    else
        m.ytQuery.text = ""
        apiCall("GET", m.ytSources[m.ytSource].path + "?limit=24", "", "yt")
    end if
end sub

sub paintYtTabs()
    t = ""
    for i = 0 to m.ytSources.Count() - 1
        if i > 0 then t = t + "      "
        if i = m.ytSource and m.ytQueryText = "" then
            t = t + "[ " + m.ytSources[i].label + " ]"
        else
            t = t + m.ytSources[i].label
        end if
    end for
    m.ytTabs.text = t
end sub

sub onVideos(json as Object)
    if json = invalid or json.videos = invalid then return
    m.ytVideos = json.videos
    content = CreateObject("roSGNode", "ContentNode")
    for each v in m.ytVideos
        c = content.CreateChild("ContentNode")
        c.title = v.title
        c.description = v.channel
        c.hdPosterUrl = v.thumb
        c.addFields({ launch: v.launch, vid: v.id })
    end for
    m.ytGrid.content = content
    if m.ytVideos.Count() = 0 then
        ytMessage("Nothing here.")
    else
        m.ytMsg.visible = false
        m.ytGrid.jumpToItem = 0
    end if
end sub

sub ytMessage(msg as String)
    m.ytMsg.text = msg
    m.ytMsg.visible = true
end sub

sub onVideoSelected()
    idx = m.ytGrid.itemSelected
    if idx < 0 or idx >= m.ytVideos.Count() then return
    v = m.ytVideos[idx]
    showToast("Opening in YouTube...")
    apiCall("POST", "/api/v1/tv/launch/837?" + v.launch, "", "action")
end sub

sub ytSearchDialog()
    dlg = CreateObject("roSGNode", "StandardKeyboardDialog")
    dlg.title = "Search YouTube"
    dlg.text = m.ytQueryText
    dlg.buttons = ["Search", "Clear search", "Cancel"]
    dlg.observeField("buttonSelected", "onYtSearchButton")
    m.top.dialog = dlg
end sub

sub onYtSearchButton()
    dlg = m.top.dialog
    if dlg = invalid then return
    b = dlg.buttonSelected
    if b = 0 then
        m.ytQueryText = dlg.text
        ytLoad()
    else if b = 1 then
        m.ytQueryText = ""
        ytLoad()
    end if
    dlg.close = true
    m.ytGrid.setFocus(true)
end sub

function urlEnc(s as String) as String
    return CreateObject("roUrlTransfer").Escape(s)
end function

' ---------- scripts ----------

sub openScripts()
    showToast("Loading scripts...")
    apiCall("GET", "/api/v1/scripts", "", "scripts")
end sub

sub onScripts(json as Object)
    if json = invalid or json.scripts = invalid then return
    m.scriptsList = json.scripts
    clearToast()
    dlg = CreateObject("roSGNode", "StandardMessageDialog")
    dlg.title = "Run a script"
    if m.scriptsList.Count() = 0 then
        dlg.message = ["No saved scripts. Create one in the web UI (Scripts tab) or with POST /api/v1/scripts."]
        dlg.buttons = ["Close"]
    else
        dlg.message = ["Scripts run on the server in a sandbox. Pick one:"]
        names = []
        for i = 0 to m.scriptsList.Count() - 1
            if i < 8 then names.Push(m.scriptsList[i].name)
        end for
        names.Push("Cancel")
        dlg.buttons = names
    end if
    dlg.observeField("buttonSelected", "onScriptButton")
    m.top.dialog = dlg
end sub

sub onScriptButton()
    dlg = m.top.dialog
    if dlg = invalid then return
    b = dlg.buttonSelected
    if b >= 0 and b < m.scriptsList.Count() and b < 8 then
        sc = m.scriptsList[b]
        showToast("Running " + sc.name + "...")
        apiCall("POST", "/api/v1/scripts/" + sc.id.ToStr() + "/run", "", "scriptrun")
    end if
    dlg.close = true
end sub

sub onScriptRun(json as Object)
    if json = invalid then return
    if json.ok = true then
        msg = "Script done"
        if json.value <> invalid then msg = msg + ": " + FormatJson(json.value)
        showToast(Left(msg, 60))
    else
        err = "error"
        if json.error <> invalid then err = json.error
        showToast(Left("Script failed: " + err, 60))
    end if
end sub

' ---------- overlay plumbing ----------

sub closeOverlay()
    m.notifScreen.visible = false
    m.ytScreen.visible = false
    m.overlay = ""
    setArea(m.focusArea)
end sub

function overlayKey(key as String) as Boolean
    if m.overlay = "plane" then
        return planeKey(key)
    else if m.overlay = "alert" then
        if key = "back" or key = "OK" then hideAlert(true)
        return true
    else if m.overlay = "notifs" then
        if key = "back" then
            closeOverlay()
        else if key = "options" then
            apiCall("POST", "/api/v1/notifications/read-all", "", "nread")
            loadNotifs()
        else if key = "replay" then
            apiCall("DELETE", "/api/v1/notifications", "", "nread")
            m.notifs = []
            m.notifGrid.content = CreateObject("roSGNode", "ContentNode")
            m.notifEmpty.visible = true
            m.notifSub.text = ""
        else
            return false
        end if
        return true
    else if m.overlay = "yt" then
        if key = "back" then
            if m.ytQueryText <> "" then
                m.ytQueryText = ""
                ytLoad()
            else
                closeOverlay()
            end if
        else if key = "options" then
            ytSearchDialog()
        else if key = "play" then
            m.ytQueryText = ""
            m.ytSource = (m.ytSource + 1) mod m.ytSources.Count()
            ytLoad()
        else if key = "replay" then
            ytLoad()
        else
            return false
        end if
        return true
    end if
    return false
end function

' ---------- time helpers ----------

' Seconds since the epoch for an RFC 3339 string such as
' 2026-12-03T21:11:00.123-05:00 or 2026-12-03T02:11:00Z. 0 if unparsable.
function isoToSeconds(iso as Dynamic) as Integer
    if iso = invalid or Len(iso) < 19 then return 0
    dt = CreateObject("roDateTime")
    dt.FromISO8601String(Left(iso, 19) + "Z")
    secs = dt.AsSeconds()
    if secs = 0 then return 0
    rest = Mid(iso, 20)
    ' Drop fractional seconds.
    p = Instr(1, rest, "+")
    if p = 0 then p = Instr(1, rest, "-")
    if p > 0 then
        off = Mid(rest, p)
        sign = 1
        if Left(off, 1) = "-" then sign = -1
        hh = Val(Mid(off, 2, 2))
        mm = 0
        if Len(off) >= 6 then mm = Val(Mid(off, 5, 2))
        secs = secs - sign * (hh * 3600 + mm * 60)
    end if
    return secs
end function

function timeAgo(secs as Integer) as String
    if secs <= 0 then return ""
    d = CreateObject("roDateTime").AsSeconds() - secs
    if d < 45 then return "just now"
    if d < 3600 then return (Int(d / 60)).ToStr() + " min ago"
    if d < 86400 then return (Int(d / 3600)).ToStr() + " h ago"
    return (Int(d / 86400)).ToStr() + " d ago"
end function
