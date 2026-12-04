' Nova dashboard scene: rail (inputs/apps) | todos | clock + notes.

sub init()
    NovaFontSize(m.top.findNode("brand"), 30)
    NovaFontSize(m.top.findNode("railHint"), 22)
    NovaFontSize(m.top.findNode("listName"), 44)
    NovaFontSize(m.top.findNode("listCount"), 24)
    NovaFontSize(m.top.findNode("listTabs"), 22)
    NovaFontSize(m.top.findNode("empty"), 32)
    NovaFontSize(m.top.findNode("hint"), 22)
    NovaFontSize(m.top.findNode("clock"), 110)
    NovaFontSize(m.top.findNode("ampm"), 34)
    NovaFontSize(m.top.findNode("date"), 24)
    NovaFontSize(m.top.findNode("notesTitle"), 22)
    NovaFontSize(m.top.findNode("notes"), 24)
    NovaFontSize(m.top.findNode("status"), 20)
    NovaFontSize(m.top.findNode("toast"), 24)
    NovaFontSize(m.top.findNode("sideTitle"), 22)
    NovaFontSize(m.top.findNode("sideAge"), 20)
    NovaFontSize(m.top.findNode("sideHead"), 30)
    NovaFontSize(m.top.findNode("sideBody"), 24)
    NovaFontSize(m.top.findNode("notifTitle"), 44)
    NovaFontSize(m.top.findNode("notifSub"), 24)
    NovaFontSize(m.top.findNode("notifEmpty"), 32)
    NovaFontSize(m.top.findNode("notifHint"), 22)
    NovaFontSize(m.top.findNode("ytTitle"), 44)
    NovaFontSize(m.top.findNode("ytTabs"), 24)
    NovaFontSize(m.top.findNode("ytQuery"), 26)
    NovaFontSize(m.top.findNode("ytMsg"), 32)
    NovaFontSize(m.top.findNode("ytHint"), 22)
    NovaFontSize(m.top.findNode("alertKicker"), 26)
    NovaFontSize(m.top.findNode("alertTitle"), 72)
    NovaFontSize(m.top.findNode("alertBody"), 40)
    NovaFontSize(m.top.findNode("alertHint"), 24)
    m.cfg = NovaLoadConfig()
    for each id in ["rail", "todos", "notes", "notesFocus", "notesGroup", "notesPanel", "clock", "ampm", "date", "listName", "listCount", "listTabs", "empty", "status", "toast", "hint", "brand", "sideGroup", "sideFocus", "sidePanel", "sideBar", "sideAge", "sideHead", "sideBody", "notifScreen", "notifSub", "notifGrid", "notifEmpty", "ytScreen", "ytTabs", "ytQuery", "ytGrid", "ytMsg", "toasts", "alertScreen", "alertBar", "alertKicker", "alertTitle", "alertBody", "chime"]
        m[id] = m.top.findNode(id)
    end for
    m.lists = []
    m.listIndex = 0
    m.items = []
    m.pending = {}
    m.focusArea = "rail"
    m.overlay = ""
    m.toastList = []
    m.alertUntil = 0
    m.alertId = 0
    m.unread = 0
    m.sidecard = invalid
    m.sideEntries = []
    m.sideUpdated = 0
    m.notifs = []
    m.ytVideos = []
    m.ytSource = 0
    m.ytQueryText = ""
    m.scriptsList = []
    m.ytChannels = []
    m.ytSources = invalid
    m.notifGrid.observeField("itemSelected", "onNotifSelected")
    m.ytGrid.observeField("itemSelected", "onVideoSelected")
    layoutRight()
    initPlane()
    m.rail.observeField("itemFocused", "onActivity")
    m.todos.observeField("itemFocused", "onActivity")

    m.rail.observeField("itemSelected", "onTileSelected")
    m.todos.observeField("itemSelected", "onTodoSelected")

    m.clockTimer = m.top.findNode("clockTimer")
    m.clockTimer.observeField("fire", "onTick")
    m.clockTimer.control = "start"
    m.refreshTimer = m.top.findNode("refreshTimer")
    m.refreshTimer.observeField("fire", "refreshData")
    m.refreshTimer.control = "start"
    m.tilesTimer = m.top.findNode("tilesTimer")
    m.tilesTimer.observeField("fire", "loadTiles")
    m.tilesTimer.control = "start"
    m.toastTimer = m.top.findNode("toastTimer")
    m.toastTimer.observeField("fire", "clearToast")

    onTick()
    if m.cfg.server_url = "" then
        m.status.text = "No server configured. Press * to set the server URL."
    else
        m.status.text = shortUrl(m.cfg.server_url) + "   ·   connecting"
    end if
    loadTiles()
    refreshData()
    loadSidecard()
    loadUnread()
    apiCall("GET", "/api/v1/youtube/status", "", "ytstatus")
    startEvents()
    m.rail.setFocus(true)
    m.top.observeField("isScreensaver", "onScreensaver")
    onLaunchArgs()
