sub init()
    m.cfg = NovaLoadConfig()
    m.clock = m.top.findNode("clock")
    m.date = m.top.findNode("date")
    m.status = m.top.findNode("status")
    m.probe = m.top.findNode("probe")
    m.timer = m.top.findNode("clockTimer")
    m.timer.observeField("fire", "onTick")
    m.timer.control = "start"
    onTick()
    m.status.text = "Server: " + m.cfg.server_url + Chr(10) + "Running ECP self-test against 127.0.0.1:8060 ..."
    m.probeTask = CreateObject("roSGNode", "EcpProbeTask")
    m.probeTask.serverUrl = m.cfg.server_url
    m.probeTask.token = m.cfg.token
    m.probeTask.observeField("result", "onProbe")
    m.probeTask.control = "RUN"
    m.top.setFocus(true)
end sub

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
    m.clock.text = h12.ToStr() + ":" + mm + " " + ampm
    m.date.text = dt.AsDateStringLoc("full")
end sub

sub onProbe()
    r = m.probeTask.result
    if r = invalid then return
    m.status.text = "ECP self-test: " + r.summary
    txt = ""
    for each s in r.steps
        line = s.host + s.path + " -> code " + s.code.ToStr()
        if s.error <> "" then line = line + " (" + s.error + ")"
        txt = txt + line + Chr(10)
    end for
    m.probe.text = txt
end sub

function onKeyEvent(key as String, press as Boolean) as Boolean
    if not press then return false
    print "[nova] key: "; key
    if key = "back" then return false
    return true
end function
