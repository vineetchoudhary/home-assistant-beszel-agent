"""Web interface checks used by test-bridge-e2e.py's disposable lab."""
import copy
import json
import secrets
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request

PROXY = r'''
import http.server,urllib.request,urllib.error
class Proxy(http.server.BaseHTTPRequestHandler):
    def handle_request(self):
        routes={'/api/hassio_ingress/bridge-test/':'bridge','/api/hassio_ingress/setup-test/':'setup-bridge'}
        match=next(((prefix,host) for prefix,host in routes.items() if self.path.startswith(prefix)),None)
        if not match: self.send_error(404); return
        prefix,host=match
        headers={k:v for k,v in self.headers.items() if k.lower() not in ('host','content-length','connection','x-forwarded-for','x-ingress-path','x-remote-user-id')}
        headers['X-Ingress-Path']=prefix.rstrip('/')
        headers['X-Remote-User-Id']='isolated-test-admin'
        body=self.rfile.read(int(self.headers.get('Content-Length',0))) if self.command in ('POST','PUT') else None
        req=urllib.request.Request('http://'+host+':8099/'+self.path[len(prefix):],headers=headers,data=body,method=self.command)
        try:
            upstream=urllib.request.urlopen(req,timeout=75)
        except urllib.error.HTTPError as error:
            upstream=error
        data=upstream.read()
        self.send_response(upstream.status)
        for key,value in upstream.headers.items():
            if key.lower() not in ('server','date','content-length','connection','transfer-encoding'): self.send_header(key,value)
        self.send_header('Content-Length',str(len(data)))
        self.end_headers(); self.wfile.write(data)
    do_GET=do_POST=do_PUT=do_HEAD=handle_request
    def log_message(self,*args): pass
http.server.ThreadingHTTPServer(('0.0.0.0',8080),Proxy).serve_forever()
'''


