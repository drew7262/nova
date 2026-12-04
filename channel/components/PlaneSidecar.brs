' Shares helpers (isoToSeconds, timeAgo) by re-implementing the small ones:
' components cannot call MainScene functions.

sub init()
    for each id in ["bg", "chip", "kicker", "stamp", "headline", "rule", "rows", "empty"]
        m[id] = m.top.findNode(id)
    end for
    NovaFontSize(m.kicker, 20)
    NovaFontSize(m.stamp, 18)
    NovaFontSize(m.headline, 26)
    NovaFontSize(m.empty, 20)
    m.rowNodes = []
    for i = 0 to 3
        g = m.rows.createChild("Group")
        g.visible = false
        t = g.createChild("Label")
        t.font = "font:MediumBoldSystemFont"
        NovaFontSize(t, 22)
        t.color = "#E6EEFF"
        a = g.createChild("Label")
        a.font = "font:SmallestSystemFont"
        NovaFontSize(a, 18)
        a.color = "#8FA6CC"
        a.horizAlign = "right"
        b = g.createChild("Label")
        b.font = "font:SmallestSystemFont"
        NovaFontSize(b, 18)
        b.color = "#8FA6CC"
        b.translation = [0, 26]
        m.rowNodes.Push({ group: g, title: t, ago: a, body: b })
    end for
    m.geo = { x: 1460, y: 760, w: 420, h: 260, alpha: 0.6 }
    onGeometry()
end sub

sub onGeometry()
    g = m.top.geometry
    if g <> invalid then
        if g.w <> invalid and g.w >= 200 then m.geo.w = Int(g.w)
        if g.h <> invalid and g.h >= 120 then m.geo.h = Int(g.h)
        if g.x <> invalid then m.geo.x = Int(g.x)
        if g.y <> invalid then m.geo.y = Int(g.y)
        if g.alpha <> invalid and g.alpha > 0 then m.geo.alpha = g.alpha
    end if
    w = m.geo.w
    m.top.translation = [m.geo.x, m.geo.y]
    m.bg.width = w
    m.bg.height = m.geo.h
    m.bg.opacity = m.geo.alpha
    m.stamp.translation = [w - 218, 18]
    m.headline.width = w - 36
    m.rule.width = w - 36
    m.empty.width = w - 36
    paint()
end sub

sub paint()
    if m.rowNodes = invalid then return
    w = m.geo.w
    h = m.geo.h
    card = m.top.card
    accent = "#4C8DFF"
    head = ""
    stamp = ""
    if card <> invalid then
        if card.accent <> invalid and card.accent <> "" then accent = card.accent
        if card.headline <> invalid then head = card.headline
        if card.timestamp <> invalid and card.timestamp <> "" then
            stamp = card.timestamp
        else if card.updated_at <> invalid then
            stamp = pscAgo(pscIso(card.updated_at))
        end if
    end if
    m.chip.color = accent
    m.kicker.color = accent
    m.rule.color = accent
    m.stamp.text = stamp
    m.headline.text = head
    y = 46
    if head <> "" then
        m.headline.visible = true
        lines = 1
        if Len(head) > 26 then lines = 2
        y = y + lines * 32 + 4
    else
        m.headline.visible = false
    end if
    m.rule.translation = [18, y]
    y = y + 10
    notifs = m.top.notifs
    if notifs = invalid then notifs = []
    rowH = 50
    maxRows = Int((h - y - 8) / rowH)
    if maxRows > 4 then maxRows = 4
    if maxRows < 0 then maxRows = 0
    shown = 0
    for i = 0 to 3
        r = m.rowNodes[i]
        if i < maxRows and i < notifs.Count() then
            n = notifs[i]
            r.group.visible = true
            r.group.translation = [18, y + i * rowH]
            r.title.width = w - 36 - 120
            r.ago.width = 110
            r.ago.translation = [w - 36 - 110, 3]
            r.body.width = w - 36
            ttl = ""
            if n.title <> invalid then ttl = n.title
            if n.icon <> invalid and n.icon <> "" then ttl = n.icon + "  " + ttl
            r.title.text = ttl
            body = ""
            if n.body <> invalid then body = n.body
            r.body.text = body
            r.body.visible = (body <> "")
            r.ago.text = pscAgo(pscIso(n.created_at))
            col = "#E6EEFF"
            if n.id <> invalid and n.id = m.top.highlightId then
                col = accent
            else if n.level = "urgent" then
                col = "#FF6B6B"
            else if n.level = "warn" then
                col = "#FFD27A"
            end if
            r.title.color = col
            shown = shown + 1
        else
            r.group.visible = false
        end if
    end for
    m.empty.visible = (shown = 0 and maxRows > 0)
    m.empty.translation = [18, y + 4]
end sub

' --- time helpers (copies of MainOverlays' isoToSeconds/timeAgo) ---

function pscIso(iso as Dynamic) as Integer
    if iso = invalid or Len(iso) < 19 then return 0
    dt = CreateObject("roDateTime")
    dt.FromISO8601String(Left(iso, 19) + "Z")
    secs = dt.AsSeconds()
    if secs = 0 then return 0
    rest = Mid(iso, 20)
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

function pscAgo(secs as Integer) as String
    if secs <= 0 then return ""
    d = CreateObject("roDateTime").AsSeconds() - secs
    if d < 45 then return "just now"
    if d < 3600 then return (Int(d / 60)).ToStr() + " min ago"
    if d < 86400 then return (Int(d / 3600)).ToStr() + " h ago"
    return (Int(d / 86400)).ToStr() + " d ago"
end function