end sub

sub onLaunchArgs()
    handleArgs(m.top.launchArgs)
end sub

sub onScreensaver()
    if m.top.isScreensaver then
        m.hint.text = "Screensaver   ·   press any key to exit"
    end if
end sub

sub onInputArgs()
    handleArgs(m.top.inputArgs)
end sub

' Launch / ECP input args: nova=refresh | nova=alert&id=N | nova=notifications | nova=youtube
sub handleArgs(args as Object)
    if args = invalid or args.nova = invalid then return
    if args.nova = "refresh" then
        refreshData()
    else if args.nova = "alert" and args.id <> invalid then
        if m.alertId.ToStr() <> args.id and not hasToast(args.id) then
            apiCall("GET", "/api/v1/notifications/" + args.id, "", "notifone")
        end if
    else if args.nova = "notifications" then
        openNotifications()
    else if args.nova = "youtube" then
        openYouTube()
    else if args.nova = "plane" then
        name = ""
        if args.mirror <> invalid then name = args.mirror
        enterPlane(name, false)
    else if args.nova = "dashboard" then
        exitPlane(false)
    end if
end sub

' ---------- clock ----------

sub onTick()
    dt = CreateObject("roDateTime")
    dt.ToLocalTime()
    h = dt.GetHours()
    ampm = "AM"
    if h >= 12 then ampm = "PM"
    h12 = h mod 12
    if h12 = 0 then h12 = 12
    mm = dt.GetMinutes().ToStr()
    if Len(mm) < 2 then mm = "0" + mm
    m.clock.text = h12.ToStr() + ":" + mm
    m.ampm.text = ampm
    m.date.text = dt.AsDateStringLoc("full")
    now = CreateObject("roDateTime").AsSeconds()
    tickOverlays(now)
    tickPlane(now)
end sub

' ---------- HTTP plumbing ----------

sub apiCall(method as String, path as String, body as String, tag as String)
    if m.cfg.server_url = "" then return
    print "[nova] api "; method; " "; m.cfg.server_url + path; " tag="; tag
    t = CreateObject("roSGNode", "HttpTask")
    t.url = m.cfg.server_url + path
    t.method = method
    t.body = body
    t.token = m.cfg.token
    t.tag = tag
    t.observeField("response", "onApi")
    m.pending[tag] = t
    t.control = "RUN"
end sub

sub onApi(ev as Object)
    r = ev.getData()
    if r = invalid then return
    print "[nova] api done tag="; r.tag; " code="; r.code; " err="; r.error; " ms="; r.ms
    tag = r.tag
    m.pending.Delete(tag)
    if r.code < 200 or r.code >= 300 then
        msg = "HTTP " + r.code.ToStr()
        if r.error <> "" then msg = r.error
        if r.code = 401 then msg = "bad API token (press * to fix)"
        m.status.text = shortUrl(m.cfg.server_url) + "   ·   " + msg
        print "[nova] api "; tag; " failed: "; msg
        if tag = "action" or tag = "toggle" or tag = "delete" or tag = "scriptrun" or tag = "mode" then showToast("Failed: " + msg)
        if tag = "yt" then ytMessage(msg)
        return
    end if
    m.status.text = shortUrl(m.cfg.server_url) + "   ·   synced " + m.clock.text + " " + m.ampm.text
    if tag = "tiles" then
        onTiles(r.json)
    else if tag = "lists" then
        onLists(r.json)
    else if tag = "items" then
        onItems(r.json)
    else if tag = "notes" then
        m.notesData = r.json
        paintNotes()
    else if tag = "quick" then
        m.quickData = r.json
        paintNotes()
    else if tag = "toggle" or tag = "delete" then
        loadItems()
        loadLists()
    else if tag = "action" then
        showToast("Done")
    else if tag = "sidecard" then
        onSidecard(r.json)
    else if tag = "unread" then
        onUnread(r.json)
    else if tag = "notifs" then
        onNotifs(r.json)
    else if tag = "notifone" then
        if r.json <> invalid then showNotification(r.json)
    else if tag = "nread" then
        loadUnread()
    else if tag = "clearside" then
        showToast("Sidecard cleared")
    else if tag = "yt" then
        onVideos(r.json)
    else if tag = "scripts" then
        onScripts(r.json)
    else if tag = "scriptrun" then
        onScriptRun(r.json)
    else if tag = "planenotifs" then
        onPlaneNotifs(r.json)
    else if tag = "mode" then
        ' Mode reported; nothing to paint.
    else if tag = "ytstatus" then
        if r.json <> invalid and r.json.channels <> invalid then
            m.ytChannels = r.json.channels
            m.ytSources = invalid
        end if
    end if
