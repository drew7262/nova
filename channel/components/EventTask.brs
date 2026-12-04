sub init()
    m.top.functionName = "run"
end sub

sub run()
    since = m.top.since
    failures = 0
    while true
        url = m.top.serverUrl + "/api/v1/events?since=" + since.ToStr() + "&wait=25"
        r = NovaHttp(url, "GET", "", m.top.token, 32000, "events")
        if r.code = 200 and r.json <> invalid then
            failures = 0
            m.top.connected = true
            if r.json.seq <> invalid then since = r.json.seq
            if r.json.events <> invalid and r.json.events.Count() > 0 then
                m.top.batch = r.json
            end if
        else
            failures = failures + 1
            m.top.connected = false
            if r.code = 401 then
                sleep(15000)
            else if failures > 3 then
                sleep(5000)
            else
                sleep(1500)
            end if
        end if
    end while
end sub
