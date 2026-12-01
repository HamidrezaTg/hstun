#!/usr/bin/env python3
"""Smoke test of the PTunnel desktop core library (ptunnel-core.dll on Windows,
libptunnel-core.so on Linux) as the app uses it: load it with ctypes, start the
proxy mode against a throwaway local exit (desktop/smokeexit), fetch a local
page through the SOCKS5 and the HTTP proxy, read the stats and the log, stop.

  go build -buildmode=c-shared -o ptunnel-core.dll ./desktop/cdll
  go build -o smokeexit.exe ./desktop/smokeexit
  python scripts/desktop-smoke.py ptunnel-core.dll smokeexit.exe
"""
import ctypes
import json
import os
import socket
import struct
import subprocess
import sys
import tempfile
import time
import urllib.request


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def main():
    if len(sys.argv) != 3:
        sys.exit("usage: desktop-smoke.py LIBRARY SMOKEEXIT")
    lib = ctypes.CDLL(os.path.abspath(sys.argv[1]))
    for name in ("ptn_version", "ptn_start", "ptn_stats", "ptn_log_poll", "ptn_parse_pair", "ptn_exit_ip", "ptn_sysproxy_restore"):
        getattr(lib, name).restype = ctypes.c_void_p
    lib.ptn_start.argtypes = [ctypes.c_char_p]
    lib.ptn_parse_pair.argtypes = [ctypes.c_char_p]
    lib.ptn_free.argtypes = [ctypes.c_void_p]
    lib.ptn_running.restype = ctypes.c_int

    def s(p):
        v = ctypes.cast(p, ctypes.c_char_p).value.decode()
        lib.ptn_free(p)
        return v

    print("core", s(lib.ptn_version()))
    d = tempfile.mkdtemp()
    ex = subprocess.Popen([sys.argv[2], "-dir", d])
    try:
        for _ in range(100):
            if os.path.exists(os.path.join(d, "origin")):
                break
            time.sleep(0.1)
        code = open(os.path.join(d, "code")).read().strip()
        origin = open(os.path.join(d, "origin")).read().strip()
        info = json.loads(s(lib.ptn_parse_pair(code.encode())))
        assert info.get("has_secret") is True, info
        bad = json.loads(s(lib.ptn_parse_pair(b"nonsense")))
        assert bad.get("error"), bad

        socks_port, http_port = free_port(), free_port()
        prof = {"code": code, "proxy_listen": "127.0.0.1:%d" % socks_port, "http_listen": "127.0.0.1:%d" % http_port}
        err = s(lib.ptn_start(json.dumps(prof).encode()))
        assert err == "", "start: " + err
        assert lib.ptn_running() == 1
        st = {}
        for _ in range(150):
            st = json.loads(s(lib.ptn_stats()))
            if st.get("sessions", 0) > 0:
                break
            time.sleep(0.1)
        assert st.get("sessions", 0) > 0, st

        # through the HTTP proxy (what the system proxy setting points browsers at)
        op = urllib.request.build_opener(urllib.request.ProxyHandler({"http": "http://127.0.0.1:%d" % http_port}))
        body = op.open("http://%s/" % origin, timeout=15).read().decode()
        assert body.strip() == "hstun-desktop-ok", body

        # through SOCKS5 directly
        host, port = origin.rsplit(":", 1)
        c = socket.create_connection(("127.0.0.1", socks_port), timeout=15)
        c.sendall(b"\x05\x01\x00")
        assert c.recv(2) == b"\x05\x00"
        c.sendall(b"\x05\x01\x00\x01" + socket.inet_aton(host) + struct.pack(">H", int(port)))
        rep = c.recv(10)
        assert rep[1] == 0, rep
        c.sendall(b"GET / HTTP/1.0\r\nHost: x\r\n\r\n")
        data = b""
        while True:
            b = c.recv(4096)
            if not b:
                break
            data += b
        c.close()
        assert b"hstun-desktop-ok" in data, data

        st = json.loads(s(lib.ptn_stats()))
        assert st.get("streams", 0) >= 2, st
        log = json.loads(s(lib.ptn_log_poll()))
        assert any("tunnel started" in l for l in log), log
        # nothing of ours to restore: must succeed and change nothing
        assert s(lib.ptn_sysproxy_restore()) == ""
        lib.ptn_stop()
        assert lib.ptn_running() == 0
        print("desktop core smoke test passed:", json.dumps(st))
    finally:
        ex.kill()
        ex.wait()


if __name__ == "__main__":
    main()
