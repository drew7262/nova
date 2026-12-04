' Shared helpers for reading server settings (pkg default, registry override).

function NovaLoadConfig() as Object
    cfg = { server_url: "", token: "", theme: {} }
    raw = ReadAsciiFile("pkg:/config/server.json")
    if raw <> "" then
        parsed = ParseJson(raw)
        if parsed <> invalid then cfg.Append(parsed)
    end if
    reg = CreateObject("roRegistrySection", "nova")
    if reg.Exists("server_url") then
        v = reg.Read("server_url")
        if v <> "" then cfg.server_url = v
    end if
    if reg.Exists("token") then
        v = reg.Read("token")
        if v <> "" then cfg.token = v
    end if
    return cfg
end function

sub NovaSaveConfig(serverUrl as String, token as String)
    reg = CreateObject("roRegistrySection", "nova")
    reg.Write("server_url", serverUrl)
    reg.Write("token", token)
    reg.Flush()
end sub

sub NovaResetConfig()
    reg = CreateObject("roRegistrySection", "nova")
    reg.Delete("server_url")
    reg.Delete("token")
    reg.Flush()
end sub

' Resize a label that uses a system font ("font:MediumSystemFont" etc).
sub NovaFontSize(node as Object, size as Integer)
    if node = invalid or node.font = invalid then return
    node.font.size = size
end sub