end sub

' ---------- data loads ----------

sub loadTiles()
    apiCall("GET", "/api/v1/tv/tiles", "", "tiles")
end sub

sub refreshData()
    loadLists()
    apiCall("GET", "/api/v1/notes", "", "notes")
    apiCall("GET", "/api/v1/quicktext", "", "quick")
end sub

sub loadLists()
    apiCall("GET", "/api/v1/lists", "", "lists")
end sub

sub loadItems()
    if m.lists.Count() = 0 then return
    l = m.lists[m.listIndex]
    apiCall("GET", "/api/v1/lists/" + l.id.ToStr() + "/items", "", "items")
end sub

sub onTiles(json as Object)
    if json = invalid or json.tiles = invalid then return
    if json.plane <> invalid then applyPlaneConfig(json.plane)
    content = CreateObject("roSGNode", "ContentNode")
    for each t in json.tiles
        n = content.CreateChild("ContentNode")
        n.title = t.label
        n.addFields({ action: t.action, kind: t.kind, tileId: t.id, iconUrl: "", subtitle: "" })
        if t.kind = "app" then
            n.subtitle = ""
            if t.icon <> invalid and t.icon <> "" then n.iconUrl = m.cfg.server_url + t.icon + "?token=" + m.cfg.token
        end if
    end for
    ' Extra tiles at the bottom: Notifications, Scripts, Roku Home and Settings.
    n = content.CreateChild("ContentNode")
    n.title = notifTileLabel()
    n.addFields({ action: "", kind: "notifications", tileId: "notifications", iconUrl: "", subtitle: "" })
    n = content.CreateChild("ContentNode")
    n.title = "Scripts"
    n.addFields({ action: "", kind: "scripts", tileId: "scripts", iconUrl: "", subtitle: "" })
    n = content.CreateChild("ContentNode")
    n.title = "Roku Home"
    n.addFields({ action: "/api/v1/tv/home", kind: "home", tileId: "home", iconUrl: "", subtitle: "" })
    n = content.CreateChild("ContentNode")
    n.title = "Settings"
    n.addFields({ action: "", kind: "settings", tileId: "settings", iconUrl: "", subtitle: "" })
    m.rail.content = content
end sub

sub onLists(json as Object)
    if json = invalid or json.lists = invalid then return
    m.lists = json.lists
    if m.lists.Count() = 0 then
        m.listName.text = "Todos"
        m.listCount.text = "No lists yet. Add one from the web UI."
        m.listTabs.text = ""
        m.items = []
        m.todos.content = CreateObject("roSGNode", "ContentNode")
        return
    end if
    if m.listIndex >= m.lists.Count() then m.listIndex = 0
    paintListHeader()
    loadItems()
end sub

sub paintListHeader()
    l = m.lists[m.listIndex]
    m.listName.text = l.name
    txt = l.open_count.ToStr() + " open"
    if l.done_count > 0 then txt = txt + "   ·   " + l.done_count.ToStr() + " done"
    m.listCount.text = txt
    if m.lists.Count() > 1 then
        m.listTabs.text = (m.listIndex + 1).ToStr() + " / " + m.lists.Count().ToStr() + "  >"
    else
        m.listTabs.text = ""
    end if
end sub

sub onItems(json as Object)
    if json = invalid or json.items = invalid then return
    m.items = json.items
    content = CreateObject("roSGNode", "ContentNode")
    for each it in m.items
        n = content.CreateChild("ContentNode")
        n.title = it.title
        n.addFields({ done: it.done, meta: itemMeta(it), prio: it.priority, itemId: it.id })
    end for
    keep = m.todos.itemFocused
    m.todos.content = content
    if keep >= 0 and keep < m.items.Count() then m.todos.jumpToItem = keep
    m.empty.visible = (m.items.Count() = 0)
    if m.items.Count() = 0 then m.empty.text = "Nothing to do. Add items from the web UI or API."
end sub

function itemMeta(it as Object) as String
    parts = []
    if it.due_at <> invalid and it.due_at <> "" then parts.Push("Due " + fmtDue(it.due_at))
    if it.tags <> invalid then
        for each t in it.tags
            parts.Push("#" + t)
        end for
    end if
    if it.notes <> invalid and it.notes <> "" then parts.Push("notes")
    out = ""
    for i = 0 to parts.Count() - 1
        if i > 0 then out = out + "   "
        out = out + parts[i]
    end for
    return out
