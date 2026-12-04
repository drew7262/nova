sub init()
    m.top.functionName = "run"
end sub

sub run()
    etag = ""
    seq = 0
    fs = CreateObject("roFileSystem")
    for each f in fs.Find("tmp:/", "^plane_.*\.jpg$")
        fs.Delete("tmp:/" + f)
    end for
    port = CreateObject("roMessagePort")
    while true
        url = m.top.serverUrl + m.top.path
        xfer = CreateObject("roUrlTransfer")
        xfer.SetMessagePort(port)
        xfer.SetUrl(url)
        xfer.RetainBodyOnError(true)
        if Left(url, 6) = "https:" then
            xfer.SetCertificatesFile("common:/certs/ca-bundle.crt")
            xfer.InitClientCertificates()
        end if
        if m.top.token <> "" then xfer.AddHeader("Authorization", "Bearer " + m.top.token)
        if etag <> "" then xfer.AddHeader("If-None-Match", etag)
        xfer.AddHeader("Accept", "image/jpeg")
        file = "tmp:/plane_" + (seq + 1).ToStr() + ".jpg"
        t0 = CreateObject("roTimespan")
        code = -1
        if xfer.AsyncGetToFile(file) then
            msg = wait(8000, port)
            if type(msg) = "roUrlEvent" then
                code = msg.GetResponseCode()
            else
                xfer.AsyncCancel()
            end if
        end if
        if code = 200 then
            newTag = ""
            hdrs = msg.GetResponseHeaders()
            if hdrs <> invalid then
                for each k in hdrs
                    if LCase(k) = "etag" then newTag = hdrs[k]
                end for
            end if
            etag = newTag
            seq = seq + 1
            m.top.frame = { file: file, etag: etag, seq: seq }
            m.top.error = ""
            m.top.online = true
            ' Two frames back is off screen by now.
            if seq > 2 then fs.Delete("tmp:/plane_" + (seq - 2).ToStr() + ".jpg")
        else
            fs.Delete(file)
            if code = 304 then
                m.top.online = true
                if m.top.error <> "" then m.top.error = ""
            else if code = 503 then
                m.top.error = "mirror starting"
                m.top.online = false
            else if code = 404 or code = 401 or code = 403 then
                m.top.error = "mirror unavailable (" + code.ToStr() + ")"
                m.top.online = false
            else
                m.top.error = "mirror offline"
                m.top.online = false
            end if
        end if
        ' Keep the cadence: sleep for what is left of the interval.
        rest = m.top.intervalMs - t0.TotalMilliseconds()
        if code <> 200 and code <> 304 and rest < 2000 then rest = 2000
        if rest < 200 then rest = 200
        sleep(rest)
    end while
end sub
