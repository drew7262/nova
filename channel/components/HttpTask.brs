sub init()
    m.top.functionName = "run"
end sub

sub run()
    print "[nova http] "; m.top.method; " "; m.top.url
    m.top.response = NovaHttp(m.top.url, m.top.method, m.top.body, m.top.token, m.top.timeoutMs, m.top.tag)
end sub
