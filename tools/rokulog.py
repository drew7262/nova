"""Print the Roku BrightScript debug console (telnet 8085) for N seconds.

Usage: python tools/rokulog.py [ip] [seconds]
Run it in one window while installing/launching the channel from another.
"""
import socket, sys, time

ip = sys.argv[1] if len(sys.argv) > 1 else "192.168.0.214"
secs = float(sys.argv[2]) if len(sys.argv) > 2 else 10
s = socket.create_connection((ip, 8085), timeout=5)
s.settimeout(0.5)
end = time.time() + secs
buf = b""
while time.time() < end:
    try:
        chunk = s.recv(65536)
        if not chunk:
            break
        buf += chunk
    except socket.timeout:
        pass
s.close()
sys.stdout.write(buf.decode("utf-8", "replace"))
