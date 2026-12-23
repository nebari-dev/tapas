"""Purchase requests with approvals: a sample Tapas app.

Alice asks for something; her manager approves, then anyone in the finance
group approves, both on the Activity page in Tapas; then the app writes the
order.
The two AI steps of the full workflow (summarise the request, write the
order) go where the comments say once apps can call the model API.

Run it as a Custom command app with API access "Read and write":

    python3 purchases.py

It uses only the Python standard library. Settings, from the environment:

    MANAGER_ID     Tapas id of the manager who approves first (required)
    FINANCE_GROUP  provider group that approves second (default: finance)
    PORT           set by Tapas
    JAVO_API_URL, JAVO_TOKEN  set by Tapas for apps with API access

The callback Tapas sends is only a nudge: anyone who can open the app could
send the same body, so the app reads the request with its own token before
it acts.
"""

import html
import json
import os
import threading
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

API = (os.environ.get("JAVO_API_URL") or os.environ["JAVO_URL"]).rstrip("/")
TOKEN = os.environ["JAVO_TOKEN"]
MANAGER = os.environ["MANAGER_ID"]
FINANCE = os.environ.get("FINANCE_GROUP", "finance")
CALLBACK = "/approvals/callback"

lock = threading.Lock()
requests = {}  # approval request id -> {"who", "item", "state", "order"}


def api(method, path, body=None):
    """Calls the Tapas API with the app's own token."""
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(API + path, data=data, method=method)
    req.add_header("Authorization", "Bearer " + TOKEN)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=10) as resp:
        return json.load(resp)


def ask(who, item, amount):
    """Steps 1 and 2: Alice asks; the request goes to her manager, then finance."""
    # AI step: summarise the request and check it against the budget here.
    details = f"{item}, {amount}. Requested through the purchases app."
    r = api("POST", "/api/approval-requests", {
        "title": f"{item} for {who['name'] or who['id']}, {amount}"[:200],
        "details": details,
        "requestedBy": who["id"],
        "steps": [
            {"approvers": [{"person": MANAGER}]},
            {"approvers": [{"group": FINANCE}]},
        ],
        "callbackPath": CALLBACK,
    })
    with lock:
        requests[r["id"]] = {"who": who["id"], "item": item, "state": r["state"], "order": ""}
    return r["id"]


def refresh(request_id):
    """Reads the outcome with the app's token and continues the workflow."""
    with lock:
        if request_id not in requests:
            return
    try:
        r = api("GET", "/api/approval-requests/" + urllib.parse.quote(request_id, safe=""))
    except (OSError, ValueError) as e:  # Tapas unreachable or answered an error
        print("could not read request", request_id, e, flush=True)
        return
    with lock:
        mine = requests[request_id]
        mine["state"] = r["state"]
        if r["state"] == "approved" and not mine["order"]:
            # AI step: write the order here.
            mine["order"] = f"Order for {mine['item']}"
            print("order written for request", request_id, flush=True)


def viewer(headers):
    """Who is using the app, as Tapas tells it (percent-encoded values)."""
    def h(name):
        return urllib.parse.unquote(headers.get(name, ""))
    return {"id": h("X-Tapas-Id"), "name": h("X-Tapas-Name")}


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        who = viewer(self.headers)
        with lock:
            mine = [(i, r) for i, r in requests.items() if r["who"] == who["id"]]
        for i, r in mine:
            if r["state"] == "pending":
                refresh(i)  # polling, in case a callback was missed
        with lock:
            rows = "".join(
                f"<li>{html.escape(r['item'])}: {html.escape(r['state'])} {html.escape(r['order'])}</li>"
                for i, r in requests.items() if r["who"] == who["id"]
            )
        page = (
            "<!doctype html><title>Purchases</title><h1>Purchases</h1>"
            '<form method="post" action="request">'
            '<input name="item" placeholder="Laptop" required> '
            '<input name="amount" placeholder="£1,200" required> '
            "<button>Ask for approval</button></form>"
            f"<ul>{rows}</ul>"
        )
        self.send(200, page.encode(), "text/html; charset=utf-8")

    def do_POST(self):
        try:
            length = int(self.headers.get("Content-Length") or 0)
        except ValueError:
            length = 0
        raw = self.rfile.read(max(0, min(length, 64 * 1024)))
        path = urllib.parse.urlsplit(self.path).path
        if path.endswith(CALLBACK):
            try:
                request_id = json.loads(raw).get("id", "")
            except ValueError:
                request_id = ""
            if isinstance(request_id, str) and request_id:
                refresh(request_id)
            self.send(204, b"", "text/plain")
            return
        if path.endswith("/request"):
            who = viewer(self.headers)
            if not who["id"]:
                self.send(403, b"sign in to ask", "text/plain")
                return
            form = urllib.parse.parse_qs(raw.decode(errors="replace"))
            try:
                ask(who, form.get("item", [""])[0][:100], form.get("amount", [""])[0][:30])
            except (OSError, ValueError) as e:
                print("could not ask for approval:", e, flush=True)
                self.send(502, b"Tapas did not take the request; try again", "text/plain")
                return
            self.send_response(303)
            self.send_header("Location", "./")
            self.end_headers()
            return
        self.send(404, b"not found", "text/plain")

    def send(self, status, body, kind):
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    port = int(os.environ.get("PORT", "8000"))
    print("purchases listening on", port, flush=True)
    ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()
