sub init()
    NovaFontSize(m.top.findNode("label"), 34)
    NovaFontSize(m.top.findNode("sub"), 20)
    m.bg = m.top.findNode("bg")
    m.bar = m.top.findNode("bar")
    m.icon = m.top.findNode("icon")
    m.label = m.top.findNode("label")
    m.sub = m.top.findNode("sub")
end sub

sub onContent()
    c = m.top.itemContent
    if c = invalid then return
    m.label.text = c.title
    if c.hasField("iconUrl") and c.iconUrl <> "" then
        m.icon.uri = c.iconUrl
        m.icon.visible = true
        m.label.translation = [96, 0]
        m.label.width = 270
    else
        m.icon.visible = false
        m.label.translation = [28, 0]
    end if
    if c.hasField("subtitle") and c.subtitle <> "" then
        m.sub.text = c.subtitle
        m.sub.visible = true
        m.label.height = 56
    end if
    onFocus()
end sub

sub onFocus()
    focused = m.top.itemHasFocus and m.top.gridHasFocus
    if focused then
        m.bg.color = "#4C8DFF"
        m.label.color = "#061126"
        m.sub.color = "#061126"
        m.bar.visible = false
    else if m.top.itemHasFocus then
        ' Grid lost focus but this row is the remembered one.
        m.bg.color = "#1B3870"
        m.label.color = "#E6EEFF"
        m.sub.color = "#8FA6CC"
        m.bar.visible = true
    else
        m.bg.color = "#152D5A"
        m.label.color = "#E6EEFF"
        m.sub.color = "#8FA6CC"
        m.bar.visible = false
    end if
end sub
