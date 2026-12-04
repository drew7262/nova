sub init()
    NovaFontSize(m.top.findNode("check"), 30)
    NovaFontSize(m.top.findNode("title"), 34)
    NovaFontSize(m.top.findNode("meta"), 22)
    m.bg = m.top.findNode("bg")
    m.box = m.top.findNode("box")
    m.boxInner = m.top.findNode("boxInner")
    m.check = m.top.findNode("check")
    m.title = m.top.findNode("title")
    m.meta = m.top.findNode("meta")
    m.prio = m.top.findNode("prio")
end sub

sub onContent()
    c = m.top.itemContent
    if c = invalid then return
    m.title.text = c.title
    m.meta.text = c.meta
    m.meta.visible = (c.meta <> "")
    if c.meta = "" then
        m.title.translation = [90, 0]
        m.title.height = 92
    else
        m.title.translation = [90, 10]
        m.title.height = 48
    end if
    if c.done then
        m.boxInner.visible = false
        m.check.text = Chr(10003)
        m.title.color = "#8FA6CC"
    else
        m.boxInner.visible = true
        m.check.text = ""
        m.title.color = "#E6EEFF"
    end if
    m.prio.visible = (c.prio >= 2)
    if c.prio = 3 then m.prio.color = "#FF6B6B" else m.prio.color = "#FFD27A"
    onFocus()
end sub

sub onFocus()
    if m.top.itemHasFocus and m.top.gridHasFocus then
        m.bg.color = "#2A4F96"
    else
        m.bg.color = "#152D5A"
    end if
end sub
