# Executed on the release host. Emit only probe names and outcomes.
import email.message
import http.client
import imaplib
import json
import os
import shlex
import smtplib
import socket
import ssl
import stat
import sys
import time
import urllib.parse
import uuid
from http.cookies import SimpleCookie

HOST = "box.urmail.cn"
QA = "/root/.urmail-qa-isolated-creds-20261202.env"


class ProbeFailure(Exception):
    pass


def check(ok, message):
    if not ok:
        raise ProbeFailure(message)


def request(path, method="GET", headers=None, body=None):
    ctx = ssl.create_default_context()
    conn = http.client.HTTPSConnection(HOST, timeout=8, context=ctx)
    conn.sock = ctx.wrap_socket(socket.create_connection(("127.0.0.1", 443), 8), server_hostname=HOST)
    try:
        conn.request(method, path, body, headers or {})
        response = conn.getresponse()
        return response.status, response.getheaders(), response.read(2_000_000)
    finally:
        conn.close()


def local_json(port, path):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=8)
    try:
        conn.request("GET", path)
        reply = conn.getresponse()
        check(reply.status == 200, "health endpoint")
        return json.loads(reply.read(100_000))
    finally:
        conn.close()


def identity():
    keys = {"QA_ADMIN_EMAIL", "QA_ADMIN_PASSWORD", "QA_MBOX_EMAIL", "QA_MBOX_PASSWORD"}
    result = {}
    with os.fdopen(os.open(QA, os.O_RDONLY | os.O_NOFOLLOW)) as src:
        info = os.fstat(src.fileno())
        check(stat.S_ISREG(info.st_mode) and info.st_uid == 0 and info.st_mode & 0o077 == 0 and info.st_size < 16384, "QA file protection")
        for line in src:
            name, _, value = line.strip().partition("=")
            if name in keys:
                parts = shlex.split(value, comments=False)
                check(name not in result and len(parts) == 1 and parts[0], "QA file syntax")
                result[name] = parts[0]
    check(result.keys() == keys, "QA file fields")
    return result


class LocalIMAP(imaplib.IMAP4_SSL):
    def _create_socket(self, timeout=None):
        raw = socket.create_connection(("127.0.0.1", self.port), timeout)
        return self.ssl_context.wrap_socket(raw, server_hostname=self.host)


class LocalSMTP(smtplib.SMTP):
    def _get_socket(self, host, port, timeout):
        return socket.create_connection(("127.0.0.1", port), timeout)


def mail_probe(qa, delivery):
    address = qa["QA_MBOX_EMAIL"]
    with LocalSMTP(HOST, 25, timeout=8) as smtp:
        smtp.ehlo()
        check(smtp.mail(address)[0] == 250, "SMTP envelope sender")
        unknown = "urmail-nonexistent-" + uuid.uuid4().hex + "@" + address.rsplit("@", 1)[1]
        check(500 <= smtp.rcpt(unknown)[0] <= 599, "SMTP refusal of unknown local recipient")
        smtp.rset()
    with LocalIMAP(HOST, 993, timeout=8, ssl_context=ssl.create_default_context()) as imap:
        check(imap.login(address, qa["QA_MBOX_PASSWORD"])[0] == "OK", "isolated IMAPS login")
        check(imap.select("INBOX", readonly=True)[0] == "OK", "isolated IMAPS examine")
        if not delivery:
            return
        marker = uuid.uuid4().hex
        msg = email.message.EmailMessage()
        msg["Message-ID"] = "<" + marker + "@box.urmail.cn>"
        msg["From"] = msg["To"] = address
        msg["Subject"] = "urMail release verification"
        msg.set_content("urMail synthetic probe " + marker)
        with LocalSMTP(HOST, 587, timeout=12) as sender:
            sender.ehlo()
            sender.starttls(context=ssl.create_default_context())
            sender.ehlo()
            sender.login(address, qa["QA_MBOX_PASSWORD"])
            check(not sender.send_message(msg), "SMTP test delivery")
        for _ in range(25):
            status, matches = imap.uid("search", None, "HEADER", "Message-ID", str(msg["Message-ID"]))
            check(status == "OK", "IMAPS search")
            if matches[0]:
                ids = matches[0].split()
                check(len(ids) == 1, "unique synthetic message")
                status, pieces = imap.uid("fetch", ids[0], "(BODY.PEEK[TEXT])")
                check(status == "OK" and any(isinstance(p, tuple) and marker.encode() in p[1] for p in pieces), "synthetic body readback")
                return
            time.sleep(2)
        raise ProbeFailure("IMAPS synthetic delivery timeout")


