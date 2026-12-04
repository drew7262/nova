sub init()
    for each id in ["bg", "bar", "dot", "title", "body", "when"]
        m[id] = m.top.findNode(id)
    end for
    NovaFontSize(m.title, 28)
    NovaFontSize(m.body, 22)
    NovaFontSize(m.when, 20)
end sub

sub onContent()
    c = m.top.itemContent
    if c = invalid then return
    m.title.text = c.title
    m.body.text = c.description
    m.when.text = c.when
    m.dot.visible = c.unread
    m.bar.color = c.accent
    onFocus()
end sub

sub onFocus()
    if m.top.itemHasFocus and m.top.gridHasFocus then
        m.bg.color = "#1B3870"
    else
        m.bg.color = "#152D5A"
    end if
end sub
