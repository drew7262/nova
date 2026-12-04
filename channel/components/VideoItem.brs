sub init()
    m.bg = m.top.findNode("bg")
    m.thumb = m.top.findNode("thumb")
    m.title = m.top.findNode("title")
    m.channel = m.top.findNode("channel")
    NovaFontSize(m.title, 24)
    NovaFontSize(m.channel, 20)
end sub

sub onContent()
    c = m.top.itemContent
    if c = invalid then return
    m.title.text = c.title
    m.channel.text = c.description
    if c.hdPosterUrl <> "" then m.thumb.uri = c.hdPosterUrl
    onFocus()
end sub

sub onFocus()
    if m.top.itemHasFocus and m.top.gridHasFocus then
        m.bg.color = "#4C8DFF"
        m.title.color = "#061126"
        m.channel.color = "#061126"
    else
        m.bg.color = "#152D5A"
        m.title.color = "#E6EEFF"
        m.channel.color = "#8FA6CC"
    end if
end sub
