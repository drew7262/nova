sub init()
    m.top.functionName = "run"
end sub

' Each request carries the ETag of the frame we have; the server answers 200
' with a new JPEG as soon as the picture changes (or 304 after ~20 s if not).
sub run()
    etag = ""
    n = 0
    fails = 0
    name = m.top.name
    while true
        n = n + 1
        path = "tmp:/plane_" + name + "_" + n.ToStr() + ".jpg"
        url = m.top.serverUrl + "/api/v1/mirror/frame.jpg?name=" + name + "&wait=20"
        xfer = CreateObject("roUrlTransfer")
        port = CreateObject("roMessagePort")
        xfer.SetMessagePort(port)
        if etag <> "" then url = url + "&etag=" + xfer.Escape(etag)
        xfer.SetUrl(url)
        xfer.RetainBodyOnError(true)
        if Left(url, 6) = "https:" then
            xfer.SetCertificatesFile("common:/certs/ca-bundle.crt")
            xfer.InitClientCertificates()
        end if
        if m.top.token <> "" then xfer.AddHeader("Authorization", "Bearer " + m.top.token)
        if not xfer.AsyncGetToFile(path) then
            m.top.status = "request not started"
            sleep(2000)
        else
            msg = wait(35000, port)
            if type(msg) = "roUrlEvent" then
                code = msg.GetResponseCode()
                if code = 200 then
                    fails = 0
                    hdrs = msg.GetResponseHeaders()
                    seq = 0
                    if hdrs <> invalid then
                        for each k in hdrs
                            lk = LCase(k)
                            if lk = "etag" then etag = hdrs[k]
                            if lk = "x-nova-seq" then seq = hdrs[k].ToInt()
                        end for
                    end if
                    m.top.status = ""
                    m.top.frame = { path: path, seq: seq, n: n }
                    old = "tmp:/plane_" + name + "_" + (n - 3).ToStr() + ".jpg"
                    DeleteFile(old)
                else
                    DeleteFile(path)
                    if code = 304 then
                        ' Nothing changed within the wait window; ask again.
                        fails = 0
                    else
                        fails = fails + 1
                        txt = "HTTP " + code.ToStr()
                        if code = 503 then
                            txt = "Mirror starting..."
                        else if code = 401 then
                            txt = "bad API token"
                        else if code = 404 or code = 412 then
                            txt = "No mirror configured"
                        else if code < 0 then
                            txt = msg.GetFailureReason()
                        end if
                        m.top.status = txt
                        if code = 401 then
                            sleep(15000)
                        else if fails > 5 then
                            sleep(5000)
                        else
                            sleep(2000)
                        end if
                    end if
                end if
            else
                xfer.AsyncCancel()
                DeleteFile(path)
                m.top.status = "timeout"
            end if
        end if
    end while
end sub
