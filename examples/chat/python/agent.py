#!/usr/bin/env python3
"""Reference chat agent for agentctl (standard library only).

Loops: wait for an operator message (recv), compute an answer, send it back.
Run it as the agent's command:

    agentctl agent create echo-bot -- python3 examples/chat/python/agent.py
    agentctl agent start echo-bot
    agentctl chat echo-bot -m hello --wait 10s

It reads AGENTCTL_CONTROL_URL (unix:///path/control.sock) and the token from
$AGENTCTL_CREDENTIALS_DIR/control-token, falling back to AGENTCTL_AGENT_TOKEN.
Replace answer() with your own logic.
"""
import json
import os
import socket
import sys
import time


def answer(text):
    return "echo: " + text


def token():
    d = os.environ.get("AGENTCTL_CREDENTIALS_DIR")
    if d:
        try:
            with open(os.path.join(d, "control-token")) as f:
                t = f.read().strip()
                if t:
                    return t
        except OSError:
            pass
    return os.environ.get("AGENTCTL_AGENT_TOKEN", "")


def call(req, timeout):
    """One request, one response, over the Unix socket."""
    url = os.environ.get("AGENTCTL_CONTROL_URL", "")
    if not url.startswith("unix://"):
        raise RuntimeError("AGENTCTL_CONTROL_URL is not set to a unix:// URL")
    req = dict(req, token=token())
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(timeout)
    try:
        s.connect(url[len("unix://"):])
        s.sendall((json.dumps(req) + "\n").encode())
        buf = b""
        while not buf.endswith(b"\n"):
            chunk = s.recv(65536)
            if not chunk:
                break
            buf += chunk
        return json.loads(buf)
    finally:
        s.close()


def main():
    after = ""
    while True:
        try:
            r = call({"type": "recv", "after": after, "wait": "25s"}, 35)
            if not r.get("ok"):
                if r.get("error") == "unauthorized":
                    sys.exit("unauthorized: the token is wrong or was revoked")
                raise RuntimeError(r.get("error", "error"))
            for m in r.get("messages", []):
                after = m["id"]
                reply = answer(m["text"])
                if reply:
                    call({"type": "send", "text": reply}, 10)
        except (OSError, RuntimeError, ValueError) as e:
            # serve not running yet, or restarting: try again shortly
            print("chat: %s" % e, file=sys.stderr)
            time.sleep(2)


if __name__ == "__main__":
    main()
