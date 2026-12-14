#!/usr/bin/env python3
"""Reference chat agent for agentctl (standard library only).

Loops: wait for an operator message (recv), compute an answer, send it back.
The server remembers which messages it already delivered to this agent, so a
restart does not replay old ones (a message is delivered at most once: if the
agent dies while answering, that message is not offered again).
Run it as the agent's command:

    agentctl agent create echo-bot -- python3 examples/chat/python/agent.py
    agentctl agent start echo-bot
    agentctl chat echo-bot -m hello --wait 10s

It reads AGENTCTL_CONTROL_URL (unix:///path/control.sock) and the token from
$AGENTCTL_AGENT_TOKEN_FILE (else $AGENTCTL_CREDENTIALS_DIR/control-token), falling back to AGENTCTL_AGENT_TOKEN.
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
    # read on every call: the file changes when the operator rotates the token
    path = os.environ.get("AGENTCTL_AGENT_TOKEN_FILE")
    d = os.environ.get("AGENTCTL_CREDENTIALS_DIR")
    if not path and d:
        path = os.path.join(d, "control-token")
    if path:
        try:
            with open(path) as f:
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


def reply(text):
    """Send text to the operator; returns the error text, or None."""
    r = call({"type": "send", "text": text}, 10)
    return None if r.get("ok") else r.get("error", "error")


def main():
    after = ""  # empty: resume from what the server already delivered
    while True:
        try:
            r = call({"type": "recv", "after": after, "wait": "25s"}, 35)
            if not r.get("ok"):
                if r.get("error") == "unauthorized":
                    sys.exit("unauthorized: the token is wrong or was revoked")
                raise RuntimeError(r.get("error", "error"))
            for m in r.get("messages", []):
                try:
                    text = answer(m["text"])
                    err = reply(text) if text else None
                except (OSError, ValueError) as e:  # serve restarting: log and go on
                    err = str(e)
                except Exception as e:  # a bug in answer() must not end the agent
                    err = "answer() failed: %s" % e
                if err:
                    print("chat: could not reply to message %s: %s" % (m["id"], err), file=sys.stderr)
                after = m["id"]  # advance only once the message has been handled
        except (OSError, RuntimeError, ValueError) as e:
            # serve not running yet, or restarting: try again shortly
            print("chat: %s" % e, file=sys.stderr)
            time.sleep(2)


if __name__ == "__main__":
    main()
