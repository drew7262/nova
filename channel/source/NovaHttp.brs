' Performs a blocking HTTP request. Usable from any Task thread.
function NovaHttp(url as String, method as String, body as String, token as String, timeoutMs as Integer, tag as String) as Object
    t0 = CreateObject("roTimespan")
    result = { code: 0, body: "", json: invalid, error: "", tag: tag, ms: 0, url: url }
    xfer = CreateObject("roUrlTransfer")
    port = CreateObject("roMessagePort")
    xfer.SetMessagePort(port)
    xfer.SetUrl(url)
    xfer.RetainBodyOnError(true)
    xfer.EnableEncodings(true)
    if Left(url, 6) = "https:" then
        xfer.SetCertificatesFile("common:/certs/ca-bundle.crt")
        xfer.InitClientCertificates()
    end if
    if token <> "" then xfer.AddHeader("Authorization", "Bearer " + token)
    xfer.AddHeader("Accept", "application/json, text/xml, */*")
    if method = "GET" then
        ok = xfer.AsyncGetToString()
    else if method = "POST" then
        if body <> "" then xfer.AddHeader("Content-Type", "application/json")
        ok = xfer.AsyncPostFromString(body)
    else
        xfer.SetRequest(method)
        if body <> "" then xfer.AddHeader("Content-Type", "application/json")
        ok = xfer.AsyncPostFromString(body)
    end if
    if not ok then
        result.error = "request not started"
        return result
    end if
    msg = wait(timeoutMs, port)
    if type(msg) = "roUrlEvent" then
        result.code = msg.GetResponseCode()
        result.body = msg.GetString()
        if result.code < 0 then result.error = msg.GetFailureReason()
        first = Left(result.body, 1)
        if first = "{" or first = "[" then
            result.json = ParseJson(result.body)
            ' Error bodies look like {"error": "...", "status": 412}
            if result.code >= 400 and result.json <> invalid and result.json.error <> invalid then result.error = result.json.error
        end if
    else
        xfer.AsyncCancel()
        result.error = "timeout"
    end if
    result.ms = t0.TotalMilliseconds()
    return result
end function