end function

function fmtDue(iso as String) as String
    dt = CreateObject("roDateTime")
    dt.FromISO8601String(iso)
    if dt.AsSeconds() = 0 then return iso
    dt.ToLocalTime()
    now = CreateObject("roDateTime")
    now.ToLocalTime()
    h = dt.GetHours()
    ampm = "AM"
    if h >= 12 then ampm = "PM"
    h12 = h mod 12
    if h12 = 0 then h12 = 12
    mm = dt.GetMinutes().ToStr()
    if Len(mm) < 2 then mm = "0" + mm
    t = h12.ToStr() + ":" + mm + " " + ampm
    ' Both are local time, so whole days since the epoch compare cleanly.
    dayDiff = Int(dt.AsSeconds() / 86400) - Int(now.AsSeconds() / 86400)
    if dayDiff = 0 then return "today " + t
    if dayDiff = 1 then return "tomorrow " + t
    if dayDiff < 0 then return "overdue " + dt.AsDateStringLoc("short")
    return dt.AsDateStringLoc("short") + " " + t
end function

' ---------- notes ----------

sub paintNotes()
    txt = ""
    if m.quickData <> invalid and m.quickData.text <> invalid and m.quickData.text <> "" then
        txt = m.quickData.text + Chr(10) + Chr(10)
    end if
    if m.notesData <> invalid and m.notesData.notes <> invalid then
        for each n in m.notesData.notes
            if n.pinned = true then
                if n.title <> "" then txt = txt + UCase(n.title) + Chr(10)
                txt = txt + n.body + Chr(10) + Chr(10)
            end if
        end for
    end if
    if txt = "" then txt = "Pin a note or set quick text from the web UI to see it here."
    m.notes.text = txt
end sub

' ---------- actions ----------

sub onTileSelected()
    idx = m.rail.itemSelected
    c = m.rail.content.getChild(idx)
    if c = invalid then return
    if c.kind = "settings" then
        openSettings()
        return
    else if c.kind = "notifications" then
        openNotifications()
        return
    else if c.kind = "scripts" then
        openScripts()
        return
    else if c.kind = "youtube" then
        openYouTube()
        return
    else if c.kind = "mirror" then
        enterPlane(c.action, true)
        return
    end if
    showToast(c.title + "...")
    apiCall("POST", c.action, "", "action")
end sub

sub onTodoSelected()
    idx = m.todos.itemSelected
    if idx < 0 or idx >= m.items.Count() then return
    it = m.items[idx]
    ' Optimistic flip so the box reacts instantly.
    c = m.todos.content.getChild(idx)
    c.done = not c.done
    apiCall("POST", "/api/v1/items/" + it.id.ToStr() + "/toggle", "", "toggle")
end sub

sub nextList()
    if m.lists.Count() < 2 then return
    m.listIndex = (m.listIndex + 1) mod m.lists.Count()
    paintListHeader()
    loadItems()
end sub

sub showToast(msg as String)
    m.toast.text = msg
    m.toastTimer.control = "stop"
    m.toastTimer.control = "start"
end sub

sub clearToast()
    m.toast.text = ""
end sub

' ---------- dialogs ----------

sub openDetails()
    idx = m.todos.itemFocused
    if idx < 0 or idx >= m.items.Count() then return
    it = m.items[idx]
    m.detailItem = it
    lines = []
    if it.notes <> invalid and it.notes <> "" then lines.Push(it.notes)
    if it.due_at <> invalid and it.due_at <> "" then lines.Push("Due: " + fmtDue(it.due_at))
    if it.tags <> invalid and it.tags.Count() > 0 then
        tg = ""
        for each t in it.tags
            tg = tg + "#" + t + " "
        end for
        lines.Push("Tags: " + tg)
    end if
    pr = ["none", "low", "medium", "high"]
    if it.priority > 0 then lines.Push("Priority: " + pr[it.priority])
    if it.done then lines.Push("Completed") else lines.Push("Not done")
    if lines.Count() = 0 then lines.Push("No details.")
    dlg = CreateObject("roSGNode", "StandardMessageDialog")
    dlg.title = it.title
    dlg.message = lines
    if it.done then
        dlg.buttons = ["Mark not done", "Delete", "Close"]
    else
        dlg.buttons = ["Mark done", "Delete", "Close"]
    end if
    dlg.observeField("buttonSelected", "onDetailsButton")
    m.top.dialog = dlg
