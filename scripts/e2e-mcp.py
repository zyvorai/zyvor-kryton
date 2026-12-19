#!/usr/bin/env python3
# Copyright 2026 Zyvor AI Labs · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
# End-to-end check for docs/MCP.md: drives `krytonctl mcp serve --allow-write --allow-destructive`
# over stdio against a running krytond (demo provider, apikey mode, throwaway key):
#   KRYTON_URL=http://127.0.0.1:18080 KRYTON_TOKEN=... scripts/e2e-mcp.py krytonctl mcp serve --allow-write --allow-destructive
"""Scripted MCP client: drives `krytonctl mcp serve` over stdio against a live krytond."""
import json, subprocess, sys, os

cmd = sys.argv[1:]
p = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=open(os.environ.get("MCP_STDERR", "/dev/null"), "w"), text=True)
n = 0
def send(method, params=None, notify=False):
    global n
    msg = {"jsonrpc": "2.0", "method": method}
    if params is not None: msg["params"] = params
    if not notify:
        n += 1; msg["id"] = n
    p.stdin.write(json.dumps(msg) + "\n"); p.stdin.flush()
    if notify: return None
    line = p.stdout.readline()
    return json.loads(line)
def tool(_tool, **args):
    r = send("tools/call", {"name": _tool, "arguments": args})
    if "error" in r: return True, r["error"]
    res = r["result"]
    txt = res["content"][0]["text"]
    try: txt = json.loads(txt)
    except Exception: pass
    return res["isError"], txt
def show(label, r):
    err, v = r
    s = json.dumps(v) if not isinstance(v, str) else v
    print(("ERR " if err else "OK  ") + label + ": " + (s[:260] + ("..." if len(s) > 260 else "")))
    return v

r = send("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "e2e-script", "version": "1"}})
print("initialize:", r["result"]["protocolVersion"], r["result"]["serverInfo"])
send("notifications/initialized", notify=True)
tools = send("tools/list")["result"]["tools"]
print("tools:", len(tools), sorted(t["name"] for t in tools))
si = show("session_info", tool("session_info"))
tpl = show("list_templates linux", tool("list_templates", os="linux"))
show("list_templates windows (ids)", (False, [t["id"] for t in tool("list_templates", os="windows")[1]["templates"]]))
show("quota_status", tool("quota_status"))
v = show("create windows", tool("create_machine", name="e2e-win", template="windows-11-enterprise", os="windows", labels={"purpose": "e2e"}))
wid = v["id"]
v2 = show("create windows again (retry => replay)", tool("create_machine", name="e2e-win", template="windows-11-enterprise", os="windows", labels={"purpose": "e2e"}))
show("create linux w/o key", tool("create_machine", name="e2e-lin", template="ubuntu-24.04"))
lin = show("create linux", tool("create_machine", name="e2e-lin", template="ubuntu-24.04", ssh_authorized_keys=["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAItestkeyonly e2e@test"]))
show("create too big (cpu 64)", tool("create_machine", name="big", template="windows-11-enterprise", cpu=64))
show("list_machines created-by=mcp", tool("list_machines", selector="created-by=mcp"))
show("machine_ready", tool("machine_ready", machine="e2e-win"))
show("get_rdp", tool("get_rdp", machine="e2e-win"))
show("stop", tool("stop_machine", machine="e2e-win"))
show("start", tool("start_machine", machine="e2e-win"))
snap = show("snapshot_create", tool("snapshot_create", machine="e2e-win", name="before-change"))
sl = show("snapshot_list", tool("snapshot_list", machine="e2e-win"))
items = sl.get("items") if isinstance(sl, dict) else sl
sid = items[0]["id"] if items else None
if sid:
    show("snapshot_restore wrong confirm", tool("snapshot_restore", machine="e2e-win", snapshot=sid, confirm="nope"))
    show("snapshot_restore", tool("snapshot_restore", machine="e2e-win", snapshot=sid, confirm="e2e-win"))
show("events_recent", tool("events_recent", type="io.kryton.machine.*", limit=5))
show("fleet_summary", tool("fleet_summary"))
show("bulk dry-run delete", tool("bulk_action", action="delete", selector="purpose=e2e"))
show("delete w/o confirm", tool("delete_machine", machine="e2e-win", confirm="wrong"))
show("delete dry_run", tool("delete_machine", machine="e2e-win", confirm="e2e-win", dry_run=True))
show("delete", tool("delete_machine", machine="e2e-win", confirm="e2e-win"))
show("bulk delete real, no confirm_count", tool("bulk_action", action="delete", selector="created-by=mcp", dry_run=False))
show("bulk delete real", tool("bulk_action", action="delete", selector="created-by=mcp", dry_run=False, confirm_count=1))
show("list_machines after", tool("list_machines"))
res = send("resources/list")["result"]["resources"]; print("resources:", [r["uri"] for r in res])
rd = send("resources/read", {"uri": "kryton://catalog"})["result"]["contents"][0]["text"]; print("catalog bytes:", len(rd))
print("prompts:", [x["name"] for x in send("prompts/list")["result"]["prompts"]])
p.stdin.close(); p.wait(timeout=10)
print("exit", p.returncode)
