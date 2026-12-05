"""A fake dashboard API for deploy/tests/smoke-lifecycle.sh. Run it with `python3 -I`.

It keeps the items and runs in memory. A run ends at once, completed, and changes the progress of the change as the workflow
would on the forge; the workflow given with --fail-workflow fails instead. POST /items/<item>/pull-request
opens the pull request of the build branch once every task is done; --refuse-pull-request refuses it as the operator would.
POST /_stub/confirm/<item> and POST /_stub/merge/<item> play the two human acts of the cycle. The board places the cards with a port of columnOf (dashboard/src/domain/board.ts);
--check-fixture <board-columns.json> checks that port against the shared fixture and exits.
"""

import argparse
import json
import re
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

COLUMNS = ["idea", "design", "ready", "in-progress", "awaiting-answer", "in-review", "done"]
PREPARED_PROJECT = "prj-1a2b3c4d"
REPOSITORIES = ["gplanchat/Sandbox", "heysusan/susan"]


def is_active(last_run):
    return last_run["kind"] == "launched" or (last_run["kind"] == "listed" and last_run["status"] in ("pending", "running"))


def column_of(status, progress, runs, last_run):
    """Port of columnOf: status, progress (None or the ChangeProgress), number of runs, last run as in the fixture."""
    if status == "ready":
        return "in-progress" if is_active(last_run) else "ready"
    if status != "backlog":
        return status
    p = progress
    designed = is_active(last_run) or (
        p is not None
        and (
            (p["draftingBranch"] or p["accepted"] != "none" or p["archived"] != "none" or p["tasks"] is not None)
            if p["known"]
            else runs > 0
        )
    )
    return "design" if designed else "idea"


def check_fixture(path):
    with open(path, encoding="utf-8") as f:
        cases = json.load(f)
    wrong = [c["name"] for c in cases if column_of(c["status"], c["progress"], c["runs"], c["lastRun"]) != c["column"]]
    for name in wrong:
        print("columnOf port disagrees with the fixture: " + name, file=sys.stderr)
    return 1 if wrong else 0


class State:
    def __init__(self, fail_workflow, refuse_pull_request=False):
        self.fail_workflow = fail_workflow
        self.refuse_pull_request = refuse_pull_request
        self.items = {}
        self.runs = {}
        self.projects = {}

    def status(self, item):
        if item["pr"] == "merged":
            return "done"
        if item["pr"] == "open":
            return "in-review"
        if item["started"]:
            return "in-progress"
        if item["confirmed"]:
            return "ready"
        return "backlog"

    def view(self, item):
        out = {k: item[k] for k in ("id", "type", "title", "description", "priority", "project", "change", "runs", "progress")}
        out.update(status=self.status(item), blocked=False, creator={"kind": "human", "name": "test"})
        # The stored name keeps the case of the forge, as projectChoice stores it; the client is the owner in lower case.
        owner = item["project"].split("/")[0].lower()
        out.update(repository=item["project"], client=owner)
        return out

    def last_run(self, item):
        if not item["runs"]:
            return None
        run = self.runs[item["runs"][-1]]
        return {"id": run["id"], "status": run["status"]}

    def start(self, item, body):
        workflow = body["workflow"]
        run_id = "run-%d" % (len(self.runs) + 1)
        repo = body["project"]
        self.projects.setdefault(repo.lower(), PREPARED_PROJECT)
        failed = workflow == self.fail_workflow
        run = {
            "id": run_id, "workflow": workflow, "project": self.projects[repo.lower()], "workflowReadable": True,
            "status": "failed" if failed else "completed", "startedAt": "2026-11-30T10:00:00Z",
            "finishedAt": "2026-11-30T10:01:00Z", "durationMs": 60000, "inputs": body.get("inputs", {}),
            "steps": [{"name": "clone", "status": "completed", "startedAt": None, "finishedAt": None}],
        }
        if failed:
            run["steps"].append({"name": "agent", "status": "failed", "startedAt": None, "finishedAt": None,
                                 "output": "openspec validate: change not found"})
        self.runs[run_id] = run
        item["runs"].append(run_id)
        if not failed:
            # The forge is read at interval: the first read of the item after the run still shows the old progress.
            item["pending"] = workflow
            item["stale_reads"] = 1
        return run_id

    def settle(self, item):
        """Applies the effect of the last run once the item was read stale once."""
        if item.get("pending") is None:
            return
        if item["stale_reads"] > 0:
            item["stale_reads"] -= 1
            return
        self.apply_effect(item, item.pop("pending"))

    def apply_effect(self, item, workflow):
        p = item["progress"]
        name = workflow.split("/flow-")[-1]
        if name == "propose":
            p.update(draftingBranch=True, tasks={"done": 0, "total": 2})
        elif name == "accept":
            p.update(draftingBranch=False, accepted="main")
        elif name == "apply":
            item["started"] = True
            p["tasks"]["done"] += 1
            p["changeBranch"] = "test/" + item["change"]
        elif name == "archive":
            p["archived"] = "main"


