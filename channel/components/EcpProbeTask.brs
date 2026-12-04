sub init()
    m.top.functionName = "run"
end sub

sub run()
    steps = []
    hosts = ["http://127.0.0.1:8060", "http://localhost:8060"]
    ' Also try the TV's own LAN IP, which the device may route to itself.
    di = CreateObject("roDeviceInfo")
    ip = ""
    ips = di.GetIPAddrs()
    if ips <> invalid then
        for each k in ips
            ip = ips[k]
        end for
    end if
    if ip <> "" then hosts.Push("http://" + ip + ":8060")

    anyOk = false
    for each h in hosts
        r = NovaHttp(h + "/query/device-info", "GET", "", "", 3000, "device-info")
        ok = (r.code = 200 and Instr(1, r.body, "<device-info>") > 0)
        steps.Push({ host: h, path: "/query/device-info", code: r.code, ok: ok, error: r.error, ms: r.ms, snippet: Left(r.body, 120) })
        print "[nova probe] "; h; " device-info code="; r.code; " ok="; ok; " err="; r.error
        if ok then
            anyOk = true
            if m.top.doVolume then
                r2 = NovaHttp(h + "/keypress/VolumeUp", "POST", "", "", 3000, "VolumeUp")
                steps.Push({ host: h, path: "/keypress/VolumeUp", code: r2.code, ok: (r2.code >= 200 and r2.code < 300), error: r2.error, ms: r2.ms, snippet: Left(r2.body, 120) })
                print "[nova probe] "; h; " VolumeUp code="; r2.code; " err="; r2.error
                sleep(400)
                r3 = NovaHttp(h + "/keypress/VolumeDown", "POST", "", "", 3000, "VolumeDown")
                steps.Push({ host: h, path: "/keypress/VolumeDown", code: r3.code, ok: (r3.code >= 200 and r3.code < 300), error: r3.error, ms: r3.ms, snippet: Left(r3.body, 120) })
                r4 = NovaHttp(h + "/query/active-app", "GET", "", "", 3000, "active-app")
                steps.Push({ host: h, path: "/query/active-app", code: r4.code, ok: (r4.code = 200), error: r4.error, ms: r4.ms, snippet: Left(r4.body, 160) })
            end if
            exit for
        end if
    end for

    summary = "ECP self-call FAILED on all of: " + FormatJson(hosts)
    if anyOk then summary = "ECP self-call works"
    result = { ok: anyOk, summary: summary, steps: steps, model: di.GetModel(), osVersion: di.GetOSVersion(), ip: ip }
    m.top.result = result

    ' Report to the PC server so the result can be read without telnet.
    if m.top.serverUrl <> "" then
        NovaHttp(m.top.serverUrl + "/api/v1/channel/log", "POST", FormatJson({ event: "ecp_probe", result: result }), m.top.token, 4000, "report")
    end if
end sub