def verify(lab):
    def check(title, condition):
        assert condition, title
        lab.checks.append(title)
        print("PASS " + title, flush=True)

    (lab.directory / "ingress-proxy.py").write_text(PROXY)
    proxy = lab.tag + "-ingress"
    if proxy not in lab.containers:
        lab.containers.append(proxy)
        lab.docker("run", "-d", "--name", proxy, "--network", lab.tag,
                   "-p", "127.0.0.1::8080", "--entrypoint", "python", "-v",
                   f"{lab.directory}:/lab:ro", "ghcr.io/home-assistant/home-assistant:2026.10.1",
                   "/lab/ingress-proxy.py")
    lab.ingress_peer = lab.docker("inspect", proxy, "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
    lab.stop_bridge()
    lab.start_bridge()
    lab.bridge_url = "http://127.0.0.1:" + lab.port(proxy, "8080/tcp") + "/api/hassio_ingress/bridge-test/"
    base = lab.bridge_url

    def request(path, payload=None, method=None, token=None, endpoint=None):
        headers = {"Content-Type": "application/json"}
        if token:
            headers["X-CSRF-Token"] = token
        req = urllib.request.Request((endpoint or base) + path,
                                     data=json.dumps(payload).encode() if payload is not None else None,
                                     method=method, headers=headers)
        try:
            response = urllib.request.urlopen(req, timeout=85)
        except urllib.error.HTTPError as error:
            response = error
        data = response.read()
        return response.status, json.loads(data) if response.headers.get_content_type() == "application/json" else data

    lab.wait("web interface available through dynamic ingress prefix", lambda: request("api/session")[0] == 200)
    session = request("api/session")[1]
    token = session["csrf"]
    check("ingress-relative embedded assets load", all(request(path)[0] == 200 for path in ("", "app.js", "app.css")))
    current = request("api/settings")[1]
    check("imported credentials are never returned by web settings", current["hub_password_set"] and current["config"]["hub_password"] == "" and current["config"]["mqtt_password"] == "")
    revision = current["revision"]
    check("web settings reject missing CSRF protection", request("api/settings", {"revision":revision,"config":current["config"]}, "PUT")[0] == 403)
    direct = lab.docker("exec", lab.client, "python", "-c",
                        "import urllib.request,urllib.error\n"
                        "r=urllib.request.Request('http://bridge:8099/api/settings',headers={'X-Forwarded-For':'172.30.32.2','X-Ingress-Path':'/fake'})\n"
                        "try: print(urllib.request.urlopen(r).status)\n"
                        "except urllib.error.HTTPError as e: print(e.code)\n")
    check("direct access and spoofed ingress headers are rejected", direct == "403")

    # Supervisor options must not silently replace edits made through the UI.
    (lab.bridge_dir / "options.json").write_text("{}")
    lab.docker("restart",lab.bridge)
    lab.wait("managed settings survive Supervisor options rewrite", lambda: request("api/settings")[1].get("revision") == revision)
    current = request("api/settings")[1]
    original = copy.deepcopy(current["config"])

    def apply(config):
        nonlocal current
        status, result = request("api/settings", {"revision":current["revision"],"config":config}, "PUT", token)
        # The token changes when the Bridge is restarted, just as the browser
        # reloads its session on a new app start.
        if status == 403:
            raise AssertionError("stale web session")
        assert status == 200, "web settings apply failed: " + result.get("error", "unknown")
        current = result
        return result

    token = request("api/session")[1]["csrf"]
    tested = request("api/test", {"revision":current["revision"],"config":current["config"]}, "POST", token)
    check("unsaved connection test reaches real Hub and MQTT without publication", tested[0] == 200 and all(result["ok"] for result in tested[1].values()))
    container_id = lab.docker("inspect",lab.bridge,"--format","{{.Id}}")
    (lab.directory / "proxy-fault.json").write_text(json.dumps({"expanded":True}))
    config = copy.deepcopy(original)
    config.update(profile="full", group_entities=False, grouping={"smart":False,"containers":False,"services":False},component_filters={},system_rules={},poll_interval=16 if original["poll_interval"] == 15 else 15)
    apply(config)
    lab.wait("web-applied full profile syncs real entities", lambda: any(s["entities"] for s in request("api/state")[1]["systems"]))
    lab.wait("full profile publishes SMART before filtering", lambda: lab.entity(lab.component_key("smart","smt000000000001","status")) is not None)
    stale_status = request("api/settings", {"revision":revision,"config":config}, "PUT", token)[0]
    check("stale browser writes cannot overwrite newer settings", stale_status == 409)
    # A selection change needs no new MQTT session. Watch the retained Bridge
    # and Hub availability on the real broker while it is applied.
    watcher = subprocess.Popen(["docker","exec",lab.broker,"mosquitto_sub","-v","-W","8",
                                "-t","beszel_bridge/+/availability","-t","beszel_bridge/+/hub/availability"],
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    time.sleep(1)
    config["profile"] = "essentials"
    apply(config)
    smart_key = lab.component_key("smart","smt000000000001","status")
    lab.wait("Essentials removes excluded discovery through live apply", lambda: lab.entity(smart_key) is None)
    availability = watcher.communicate(timeout=30)[0]
    steady = availability.count("online") >= 2 and "offline" not in availability
    if not steady:
        print("Availability while settings changed:\n" + availability, flush=True)
    check("live settings keep the MQTT session and entity availability", steady)
    def reason(key, code):
        return any(e["key"] == key and e["code"] == code for s in request("api/state")[1]["systems"] for e in s["entities"])
    lab.wait("web readings explain profile exclusion", lambda: reason(smart_key,"profile_filtered"))
    config["system_rules"] = {lab.system_id:{"profile":"storage","grouping":{"smart":True},"excluded_components":["filesystems:data"]}}
    apply(config)
    lab.wait("system Storage override restores its SMART status entity", lambda: lab.entity(smart_key) is not None)
    disk_key = lab.component_key("filesystems","data","usage")
    lab.wait("exact component filter removes only selected discovery", lambda: lab.entity(disk_key) is None and lab.entity("filesystems_combined_usage") is not None)
    lab.wait("web readings explain component exclusion", lambda: reason(disk_key,"component_filtered"))
    check("live settings do not restart the app container", lab.docker("inspect",lab.bridge,"--format","{{.Id}}") == container_id)
    check("blank password keeps private stored credentials", request("api/settings")[1]["hub_password_set"])
    diag = json.dumps(request("api/diagnostics")[1])
    check("downloaded diagnostics omit private names and identifiers", lab.system_id not in diag and original["hub_url"] not in diag and original["hub_email"] not in diag)
    status,_ = request("api/maintenance",{"revision":current["revision"],"action":"pause"},"POST",token)
    check("pause persists without stopping the interface", status == 200 and request("api/state")[1]["paused"])
    current = request("api/settings")[1]
    # Keep a full, healthy interface for browser inspection and screenshots.
    config.update(profile="full",system_rules={},component_filters={},poll_interval=original["poll_interval"])
    apply(config)
    check("saving settings preserves an intentional pause",request("api/state")[1]["paused"])
    status,_ = request("api/maintenance",{"revision":current["revision"],"action":"resume"},"POST",token)
    check("explicit resume is accepted",status == 200)
    current = request("api/settings")[1]
    lab.wait("explicit resume restores current readings",lambda: bool(request("api/state")[1]["health"].get("last_sync")))

    # Exercise the web cleanup path against real discovery, including an
    # unrelated retained topic that must survive the ownership-scoped cleanup.
    lab.docker("exec",lab.broker,"mosquitto_pub","-t","bridge-web-test/unrelated","-m","preserved","-r")
    status,_ = request("api/maintenance",{"revision":current["revision"],"action":"cleanup"},"POST",token)
    check("web cleanup removes discovery and persists pause",status == 200 and request("api/state")[1]["paused"])
    lab.wait("web cleanup removes owned entities in Home Assistant",lambda: len(lab.snapshot()["entities"]) == 0)
    check("web cleanup preserves unrelated retained MQTT topics",lab.docker("exec",lab.broker,"mosquitto_sub","-t","bridge-web-test/unrelated","-C","1","-W","5") == "preserved")
    lab.docker("exec",lab.broker,"mosquitto_pub","-t","bridge-web-test/unrelated","-n","-r")
    current = request("api/settings")[1]
    status,_ = request("api/maintenance",{"revision":current["revision"],"action":"resume"},"POST",token)
    check("resume after cleanup starts rediscovery",status == 200)
    lab.wait("resume after cleanup restores the same source entity identities",lambda: lab.entity(smart_key) is not None)

    setup_name = lab.tag + "-setup-bridge"
    if setup_name in lab.containers:
        lab.docker("rm","-fv",setup_name)
        lab.containers.remove(setup_name)
    setup_dir = lab.directory / ("web-setup-" + secrets.token_hex(3))
    setup_dir.mkdir()
    lab.start("setup-bridge",lab.args.image,"--network-alias","setup-bridge","-e","BESZEL_BRIDGE_INGRESS_PEER="+lab.ingress_peer,"-v",f"{setup_dir}:/data")
    setup_url = base.replace("bridge-test/","setup-test/")
    lab.wait("fresh installation opens web setup with no configured connections",lambda: request("api/state",endpoint=setup_url)[0] == 200)
    setup_state = request("api/state",endpoint=setup_url)[1]
    check("unconfigured Bridge remains alive with setup required", not setup_state["configured"] and setup_state["health"]["alive"])
    check("new installations start with Essentials", request("api/settings",endpoint=setup_url)[1]["config"]["profile"] == "essentials")
    lab.wait("full web workspace restored after live profile changes",lambda: reason(smart_key,"available"))
    print("Bridge browser URL: " + base, flush=True)


if __name__ == "__main__":
    import argparse
    import importlib.util
    from pathlib import Path
    from types import SimpleNamespace
    parser = argparse.ArgumentParser(description="Repeat web checks in an explicitly retained disposable Bridge lab")
    parser.add_argument("--reuse",type=Path,required=True,help="Retained test-bridge-e2e.py JSON report")
    parser.add_argument("--image",default="beszel-bridge-dev:local")
    args = parser.parse_args()
    report = json.loads(args.reuse.read_text())
    retained = report["retained_environment"]
    spec = importlib.util.spec_from_file_location("bridge_lab",Path(__file__).with_name("test-bridge-e2e.py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    # Do not create or close another lab. Reuse only the resources named by the
    # report and authenticate only with its disposable HA test marker.
    lab = module.Lab.__new__(module.Lab)
    lab.args = SimpleNamespace(image=args.image)
    lab.directory = Path(retained["directory"])
    if not lab.directory.name.startswith("beszel-bridge-e2e-"):
        raise RuntimeError("Refusing a directory outside the disposable Bridge lab")
    lab.tag = retained["network"]
    lab.containers = retained["containers"].copy()
    lab.bridge_dir,lab.ha_dir = lab.directory / "bridge",lab.directory / "ha"
    marker = json.loads((lab.ha_dir / "bridge-test-auth.json").read_text())
    lab.namespace,lab.system_id = marker["namespace"],marker["system_id"]
    for attr,suffix in [("bridge","bridge"),("broker","broker"),("ha","ha"),("client","client")]:
        setattr(lab,attr,lab.tag + "-" + suffix)
    lab.ha_url = retained["ha_url"]
    # Retained labs outlive Home Assistant's short access-token lifetime.
    # Refresh only this disposable test account before restarting the Bridge.
    # Older reports lack a refresh token and use the fixed lab login once.
    client_id = marker.get("client_id") or lab.ha_url + "/"
    if marker.get("refresh_token"):
        auth = lab.request(lab.ha_url,"/auth/token",{"grant_type":"refresh_token","client_id":client_id,"refresh_token":marker["refresh_token"]},form=True)
    else:
        flow = lab.request(lab.ha_url,"/auth/login_flow",{"client_id":client_id,"handler":["homeassistant",None],"redirect_uri":client_id + "?auth_callback=1"})
        result = lab.request(lab.ha_url,"/auth/login_flow/" + flow["flow_id"],{"client_id":client_id,"username":"bridge_lab","password":"bridge-lab-only-password"})
        auth = lab.request(lab.ha_url,"/auth/token",{"grant_type":"authorization_code","client_id":client_id,"code":result["result"]},form=True)
    marker.update(access_token=auth["access_token"],client_id=client_id)
    if auth.get("refresh_token"):
        marker["refresh_token"] = auth["refresh_token"]
    marker_path = lab.ha_dir / "bridge-test-auth.json"
    marker_path.write_text(json.dumps(marker))
    marker_path.chmod(0o600)
    lab.ha_token = auth["access_token"]
    lab.checks = []
    verify(lab)
    report["checks"] = list(dict.fromkeys(report["checks"] + lab.checks))
    report["web_bridge_image_id"] = lab.docker("inspect",lab.bridge,"--format","{{.Image}}")
    report["retained_environment"]["containers"] = lab.containers
    report["retained_environment"]["bridge_url"] = lab.bridge_url
    args.reuse.write_text(json.dumps(report,indent=2) + "\n")
    print(f"PASS {len(lab.checks)} web checks against updated test image",flush=True)
