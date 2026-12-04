' Nova channel entry point. Also launched as a screensaver via RunScreenSaver.
sub Main(args as Dynamic)
    print "[nova] Main launched, args: "; FormatJson(args)
    RunNova(args, false)
end sub

sub RunScreenSaver(args as Dynamic)
    print "[nova] screensaver launched"
    RunNova(args, true)
end sub

sub RunNova(args as Dynamic, isScreensaver as Boolean)
    screen = CreateObject("roSGScreen")
    port = CreateObject("roMessagePort")
    screen.SetMessagePort(port)
    ' ECP /input events (nova=alert&id=N, nova=youtube ...) only arrive through an roInput object.
    m.input = CreateObject("roInput")
    m.input.SetMessagePort(port)
    scene = screen.CreateScene("MainScene")
    screen.Show()
    scene.setField("launchArgs", args)
    scene.setField("isScreensaver", isScreensaver)

    while true
        msg = wait(0, port)
        msgType = type(msg)
        if msgType = "roSGScreenEvent"
            if msg.isScreenClosed() then return
        else if msgType = "roInputEvent"
            if msg.IsInput()
                info = msg.GetInfo()
                if info <> invalid and scene <> invalid then scene.setField("inputArgs", info)
            end if
        end if
    end while
end sub