def panel(qa, baseline):
    origin = "https://" + HOST
    creds = {"email": qa["QA_ADMIN_EMAIL"], "password": qa["QA_ADMIN_PASSWORD"]}
    status, headers, body = request("/api/v1/auth/login", "POST", {"Content-Type": "application/json", "Origin": origin}, json.dumps(creds))
    check(status == 200, "isolated platform login")
    session = json.loads(body)
    token = session.get("token")
    check(token and session.get("is_admin") is True, "isolated platform admin")
    auth = {"Authorization": "Bearer " + token, "X-CSRF-Token": session["csrf_token"], "Origin": origin}
    try:
        cookies = SimpleCookie()
        for k, v in headers:
            if k.lower() == "set-cookie":
                cookies.load(v)
        c = cookies.get("urmail_panel_session")
        check(c and c["httponly"] and c["secure"], "HttpOnly secure browser session")
        cookie = {"Cookie": c.OutputString(attrs=[])}
        if not baseline:
            s, _, b = request("/api/v1/auth/dashboard", headers={**auth, **cookie})
            check(s == 200 and json.loads(b).get("browser_session_ready") is True, "dashboard session readiness")
            s, _, b = request("/dashboard/?__urmail_enter=1", headers={**cookie, "Accept": "text/html", "Sec-Fetch-Mode": "navigate"})
            check(s == 200 and b"grafana" in b.lower() and b"grafanaBootData" in b, "Grafana document")
        s, _, b = request("/dashboard/api/user", headers=cookie)
        check(s == 200 and bool(json.loads(b).get("id")), "authenticated Grafana")
    finally:
        s, _, _ = request("/api/v1/auth/logout", "POST", auth)
        check(s == 200, "isolated platform logout")


def stable_scrapes(series, history, now):
    def labels(row):
        return tuple(sorted((k, v) for k, v in row["metric"].items() if k != "__name__"))
    targets = {labels(s) for s in series}
    check(targets and len(history) == len(targets) and {labels(s) for s in history} == targets, "scrape target continuity")
    for row in history:
        values = row["values"]
        check(values and all(v == "1" for _, v in values), "one-hour scrape health")
        times = [float(t) for t, _ in values]
        # The live urmaild scrape period is 30 seconds. A gap of 50 seconds
        # permits normal scheduling jitter but refuses a missing scrape.
        check(0 <= times[0] - (now - 3600) <= 50 and 0 <= now - times[-1] <= 50 and
              all(0 < b - a <= 50 for a, b in zip(times, times[1:])), "one-hour scrape coverage")


def main(mode):
    baseline = mode == "baseline"
    check(mode in {"baseline", "cutover", "observe"}, "probe mode")
    version = "4f9bc0d0-ver" if baseline else "ba6fbf6c-ver"
    health = local_json(8080, "/api/v1/healthz")
    check(health.get("version") == version and health.get("db") == health.get("status") == "ok" and health.get("workers_held") is False and health.get("quarantined") is False, "application health and version")
    if not baseline:
        s, _, b = request("/dashboard/", headers={"Accept": "text/html", "Sec-Fetch-Mode": "navigate"})
        check(s == 200 and b'id="root"' in b and b"grafanaBootData" not in b, "anonymous dashboard guide")
        s, _, _ = request("/api/v1/auth/dashboard")
        check(s == 401, "anonymous dashboard API")
    for path in ["/dashboard/api/search", "/dashboard/public/build/app.js"]:
        s, _, _ = request(path)
        check(s == 403, "anonymous Grafana denial")
    print("application TLS, version, anonymous authorization: ok", flush=True)
    prom = local_json(9090, "/api/v1/query?" + urllib.parse.urlencode({"query": 'up{job="urmaild"}'}))
    series = prom["data"]["result"]
    check(prom.get("status") == "success" and series and all(x["value"][1] == "1" for x in series), "Prometheus urmaild scrape")
    if mode == "observe":
        now = time.time()
        params = {"query": 'up{job="urmaild"}[1h]', "time": now}
        history = local_json(9090, "/api/v1/query?" + urllib.parse.urlencode(params))["data"]["result"]
        stable_scrapes(series, history, now)
    print("Prometheus urmaild scrape: ok", flush=True)
    qa = identity()
    panel(qa, baseline)
    print("isolated platform login, Grafana and logout: ok", flush=True)
    mail_probe(qa, mode == "cutover")
    print("isolated IMAPS: ok" if mode != "cutover" else "isolated SMTP delivery and IMAPS body readback: ok", flush=True)


if __name__ == "__main__":
    try:
        main(sys.argv[1])
    except Exception as exc:
        # Only locally authored labels are safe to print. Remote responses may
        # contain account, credential or mail data.
        label = str(exc) if type(exc) is ProbeFailure else type(exc).__name__
        print("probe failed:", label, file=sys.stderr)
        sys.exit(1)