end sub

sub onDetailsButton()
    dlg = m.top.dialog
    if dlg = invalid then return
    b = dlg.buttonSelected
    it = m.detailItem
    if b = 0 then
        apiCall("POST", "/api/v1/items/" + it.id.ToStr() + "/toggle", "", "toggle")
    else if b = 1 then
        apiCall("DELETE", "/api/v1/items/" + it.id.ToStr(), "", "delete")
    end if
    dlg.close = true
end sub

sub openSettings()
    dlg = CreateObject("roSGNode", "StandardKeyboardDialog")
    dlg.title = "Nova server URL"
    dlg.message = ["Address of the PC running nova.exe, e.g. http://192.168.0.85:8787"]
    dlg.text = m.cfg.server_url
    dlg.buttons = ["Save", "Set token", "Reset to installed", "Cancel"]
    dlg.observeField("buttonSelected", "onSettingsButton")
    m.top.dialog = dlg
end sub

sub onSettingsButton()
    dlg = m.top.dialog
    if dlg = invalid then return
    b = dlg.buttonSelected
    if b = 0 then
        url = dlg.text
        while Right(url, 1) = "/"
            url = Left(url, Len(url) - 1)
        end while
        NovaSaveConfig(url, m.cfg.token)
        m.cfg = NovaLoadConfig()
        dlg.close = true
        showToast("Server saved")
        loadTiles()
        refreshData()
    else if b = 1 then
        dlg.close = true
        openTokenDialog()
    else if b = 2 then
        NovaResetConfig()
        m.cfg = NovaLoadConfig()
        dlg.close = true
        showToast("Reset")
        loadTiles()
        refreshData()
    else
        dlg.close = true
    end if
end sub

sub openTokenDialog()
    dlg = CreateObject("roSGNode", "StandardKeyboardDialog")
    dlg.title = "API token"
    dlg.message = ["api_token from nova.json"]
    dlg.text = m.cfg.token
    dlg.buttons = ["Save", "Cancel"]
    dlg.observeField("buttonSelected", "onTokenButton")
    m.top.dialog = dlg
end sub

sub onTokenButton()
    dlg = m.top.dialog
    if dlg = invalid then return
    if dlg.buttonSelected = 0 then
        NovaSaveConfig(m.cfg.server_url, dlg.text)
        m.cfg = NovaLoadConfig()
        showToast("Token saved")
        loadTiles()
        refreshData()
    end if
    dlg.close = true
end sub

' ---------- focus / keys ----------

sub setArea(area as String)
    if area = "side" and not m.sideGroup.visible then area = "notes"
    m.focusArea = area
    m.notesFocus.visible = (area = "notes")
    m.sideFocus.visible = (area = "side")
    if area = "rail" then
        m.rail.setFocus(true)
    else if area = "todos" then
        m.todos.setFocus(true)
    else if area = "side" then
        m.sideBody.setFocus(true)
    else
        m.notes.setFocus(true)
    end if
end sub

function onKeyEvent(key as String, press as Boolean) as Boolean
    if not press then return false
    onActivity()
    if m.top.isScreensaver then return false
    if m.overlay <> "" then return overlayKey(key)
    if key = "right" then
        if m.focusArea = "rail" then
            setArea("todos")
        else if m.focusArea = "todos" then
            setArea("side")
        else if m.focusArea = "side" then
            setArea("notes")
        end if
        return true
    else if key = "left" then
        if m.focusArea = "notes" then
            setArea("side")
            if m.focusArea = "notes" then setArea("todos")
        else if m.focusArea = "side" then
            setArea("todos")
        else if m.focusArea = "todos" then
            setArea("rail")
        end if
        return true
    else if key = "down" and m.focusArea = "side" then
        setArea("notes")
        return true
    else if key = "up" and m.focusArea = "notes" and m.sideGroup.visible then
        setArea("side")
        return true
    else if key = "options" then
        if m.focusArea = "todos" and m.items.Count() > 0 then
            openDetails()
        else if m.focusArea = "side" then
            confirmClearSidecard()
        else
            openSettings()
        end if
        return true
    else if key = "play" then
        nextList()
        return true
    else if key = "replay" then
        showToast("Refreshing")
        loadTiles()
        refreshData()
        return true
    else if key = "back" then
        ' Back dismisses the newest toast; otherwise swallowed (this is the home screen).
        if m.toastList.Count() > 0 then dismissToast(m.toastList.Count() - 1, true)
        return true
    end if
    return false
end function

function shortUrl(u as String) as String
    if Left(u, 7) = "http://" then return Mid(u, 8)
    return u
end function