def handler_for(state, log_path):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt, *args):
            with open(log_path, "a", encoding="utf-8") as f:
                f.write("%s %s\n" % (self.command, self.path))

        def send(self, code, body=None):
            data = b"" if body is None else json.dumps(body).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def problem(self, code, name):
            self.send(code, {"type": "about:blank", "title": name, "status": code, "code": name})

        def body(self):
            length = int(self.headers.get("Content-Length") or 0)
            return json.loads(self.rfile.read(length) or b"{}")

        def do_GET(self):
            url = urlparse(self.path)
            query = parse_qs(url.query)
            if url.path == "/healthz":
                return self.send(204)
            if url.path == "/api/repositories":
                owner = query.get("owner", [""])[0].lower()
                repos = [{"fullName": r, "owner": r.split("/")[0], "name": r.split("/")[1], "private": False,
                          "archived": False, "mirror": False, "empty": False, "defaultBranch": "main",
                          "project": state.projects.get(r.lower())}
                         for r in REPOSITORIES if r.split("/")[0] == owner]
                return self.send(200, {"repositories": repos, "total": len(repos), "page": 1, "limit": 500,
                                       "state": "fresh", "refreshedAt": "2026-11-30T10:00:00Z"})
            m = re.fullmatch(r"/api/items/([^/]+)", url.path)
            if m:
                item = state.items.get(m.group(1))
                if item is None:
                    return self.problem(404, "item_not_found")
                view = state.view(item)
                state.settle(item)
                return self.send(200, dict(view, requests=[]))
            m = re.fullmatch(r"/api/runs/([^/]+)", url.path)
            if m:
                run = state.runs.get(m.group(1))
                return self.send(200, run) if run else self.problem(404, "run_not_found")
            if url.path == "/api/board":
                clients = [c.lower() for c in query.get("client", [])]
                cards = {c: [] for c in COLUMNS}
                for item in state.items.values():
                    state.settle(item)
                    view = state.view(item)
                    if clients and view["client"] not in clients:
                        continue
                    last = state.last_run(item)
                    last_run = {"kind": "none"} if last is None else {"kind": "listed", "status": last["status"]}
                    column = column_of(view["status"], item["progress"], len(item["runs"]), last_run)
                    cards[column].append({"item": view, "lastRun": last})
                return self.send(200, {"columns": [{"id": c, "total": len(cards[c]), "cards": cards[c]} for c in COLUMNS],
                                       "clients": []})
            return self.problem(404, "route_not_relayed")

        def do_POST(self):
            url = urlparse(self.path)
            if url.path == "/api/items":
                b = self.body()
                item_id = "item-%d" % (len(state.items) + 1)
                state.items[item_id] = {
                    "id": item_id, "type": b["type"], "title": b["title"], "description": b.get("description", ""),
                    "priority": b["priority"], "project": next((r for r in REPOSITORIES if r.lower() == b["project"].lower()), b["project"]), "change": b.get("change", ""), "runs": [],
                    "confirmed": False, "started": False, "pr": "none",
                    "progress": {"known": True, "reason": None, "draftingBranch": False, "accepted": "none",
                                 "archived": "none", "tasks": None, "draftingBranchUrl": None, "changeBranch": None,
                                 "changeBranchUrl": None},
                }
                return self.send(201, state.view(state.items[item_id]))
            m = re.fullmatch(r"/api/items/([^/]+)/runs", url.path)
            if m:
                item = state.items.get(m.group(1))
                if item is None:
                    return self.problem(404, "item_not_found")
                return self.send(201, {"run_id": state.start(item, self.body())})
            m = re.fullmatch(r"/api/items/([^/]+)/pull-request", url.path)
            if m:
                item = state.items.get(m.group(1))
                if item is None:
                    return self.problem(404, "item_not_found")
                p = item["progress"]
                if p["changeBranch"] is None or p["tasks"] is None or p["tasks"]["done"] != p["tasks"]["total"]:
                    return self.problem(409, "pull_request_not_ready")
                if state.refuse_pull_request:
                    return self.send(502, {"type": "about:blank", "title": "Pull request refused", "status": 502,
                                           "code": "pull_request_refused",
                                           "refusal": {"code": "forge_refused", "title": "Forgejo a répondu 403",
                                                       "hint": "Vérifiez le jeton du Secret nexus-operator-forge."}})
                created = item["pr"] == "none"
                item["pr"] = "open" if created else item["pr"]
                return self.send(201 if created else 200, {"number": 1, "url": "https://forge.example/%s/pulls/1" % item["project"],
                                                           "created": created})
            m = re.fullmatch(r"/_stub/(confirm|merge)/([^/]+)", url.path)
            if m and m.group(2) in state.items:
                item = state.items[m.group(2)]
                if m.group(1) == "confirm":
                    item["confirmed"] = True
                else:
                    item["pr"] = "merged"
                return self.send(204)
            return self.problem(404, "route_not_relayed")

    return Handler


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int)
    parser.add_argument("--log")
    parser.add_argument("--fail-workflow", default="")
    parser.add_argument("--refuse-pull-request", action="store_true")
    parser.add_argument("--check-fixture")
    args = parser.parse_args()
    if args.check_fixture:
        return check_fixture(args.check_fixture)
    server = ThreadingHTTPServer(("127.0.0.1", args.port), handler_for(State(args.fail_workflow, args.refuse_pull_request), args.log))
    server.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
