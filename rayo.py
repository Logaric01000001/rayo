#!/usr/bin/env python3
"""rayo: corre un modelo GGUF en una GPU alquilada y lo conecta a tu agente de codigo.

Uso:
  rayo setup                 configuracion inicial (una vez)
  rayo                       asistente paso a paso
  rayo up <repo-HF>[:quant]  levanta un modelo (ver `rayo up -h`)
  rayo connect <cliente>     configura opencode, hermes u openclaw
  rayo run <cliente>         lanza claude, aider o cualquier comando apuntando a la GPU
  rayo status | logs | down | env | doctor | search
"""
import argparse, json, os, shutil, subprocess, sys, time, urllib.parse, urllib.request, urllib.error

__version__ = "0.2.2"
REPO_URL = "git+https://github.com/Logaric01000001/rayo"
PORT = 8080
ALIAS = "vast-model"                      # nombre fijo del modelo en OpenCode
IMAGE = "ghcr.io/ggml-org/llama.cpp:server-cuda"   # build reciente de llama.cpp (arquitecturas nuevas)
STATE_DIR = os.path.expanduser("~/.local/state/rayo")
STATE = os.path.join(STATE_DIR, "state.json")
SOCK = os.path.join(STATE_DIR, "ssh.sock")
OC_CONFIG = os.path.expanduser("~/.config/opencode/opencode.json")


def die(msg):
    print(f"error: {msg}", file=sys.stderr)
    sys.exit(1)


def _api_key():
    for p in (os.path.expanduser("~/.config/vastai/vast_api_key"), os.path.expanduser("~/.vast_api_key")):
        try:
            return open(p).read().strip()
        except OSError:
            pass
    return os.environ.get("VAST_API_KEY", "")


def vast_api(method, path, timeout=20):
    """Llamada directa a la API de Vast (rapida: no arranca el CLI de Python). None si falla."""
    import urllib.request
    key = _api_key()
    if not key:
        return None
    req = urllib.request.Request("https://console.vast.ai/api/v0" + path, method=method,
                                 headers={"Authorization": f"Bearer {key}", "Accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            body = r.read().decode() or "{}"
            return json.loads(body)
    except Exception:
        return None


def vast(*args, soft=False):
    """Ejecuta `vastai ... --raw` y devuelve el JSON (None si soft y falla)."""
    if not shutil.which("vastai"):
        die("falta el CLI de Vast: pipx install vastai && vastai set api-key TU_KEY")
    r = subprocess.run(["vastai", *args, "--raw"], capture_output=True, text=True)
    if r.returncode != 0:
        if soft:
            return None
        die(f"vastai {' '.join(args[:2])} falló:\n{r.stderr or r.stdout}")
    try:
        return json.loads(r.stdout)
    except json.JSONDecodeError:
        if soft:
            return None
        die(f"respuesta inesperada de vastai:\n{r.stdout[:500]}")


def load_state():
    try:
        with open(STATE) as f:
            return json.load(f)
    except FileNotFoundError:
        return None


def save_state(s):
    os.makedirs(STATE_DIR, exist_ok=True)
    with open(STATE, "w") as f:
        json.dump(s, f)


# ---------- tamaño del modelo ----------
def model_size_gb(repo, quant):
    url = f"https://huggingface.co/api/models/{repo}/tree/main?recursive=true"
    req = urllib.request.Request(url)
    if os.environ.get("HF_TOKEN"):
        req.add_header("Authorization", f"Bearer {os.environ['HF_TOKEN']}")
    try:
        files = json.load(urllib.request.urlopen(req, timeout=30))
    except Exception as e:
        return None, f"no pude leer {repo} en Hugging Face ({e})"
    total = 0
    for f in files:
        p = f.get("path", "")
        if p.lower().endswith(".gguf") and quant.lower() in p.lower() and "mmproj" not in p.lower():
            total += (f.get("lfs") or {}).get("size") or f.get("size", 0)
    if not total:
        return None, f"no encontré archivos .gguf con '{quant}' en {repo} (¿otra cuantización o subcarpeta?)"
    return total / 1e9, None


def needed_vram(size_gb, ctx):
    # peso del modelo + margen + KV cache aprox (cuantizada q8). Es una estimación, no exacta.
    return size_gb * 1.08 + 2 + (ctx / 32768) * 3


# ---------- búsqueda de oferta ----------
def find_offer(need_gb, max_price, verified, disk, ram_gb=0, cuda="12.4", min_net=None):
    """Busca en paralelo con 1, 2 y 4 GPUs y devuelve la más barata. Modelos grandes piden mejor internet."""
    from concurrent.futures import ThreadPoolExecutor
    net = min_net or (500 if need_gb > 15 else 300)

    def one(n):
        q = (f"num_gpus={n} gpu_ram>={int(need_gb / n) + 1} compute_cap>=800 reliability>0.98 "
             f"disk_space>={disk} inet_down>={net} direct_port_count>=2 cuda_max_good>={cuda} rented=False")
        if ram_gb:
            q += f" cpu_ram>={int(ram_gb)}"
        if verified:
            q += " verified=True"
        return vast("search", "offers", q, "-o", "dph_total", soft=True)

    if not shutil.which("vastai"):
        die("falta el CLI de Vast: pipx install vastai && vastai set api-key TU_KEY")
    with ThreadPoolExecutor(3) as ex:
        results = list(ex.map(one, (1, 2, 4)))
    if all(r is None for r in results):
        die("la busqueda en Vast fallo. Revisa tu API key y tu saldo con `rayo doctor`.")
    offers = [o for res in results if res for o in res if o["dph_total"] <= max_price]
    return min(offers, key=lambda o: o["dph_total"], default=None)


# ---------- ssh ----------
def ssh_target(inst):
    ports = (inst.get("ports") or {}).get("22/tcp")
    if inst.get("public_ipaddr") and ports:
        return inst["public_ipaddr"].strip(), ports[0]["HostPort"]
    return inst["ssh_host"], inst["ssh_port"]


def ssh_base(host, port, user="root"):
    return ["ssh", "-S", SOCK, "-p", str(port), f"{user}@{host}"]


def open_tunnel(host, port, user="root", fwd=None):
    fwd = fwd or PORT
    os.makedirs(STATE_DIR, exist_ok=True)
    close_tunnel(host, port)
    cmd = ["ssh", "-M", "-S", SOCK, "-f", "-N", "-p", str(port),
           "-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=/dev/null",
           "-o", "ServerAliveInterval=30", "-o", "ExitOnForwardFailure=yes",
           "-L", f"{fwd}:127.0.0.1:{fwd}", f"{user}@{host}"]
    return subprocess.run(cmd, capture_output=True, text=True).returncode == 0


def close_tunnel(host=None, port=None):
    if os.path.exists(SOCK):
        subprocess.run(["ssh", "-S", SOCK, "-O", "exit", "x"], capture_output=True)
        try:
            os.remove(SOCK)
        except OSError:
            pass


def api_ready(port=None, path="/v1/models"):
    try:
        r = urllib.request.urlopen(f"http://127.0.0.1:{port or PORT}{path}", timeout=3)
        return r.status == 200
    except Exception:
        return False


def remote_log(ep, n=3):
    cmd = (f"tail -n {n} /var/log/llama.log" if ep["log"] == "file"
           else f"docker logs --tail {n} rayo 2>&1")
    r = subprocess.run(ssh_base(ep["host"], ep["port"], ep["user"]) + [cmd],
                       capture_output=True, text=True, timeout=20)
    return r.stdout.strip()


# ---------- OpenCode ----------
LEAN_PROMPT = """You are a coding assistant running in a terminal. You can read and search files, edit them and run commands in the user's project.
Read files before editing them, make small changes, check the result, and say briefly what you did.
Prefer using the tools over guessing. Keep answers short. Reply in the language the user writes in.
The user owns this machine and this project and is responsible for how the output is used.
"""


def write_opencode(display_name, ctx):
    cfg = {}
    if os.path.exists(OC_CONFIG):
        try:
            with open(OC_CONFIG) as f:
                cfg = json.load(f)
        except json.JSONDecodeError:
            print(f"! No pude leer {OC_CONFIG} (¿tiene comentarios?). Agrega esto a mano en 'provider':")
            print(json.dumps({"vast": provider_block(display_name, ctx)}, indent=2))
            return
    cfg.setdefault("$schema", "https://opencode.ai/config.json")
    cfg.setdefault("provider", {})["vast"] = provider_block(display_name, ctx)
    os.makedirs(os.path.dirname(OC_CONFIG), exist_ok=True)
    with open(os.path.join(os.path.dirname(OC_CONFIG), "rayo-prompt.txt"), "w") as f:
        f.write(LEAN_PROMPT)
    cfg.setdefault("agent", {})["rayo"] = {
        "description": "Agente ligero para el modelo de la GPU alquilada", "mode": "primary",
        "model": f"vast/{ALIAS}", "prompt": "{file:./rayo-prompt.txt}"}
    with open(OC_CONFIG, "w") as f:
        json.dump(cfg, f, indent=2)


def provider_block(display_name, ctx):
    return {
        "npm": "@ai-sdk/openai-compatible",
        "name": "GPU Vast",
        "options": {"baseURL": f"http://127.0.0.1:{PORT}/v1"},
        "models": {ALIAS: {"name": display_name, "limit": {"context": ctx, "output": 8192}}},
    }



# ---------- proveedores ----------
def llama_args(repo, quant, ctx, cpu_moe, host):
    moe = " --cpu-moe" if cpu_moe else ""
    return (f"-hf {repo}:{quant} --alias {ALIAS} --host {host} --port {PORT} "
            f"-ngl 99 -c {ctx} -np 1 --jinja -fa on --cache-type-k q8_0 --cache-type-v q8_0 --metrics{moe}")


class Vast:
    """Marketplace de Vast.ai (vía el CLI oficial `vastai`). Soporta autodestrucción por inactividad."""
    name = "vast"
    can_autodestroy = True

    def search(self, need, a, disk, ram):
        offer = find_offer(need, a.max_price, not a.unverified, disk, ram)
        if not offer:
            return None
        return {"id": offer["id"], "price": offer["dph_total"],
                "label": f"{offer['num_gpus']}× {offer['gpu_name']}"}

    def create(self, offer, a, repo, quant, disk):
        serve = f"nohup /app/llama-server {llama_args(repo, quant, a.ctx, a.cpu_moe, '127.0.0.1')} > /var/log/llama.log 2>&1 &\n"
        if a.idle_min > 0:
            serve += WATCHDOG % {"port": PORT, "idle": a.idle_min}
        args = ["create", "instance", str(offer["id"]), "--image", IMAGE, "--disk", str(disk),
                "--ssh", "--direct", "--onstart-cmd", serve]
        if os.environ.get("HF_TOKEN"):
            args += ["--env", f"-e HF_TOKEN={os.environ['HF_TOKEN']}"]
        res = vast(*args)
        if not res.get("new_contract"):
            die(f"no se creó la instancia: {res}")
        return {"id": res["new_contract"]}

    def endpoint(self, inst_ref):
        inst = None
        d = vast_api("GET", f"/instances/{inst_ref['id']}/?owner=me")
        if isinstance(d, dict):
            inst = d.get("instances") if isinstance(d.get("instances"), dict) else (d if d.get("id") else None)
        if not inst:
            inst = vast("show", "instance", str(inst_ref["id"]), soft=True)
        if not inst:
            return None
        ep = {"status": inst.get("actual_status"), "user": "root", "log": "file"}
        if inst.get("ports") or inst.get("ssh_host"):
            ep["host"], ep["port"] = ssh_target(inst)
        return ep

    def destroy(self, inst_ref):
        """True si la instancia ya no existe."""
        iid = str(inst_ref["id"])
        d = vast_api("DELETE", f"/instances/{iid}/")
        if isinstance(d, dict) and d.get("success", True) is not False:
            return True
        vast("destroy", "instance", iid, soft=True)
        d = vast_api("GET", f"/instances/{iid}/")
        return d is None or not (d.get("instances") if isinstance(d, dict) else d)


class SSH:
    """Cualquier máquina con GPU NVIDIA + Docker + nvidia-container-toolkit a la que entres por SSH
    (RunPod, TensorDock, Hyperstack, Lambda, Salad VM, tu propio servidor...). Tú la alquilas/destruyes en
    el panel del proveedor; Rayo instala el servidor, abre el túnel y configura OpenCode."""
    name = "ssh"
    can_autodestroy = False

    def search(self, need, a, disk, ram):
        if not a.ssh:
            die("--provider ssh requiere --ssh usuario@host[:puerto]  (y --price USD/h si quieres ver el gasto)")
        return {"id": "ssh", "price": a.price or 0.0, "label": f"máquina propia {a.ssh}"}

    def _parse(self, a_ssh):
        user, _, rest = a_ssh.rpartition("@")
        host, _, port = rest.partition(":")
        return user or "root", host, int(port or 22)

    def create(self, offer, a, repo, quant, disk):
        user, host, port = self._parse(a.ssh)
        tok = f"-e HF_TOKEN={os.environ['HF_TOKEN']} " if os.environ.get("HF_TOKEN") else ""
        cmd = (f"docker rm -f rayo >/dev/null 2>&1; docker run -d --name rayo --gpus all "
               f"-p 127.0.0.1:{PORT}:{PORT} -v $HOME/.cache/rayo:/root/.cache {tok}{IMAGE} "
               f"{llama_args(repo, quant, a.ctx, a.cpu_moe, '0.0.0.0')}")
        r = subprocess.run(["ssh", "-p", str(port), "-o", "StrictHostKeyChecking=accept-new",
                            f"{user}@{host}", cmd], capture_output=True, text=True)
        if r.returncode != 0:
            die(f"no pude lanzar el contenedor por SSH (¿Docker + GPU instalados?):\n{r.stderr or r.stdout}")
        return {"id": "ssh", "user": user, "host": host, "port": port}

    def endpoint(self, inst_ref):
        return {"status": "running", "user": inst_ref["user"], "host": inst_ref["host"],
                "port": inst_ref["port"], "log": "docker"}

    def destroy(self, inst_ref):
        subprocess.run(["ssh", "-p", str(inst_ref["port"]), f"{inst_ref['user']}@{inst_ref['host']}",
                        "docker rm -f rayo"], capture_output=True)
        print("Contenedor detenido. OJO: destruye/apaga la máquina en el panel de tu proveedor para dejar de pagar.")
        return True


PROVIDERS = {"vast": Vast, "ssh": SSH}



# ---------- clientes (agentes de código) ----------
CLIENTS = ["opencode", "claude", "hermes", "openclaw", "aider"]
BASE = f"http://127.0.0.1:{PORT}"


def client_env(extra_claude=False):
    """Variables para que cualquier cliente OpenAI- o Anthropic-compatible hable con el servidor local."""
    env = {
        "OPENAI_BASE_URL": f"{BASE}/v1", "OPENAI_API_BASE": f"{BASE}/v1",
        "OPENAI_API_KEY": "sk-local", "OPENAI_MODEL": ALIAS,
        # Anthropic Messages API (llama-server lo sirve en /v1/messages); la URL base va SIN /v1
        "ANTHROPIC_BASE_URL": BASE, "ANTHROPIC_AUTH_TOKEN": "sk-local", "ANTHROPIC_MODEL": ALIAS,
        "ANTHROPIC_DEFAULT_OPUS_MODEL": ALIAS, "ANTHROPIC_DEFAULT_SONNET_MODEL": ALIAS,
        "ANTHROPIC_DEFAULT_HAIKU_MODEL": ALIAS, "ANTHROPIC_SMALL_FAST_MODEL": ALIAS,
    }
    if extra_claude:
        env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
    return env


def sh(cmd):
    """Ejecuta un comando de un cliente; si no está instalado, lo imprime para que lo copies."""
    if shutil.which(cmd[0]):
        r = subprocess.run(cmd, capture_output=True, text=True)
        if r.returncode != 0:
            print(f"! `{' '.join(cmd[:3])}...` falló: {(r.stderr or r.stdout).strip()[:200]}")
        return r.returncode == 0
    print("  (no encontré `%s`; ejecuta esto a mano)  %s" % (cmd[0], " ".join(repr(c) if " " in c else c for c in cmd)))
    return False


def apply_client(client, display, ctx):
    if client == "opencode":
        write_opencode(display, ctx)
        print("OpenCode: abre `opencode` y cambia al agente 'rayo' con Tab (usa un prompt corto y deja mas contexto libre).")
    elif client == "hermes":
        for k, v in (("model.provider", "custom"), ("model.base_url", f"{BASE}/v1"), ("model.default", ALIAS),
                     ("model.context_length", str(ctx))):
            sh(["hermes", "config", "set", k, v])
        print("Hermes: ejecuta `hermes`.")
    elif client == "openclaw":
        prov = {"baseUrl": f"{BASE}/v1", "api": "openai-completions", "apiKey": "sk-local",
                "timeoutSeconds": 300,
                "models": [{"id": ALIAS, "name": display, "contextWindow": ctx, "maxTokens": 8192,
                            "compat": {"supportsTools": True, "toolSchemaProfile": "llamacpp"}}]}
        sh(["openclaw", "config", "set", "models.providers.rayo", json.dumps(prov), "--strict-json", "--merge"])
        sh(["openclaw", "config", "set", "agents.defaults.model.primary", f"rayo/{ALIAS}"])
        print("OpenClaw: usa el modelo rayo/%s." % ALIAS)
    elif client in ("claude", "aider"):
        print(f"{client}: no guarda configuración; lánzalo así ->  rayo run {client}")
    else:
        die(f"cliente desconocido: {client}. Opciones: {', '.join(CLIENTS)}")


def cmd_connect(a):
    s = load_state()
    display = (s["model"].split("/")[-1].split(":")[0]) if s else "modelo"
    for c in a.clients:
        apply_client(c, display, (s or {}).get("ctx", 32768))


def cmd_run(a):
    cmd = list(a.cmd)
    if cmd and cmd[0] == "--":
        cmd = cmd[1:]
    if not cmd:
        die("uso: rayo run claude | rayo run aider | rayo run -- <cualquier comando>")
    if cmd[0] == "aider":
        cmd = ["aider", "--model", f"openai/{ALIAS}"] + cmd[1:]
    if not shutil.which(cmd[0]):
        die(f"no encontré `{cmd[0]}` en el PATH")
    if not api_ready():
        print("! la API local no responde (¿`rayo up` terminó y el túnel sigue abierto?)", file=sys.stderr)
    env = {**os.environ, **client_env(extra_claude=(cmd[0] == "claude"))}
    os.execvpe(cmd[0], cmd, env)



# ---------- modo fácil: setup, doctor, search, asistente ----------
import getpass, re
try:
    import readline  # noqa: F401  (habilita flechas, Inicio/Fin e historial en input())
except ImportError:
    pass

QUANT_RE = re.compile(r"(?i)(?<![A-Za-z0-9])((?:UD-)?I?Q\d(?:_[A-Z0-9]+)*|BF16|F16|F32|MXFP4)(?![A-Za-z0-9])")


def hf_get(path):
    req = urllib.request.Request("https://huggingface.co/api/" + path)
    if os.environ.get("HF_TOKEN"):
        req.add_header("Authorization", f"Bearer {os.environ['HF_TOKEN']}")
    return json.load(urllib.request.urlopen(req, timeout=30))


def search_models(text, limit=10):
    q = urllib.parse.quote(text)
    return hf_get(f"models?search={q}&filter=gguf&sort=downloads&direction=-1&limit={limit}")


def list_quants(repo):
    """{cuantización: GB totales} leyendo los .gguf del repo."""
    out = {}
    for f in hf_get(f"models/{repo}/tree/main?recursive=true"):
        p = f.get("path", "")
        if not p.lower().endswith(".gguf") or "mmproj" in p.lower():
            continue
        m = QUANT_RE.search(os.path.basename(p))
        if m:
            size = (f.get("lfs") or {}).get("size") or f.get("size", 0)
            out[m.group(1)] = out.get(m.group(1), 0) + size / 1e9
    return dict(sorted(out.items(), key=lambda kv: kv[1]))


def ask(prompt, default=None, nav=False):
    """Lee una linea. Con nav=True: 'b' devuelve None (volver) y 'q' sale."""
    d = f" [{default}]" if default not in (None, "") else ""
    v = input(f"{prompt}{d}: ").strip()
    if nav and v.lower() in ("q", "salir"):
        print("Hasta luego.")
        sys.exit(0)
    if nav and v.lower() in ("b", "atras", "atrás"):
        return None
    return v or (default if default is not None else "")


def pick(title, options, default=1, nav=True):
    """Menu numerado. Devuelve el indice, o None si el usuario escribe 'b' (volver)."""
    print(f"\n{title}")
    for i, o in enumerate(options, 1):
        print(f"  {i}) {o}")
    if nav:
        print("  (b = volver, q = salir)")
    while True:
        v = ask("Elige un numero", str(default), nav=nav)
        if v is None:
            return None
        if v.isdigit() and 1 <= int(v) <= len(options):
            return int(v) - 1
        print("  (escribe solo el numero)")


def have(cmd):
    return shutil.which(cmd) is not None


def cmd_doctor(a=None, quiet=False):
    """Revisa que todo esté listo y dice qué falta, en palabras simples."""
    ok = True

    def line(good, msg, fix=""):
        nonlocal ok
        ok = ok and good
        if not quiet or not good:
            print(("  [ok]    " if good else "  [falta] ") + msg + (f"\n      -> {fix}" if fix and not good else ""))

    line(have("ssh"), "ssh instalado", "instala OpenSSH (en Arch: sudo pacman -S openssh)")
    line(have("vastai"), "CLI de Vast.ai instalado", "pipx install vastai   (o reinstala rayo con pipx)")
    key = bool(have("vastai") and vast("show", "user", soft=True))
    line(key, "API key de Vast configurada", "ejecuta: rayo setup")
    pub = [p for p in ("id_ed25519.pub", "id_rsa.pub") if os.path.exists(os.path.expanduser(f"~/.ssh/{p}"))]
    line(bool(pub), "clave SSH creada", "ejecuta: rayo setup")
    try:
        urllib.request.urlopen("https://huggingface.co", timeout=8)
        line(True, "conexión a Hugging Face")
    except Exception:
        line(False, "conexión a Hugging Face", "revisa tu internet")
    agents = [c for c in ("opencode", "claude", "hermes", "openclaw", "aider") if have(c)]
    print(f"  - agentes de código detectados: {', '.join(agents) if agents else 'ninguno (instala alguno, p. ej. OpenCode)'}")
    return ok


def cmd_setup(a=None):
    print("\nRayo: configuración inicial (solo una vez)\n")
    if not have("ssh"):
        die("falta `ssh`. Instálalo (Arch: sudo pacman -S openssh) y vuelve a correr `rayo setup`.")
    if not have("vastai"):
        die("falta el CLI de Vast: pipx install vastai   y vuelve a correr `rayo setup`.")
    print("1) Crea una cuenta en https://vast.ai, añade saldo (con $5 alcanza para empezar)")
    print("   y copia tu API key desde tu cuenta (sección de API keys).\n")
    k = getpass.getpass("Pega tu API key de Vast (no se verá al escribir): ").strip()
    if not k:
        die("no pegaste ninguna clave.")
    r = subprocess.run(["vastai", "set", "api-key", k], capture_output=True, text=True)
    if r.returncode != 0:
        die("no pude guardar la clave: " + (r.stderr or r.stdout).strip()[:200])
    keyfile = os.path.expanduser("~/.ssh/id_ed25519")
    if not os.path.exists(keyfile + ".pub") and not os.path.exists(os.path.expanduser("~/.ssh/id_rsa.pub")):
        print("\nCreando tu clave SSH...")
        os.makedirs(os.path.dirname(keyfile), mode=0o700, exist_ok=True)
        subprocess.run(["ssh-keygen", "-t", "ed25519", "-N", "", "-f", keyfile, "-q"], check=False)
    pubpath = keyfile + ".pub" if os.path.exists(keyfile + ".pub") else os.path.expanduser("~/.ssh/id_rsa.pub")
    with open(pubpath) as f:
        pubkey = f.read().strip()
    r = subprocess.run(["vastai", "create", "ssh-key", pubkey], capture_output=True, text=True)
    print("Clave SSH subida a Vast." if r.returncode == 0 else
          "Aviso: no pude subir la clave SSH sola (quizá ya estaba). Si falla el túnel, súbela en tu cuenta de Vast.")
    print("\nRevisando...")
    good = cmd_doctor()
    print("\n" + ("Todo listo. Escribe `rayo` y sigue las preguntas." if good else "Arregla lo marcado con [falta] y corre `rayo doctor`."))


def cmd_search(a):
    try:
        res = search_models(" ".join(a.text))
    except Exception as e:
        die(f"no pude buscar en Hugging Face: {e}")
    if not res:
        die("sin resultados. Prueba con otras palabras (ej. 'qwen abliterated').")
    for r in res:
        print(f"{r['id']:<60} {r.get('downloads', 0):>9,} descargas")
    print("\nUsa:  rayo up <nombre-del-repo>")


def _menu_activo(s):
    i = pick(f"Ya tienes una GPU activa ({s['model']}). Que quieres hacer?",
             ["Ver estado y gasto", "Conectar un agente de codigo", "Apagarla y dejar de pagar", "Salir"], 1, nav=False)
    if i == 0:
        cmd_status(None)
    elif i == 1:
        c = pick("Que agente?", CLIENTS, 1)
        if c is not None:
            cmd_connect(argparse.Namespace(clients=[CLIENTS[c]]))
    elif i == 2:
        cmd_down(None)


# Cada paso devuelve 1 (siguiente), -1 (volver) o 0 (repetir el mismo paso).
def _p_buscar(st):
    text = ask("Que modelo quieres? Escribe palabras para buscar (ej. qwen abliterated)", st.get("text", ""), nav=True)
    if not text:
        return 0
    st["text"] = text
    try:
        st["res"] = search_models(text)
    except Exception as e:
        die(f"no pude buscar en Hugging Face: {e}")
    if not st["res"]:
        print("  Sin resultados, prueba otras palabras.")
        return 0
    return 1


def _p_repo(st):
    i = pick("Resultados (ordenados por popularidad):",
             [f"{r['id']}  ({r.get('downloads', 0):,} descargas)" for r in st["res"]])
    if i is None:
        return -1
    st["repo"] = st["res"][i]["id"]
    st.pop("quants", None)
    return 1


def _p_quant(st):
    if "quants" not in st:
        try:
            st["quants"] = list_quants(st["repo"])
        except Exception as e:
            die(f"no pude leer el repo: {e}")
    allq = st["quants"]
    if not allq:
        print("  Ese repo no tiene archivos .gguf que pueda usar. Elige otro.")
        return -1
    common = {q: gb for q, gb in allq.items() if gb <= 45 and not q.lower().startswith(("f16", "bf16", "f32"))}
    shown = common if common and not st.get("all_quants") else allq
    names = list(shown)
    labels = [f"{q}  ({gb:.1f} GB)" for q, gb in shown.items()]
    if shown is not allq and len(allq) > len(shown):
        labels.append(f"Ver todas las opciones ({len(allq)})")
    default = next((n + 1 for n, q in enumerate(names) if q.upper().endswith("Q4_K_M")),
                   next((n + 1 for n, q in enumerate(names) if q.upper().startswith(("Q4", "IQ4", "UD-Q4"))), 1))
    i = pick("Tamano/calidad (mas grande = mejor calidad pero mas caro). Q4 es un buen equilibrio:", labels, default)
    if i is None:
        return -1
    if i >= len(names):
        st["all_quants"] = True
        return 0
    st["quant"] = names[i]
    return 1


def _p_ctx(st):
    i = pick("Contexto (memoria de la conversacion). Los agentes de codigo necesitan 64k o mas; mas contexto = mas VRAM = mas caro:",
             ["32k (mas barato, se llena rapido con agentes)", "64k (recomendado)", "128k (necesita mas VRAM)"], 2)
    if i is None:
        return -1
    st["ctx"] = (32768, 65536, 131072)[i]
    return 1


def _p_cliente(st):
    c = pick("Con que agente de codigo lo vas a usar?", CLIENTS + ["Todos (opencode, hermes, openclaw)"], 1)
    if c is None:
        return -1
    st["client"] = CLIENTS[c] if c < len(CLIENTS) else "opencode,hermes,openclaw"
    return 1


def _p_precio(st):
    v = ask("\nPrecio maximo por hora en USD", str(st.get("maxp", "0.80")), nav=True)
    if v is None:
        return -1
    try:
        st["maxp"] = float(v.replace(",", "."))
    except ValueError:
        print("  Escribe un numero, por ejemplo 0.80")
        return 0
    return 1


def _p_moe(st):
    if not re.search(r"(?i)moe|a\d+b", st["repo"]):
        st["cpu_moe"] = False
        return 1
    v = ask("Parece un modelo MoE. Ahorrar usando la RAM del servidor? (mas barato, mas lento) s/N", "n", nav=True)
    if v is None:
        return -1
    st["cpu_moe"] = v.lower().startswith("s")
    return 1


def _wizard_comfy():
    k = pick("Que vas a generar?", [f"{v[0]} (GPU de ~{v[1]} GB)" for v in KINDS.values()], 1)
    if k is None:
        return
    kind = list(KINDS)[k]
    print("\nPuedes pasar un workflow de ComfyUI (archivo o URL): Rayo descarga en la GPU los modelos que declara.")
    wf = ask("Workflow (Enter para omitir)", "", nav=True) or None
    gets = []
    print("Modelos extra (URL, o hf:usuario/repo/ruta/archivo=carpeta). Enter vacio para terminar.")
    while True:
        g = ask("  modelo", "", nav=True)
        if not g:
            break
        gets.append(g)
    v = ask("\nPrecio maximo por hora en USD", "0.80", nav=True)
    maxp = float(v.replace(",", ".")) if v else 0.8
    a = argparse.Namespace(kind=kind, get=gets, workflow=wf, vram=None, disk=120, max_price=maxp, idle_min=30,
                           unverified=False, image=COMFY_IMAGE, yes=False, dry_run=False, no_browser=False)
    cmd_comfy(a)


def wizard():
    """Asistente paso a paso. 'b' vuelve al paso anterior, 'q' sale, y las flechas editan la linea."""
    print("\nRayo: corre cualquier modelo en una GPU barata y conectalo a tu agente de codigo\n")
    s = load_state()
    if s:
        return _menu_activo(s)
    if not cmd_doctor(quiet=True):
        print("\nFalta algo para empezar. Corre `rayo setup` y yo te guio.")
        return
    t = pick("Que quieres hacer?", ["Chatear o programar con un modelo de lenguaje (texto)",
                                     "Generar imagenes, video o audio (ComfyUI)"], 1, nav=False)
    if t == 1:
        return _wizard_comfy()
    steps = [_p_buscar, _p_repo, _p_quant, _p_ctx, _p_cliente, _p_precio, _p_moe]
    st, i = {}, 0
    while i < len(steps):
        i = max(0, i + steps[i](st))
    a = argparse.Namespace(model=f"{st['repo']}:{st['quant']}", provider="vast", ssh=None, price=None,
                           client=st["client"], ctx=st["ctx"], max_price=st["maxp"], vram=None, unverified=False,
                           idle_min=20, cpu_moe=st["cpu_moe"], dry_run=False, yes=False)
    cmd_up(a)



# ---------- ComfyUI: imagen, video y audio ----------
COMFY_PORT = 8188
COMFY_DIR = "/workspace/ComfyUI"
COMFY_IMAGE = "pytorch/pytorch:2.7.1-cuda12.8-cudnn9-runtime"
KINDS = {"image": ("imagenes", 16), "video": ("video", 24), "audio": ("audio y musica", 16)}


def hf_url(spec):
    """hf:usuario/repo/ruta/archivo.safetensors -> URL de descarga directa."""
    if spec.startswith("hf:"):
        parts = spec[3:].split("/", 2)
        if len(parts) == 3:
            return f"https://huggingface.co/{parts[0]}/{parts[1]}/resolve/main/{parts[2]}"
    return spec


def parse_gets(items):
    """'URL' o 'URL=carpeta' -> [(url, carpeta)]. Sin carpeta se usa 'checkpoints'."""
    out = []
    for it in items or []:
        url, _, folder = it.partition("=")
        out.append((hf_url(url.strip()), folder.strip() or "checkpoints"))
    return out


def workflow_models(src):
    """Lee un workflow de ComfyUI (archivo o URL) y devuelve los modelos que declara (url, carpeta)."""
    if src.startswith(("http://", "https://")):
        data = json.load(urllib.request.urlopen(src, timeout=30))
    else:
        with open(os.path.expanduser(src)) as f:
            data = json.load(f)
    found = []

    def walk(x):
        if isinstance(x, dict):
            if {"name", "url", "directory"} <= x.keys():
                found.append((x["url"], x["directory"]))
            for v in x.values():
                walk(v)
        elif isinstance(x, list):
            for v in x:
                walk(v)

    walk(data)
    return list(dict.fromkeys(found))


def comfy_script(downloads, idle_min):
    dl = "\n".join(f'dl "{u}" "{d}"' for u, d in downloads) or "true"
    watchdog = r"""
(
  idle=0; loading=0
  while true; do
    sleep 60
    n=$(python3 - <<'PY' 2>/dev/null
import json, urllib.request
q = json.load(urllib.request.urlopen("http://127.0.0.1:8188/queue", timeout=5))
print(len(q.get("queue_running", [])) + len(q.get("queue_pending", [])))
PY
)
    if [ -z "$n" ]; then loading=$((loading+1)); idle=0
    elif [ "$n" = "0" ]; then idle=$((idle+1)); loading=0
    else idle=0; loading=0; fi
    if [ $idle -ge @IDLE@ ] || [ $loading -ge 120 ]; then
      curl -s -X DELETE -H "Authorization: Bearer $CONTAINER_API_KEY" "https://console.vast.ai/api/v0/instances/$CONTAINER_ID/"
      sleep 300
    fi
  done
) > /var/log/watchdog.log 2>&1 &
""".replace("@IDLE@", str(idle_min))
    body = f"""#!/bin/bash
export PATH=/opt/conda/bin:$PATH
export DEBIAN_FRONTEND=noninteractive
C={COMFY_DIR}
dl() {{
  mkdir -p "$C/models/$2" && cd "$C/models/$2" || return
  if [ -n "$HF_TOKEN" ] && echo "$1" | grep -q huggingface.co; then
    wget -nv -nc --content-disposition --header="Authorization: Bearer $HF_TOKEN" "$1"
  else
    wget -nv -nc --content-disposition "$1"
  fi
}}
echo "[rayo] instalando paquetes del sistema"
apt-get update -qq && apt-get install -y -qq git wget curl ffmpeg libgl1 libglib2.0-0 > /dev/null
mkdir -p /workspace && cd /workspace
[ -d ComfyUI ] || git clone -q --depth 1 https://github.com/comfyanonymous/ComfyUI
cd $C
echo "[rayo] instalando ComfyUI"
pip install -q -r requirements.txt
git clone -q --depth 1 https://github.com/ltdrdata/ComfyUI-Manager custom_nodes/ComfyUI-Manager || true
pip install -q -r custom_nodes/ComfyUI-Manager/requirements.txt || true
echo "[rayo] descargando modelos"
{dl}
cd $C
echo "[rayo] arrancando ComfyUI"
nohup python main.py --listen 127.0.0.1 --port {COMFY_PORT} > /var/log/comfyui.log 2>&1 &
{watchdog if idle_min > 0 else ""}
wait
"""
    return ("cat > /root/rayo-comfy.sh <<'RAYO_EOF'\n" + body + "RAYO_EOF\n"
            "nohup bash /root/rayo-comfy.sh > /var/log/llama.log 2>&1 &\n")


def cmd_comfy(a):
    if load_state() and not a.dry_run:
        die("ya hay una instancia activa. Usa `rayo status` o `rayo down` primero.")
    downloads = parse_gets(a.get)
    if a.workflow:
        try:
            wm = workflow_models(a.workflow)
        except Exception as e:
            die(f"no pude leer el workflow: {e}")
        print(f"workflow: {len(wm)} modelos declarados, se descargaran en la GPU.")
        downloads = list(dict.fromkeys(wm + downloads))
    need = a.vram or KINDS[a.kind][1]
    disk = a.disk
    offer = find_offer(need, a.max_price, not a.unverified, disk, cuda="12.8", min_net=500)
    if not offer:
        die(f"no hay ofertas <= ${a.max_price}/h con {need} GB de VRAM. Sube --max-price, baja --vram o prueba --unverified.")
    print(f"[vast] {offer['num_gpus']}x {offer['gpu_name']} a ${offer['dph_total']:.2f}/h, {need} GB de VRAM minimo, {disk} GB de disco")
    print(f"{len(downloads)} descargas de modelos. Con modelos grandes de video espera 10-30 min (tambien se cobran).")
    if a.dry_run:
        print("--dry-run: no se creo nada.")
        return
    if not getattr(a, "yes", False) and sys.stdin.isatty():
        if input("Crear la GPU y empezar a pagar? [S/n]: ").strip().lower() in ("n", "no"):
            print("Cancelado, no se gasto nada.")
            return
    args = ["create", "instance", str(offer["id"]), "--image", a.image, "--disk", str(disk),
            "--ssh", "--direct", "--onstart-cmd", comfy_script(downloads, a.idle_min)]
    if os.environ.get("HF_TOKEN"):
        args += ["--env", f"-e HF_TOKEN={os.environ['HF_TOKEN']}"]
    res = vast(*args)
    if not res.get("new_contract"):
        die(f"no se creo la instancia: {res}")
    ref = {"id": res["new_contract"]}
    save_state({"provider": "vast", "ref": ref, "model": f"ComfyUI ({a.kind})", "app": "comfyui", "port": COMFY_PORT,
                "path": "/system_stats", "ctx": 0, "price": offer["dph_total"], "t0": time.time()})
    print("instancia creada. Esperando a que arranque...")
    prov = Vast()
    ep = None
    for _ in range(240):
        ep = prov.endpoint(ref)
        if ep and ep.get("status") == "running" and ep.get("host") and open_tunnel(ep["host"], ep["port"], ep["user"], COMFY_PORT):
            break
        time.sleep(5)
    else:
        die("la instancia no arranco a tiempo. Revisa `rayo status`; destruyela con `rayo down`.")
    print(f"tunel abierto -> localhost:{COMFY_PORT}. Instalando ComfyUI y descargando modelos...")
    t, seen = time.time(), None
    while time.time() - t < 90 * 60:
        if api_ready(COMFY_PORT, "/system_stats"):
            break
        try:
            lines = [l.strip() for l in remote_log(ep, 6).splitlines() if l.strip()]
            if lines and lines[-1] != seen:
                seen = lines[-1]
                m, sec = divmod(int(time.time() - t), 60)
                print(f"  [{m:02d}:{sec:02d}] {seen[-100:]}")
        except Exception:
            pass
        time.sleep(10)
    else:
        die("ComfyUI no respondio. Mira `rayo logs`; destruye con `rayo down` si no lo necesitas.")
    sec, cost = session_cost(load_state())
    print(f"\nListo en {fmt_elapsed(sec)} (ya van ~${cost:.2f}).")
    url = f"http://127.0.0.1:{COMFY_PORT}"
    print(f"ComfyUI: {url}")
    print("Plantillas: menu Workflow > Browse Templates. Resultados: `rayo pull`. Al terminar: `rayo down`.")
    if not a.no_browser:
        try:
            import webbrowser
            webbrowser.open(url)
        except Exception:
            pass


def cmd_pull(a, reopen=False):
    s = load_state()
    if not s or s.get("app") != "comfyui":
        die("no hay una sesion de ComfyUI activa.")
    ep = PROVIDERS[s["provider"]]().endpoint(s["ref"])
    if not ep or not ep.get("host"):
        die("la instancia no esta accesible.")
    if not os.path.exists(SOCK):
        open_tunnel(ep["host"], ep["port"], ep["user"], s.get("port", COMFY_PORT))
    dest = os.path.expanduser(getattr(a, "dest", None) or "~/Rayo/resultados")
    os.makedirs(dest, exist_ok=True)
    r = subprocess.run(["scp", "-r", "-P", str(ep["port"]), "-o", f"ControlPath={SOCK}", "-o", "StrictHostKeyChecking=accept-new",
                        f"{ep['user']}@{ep['host']}:{COMFY_DIR}/output/.", dest])
    if r.returncode == 0:
        print(f"Resultados copiados a {dest}")
    else:
        print("No pude copiar los resultados; revisa que exista la carpeta output en la GPU (`rayo logs`).")


# ---------- comandos ----------
WATCHDOG = r"""
(
  last=""; idle=0; loading=0
  while true; do
    sleep 60
    cur=$(curl -s localhost:%(port)d/metrics | grep -E '^llamacpp:(prompt_tokens_total|tokens_predicted_total)' | tr '\n' ' ')
    if [ -z "$cur" ]; then loading=$((loading+1)); idle=0
    elif [ "$cur" = "$last" ]; then idle=$((idle+1)); else idle=0; fi
    last="$cur"
    if [ $idle -ge %(idle)d ] || [ $loading -ge 45 ]; then
      curl -s -X DELETE -H "Authorization: Bearer $CONTAINER_API_KEY" \
        "https://console.vast.ai/api/v0/instances/$CONTAINER_ID/"
      sleep 300
    fi
  done
) > /var/log/watchdog.log 2>&1 &
"""


def cmd_up(a):
    if not a.model:
        return wizard()
    prov = PROVIDERS[a.provider]()
    if load_state() and not a.dry_run:
        die("ya hay una instancia activa. Usa `rayo status` o `rayo down` primero.")
    repo, _, quant = a.model.partition(":")
    quant = quant or "Q4_K_M"
    size = None
    if a.vram:
        need = a.vram
    else:
        size, err = model_size_gb(repo, quant)
        if err:
            die(err + "  (puedes forzar con --vram GB)")
        need = needed_vram(size, a.ctx)
        print(f"modelo ~ {size:.1f} GB -> VRAM estimada {need:.0f} GB")
    ram = 0
    if a.cpu_moe:
        if size is None:
            die("--cpu-moe necesita conocer el tamaño del modelo; no lo combines con --vram")
        ram = size * 1.15 + 8
        need = 6 + (a.ctx / 32768) * 3
        print(f"--cpu-moe: expertos en RAM (>={ram:.0f} GB de RAM del host), GPU ~ {need:.0f} GB. "
              "Solo para modelos MoE; es más lento por token.")
    disk = int((size or need) * 1.5) + 30
    offer = prov.search(need, a, disk, ram)
    if not offer:
        die(f"no hay ofertas <= ${a.max_price}/h con {need:.0f} GB de VRAM. Sube --max-price, baja --ctx, "
            "usa otra cuantización o prueba --cpu-moe (si es MoE).")
    print(f"[{prov.name}] {offer['label']} a ${offer['price']:.2f}/h (~ ${offer['price'] * 2:.2f} por 2 h de uso)")
    if a.dry_run:
        print("--dry-run: no se creó nada.")
        return
    if not getattr(a, "yes", False) and sys.stdin.isatty():
        if input("¿Crear la GPU y empezar a pagar? [S/n]: ").strip().lower() in ("n", "no"):
            print("Cancelado, no se gastó nada.")
            return

    ref = prov.create(offer, a, repo, quant, disk)
    save_state({"provider": prov.name, "ref": ref, "model": a.model, "ctx": a.ctx,
                "price": offer["price"], "t0": time.time()})
    print("instancia creada. Esperando a que arranque...")

    ep = None
    for _ in range(240):
        ep = prov.endpoint(ref)
        if ep and ep.get("status") == "running" and ep.get("host") and open_tunnel(ep["host"], ep["port"], ep["user"]):
            break
        time.sleep(5)
    else:
        die("la instancia no arrancó a tiempo. Revisa `rayo status`; destrúyela con `rayo down`.")
    print(f"túnel abierto -> localhost:{PORT}. Descargando/cargando el modelo (puede tardar varios minutos)...")

    t = time.time()
    seen = None
    while time.time() - t < 25 * 60:
        if api_ready():
            break
        try:
            lines = [l.strip() for l in remote_log(ep, 12).splitlines()
                     if l.strip() and "security:" not in l and "CORS" not in l]
            if lines and lines[-1] != seen:
                seen = lines[-1]
                m, sec = divmod(int(time.time() - t), 60)
                print(f"  [{m:02d}:{sec:02d}] {seen[-100:]}")
        except Exception:
            pass
        time.sleep(8)
    else:
        die("el modelo no respondió. Mira `rayo logs` (¿llama.cpp aún no soporta esta arquitectura?).")

    sec, cost = session_cost(load_state())
    print(f"\nListo en {fmt_elapsed(sec)} (ya van ~${cost:.2f}; la descarga del modelo tambien cuenta).")
    for c in a.client.split(","):
        apply_client(c.strip(), repo.split("/")[-1], a.ctx)
    if prov.can_autodestroy and a.idle_min > 0:
        print(f"Cuesta ${offer['price']:.2f}/h. Se autodestruye tras {a.idle_min} min sin uso.")
    else:
        print(f"Cuesta ${offer['price']:.2f}/h. Este proveedor NO se apaga solo: cuando termines, `rayo down` y apaga la máquina.")
    print("Conectar otro cliente:  rayo connect hermes|openclaw|opencode   |   rayo run claude|aider|-- <comando>")


def cmd_env(a):
    for k, v in client_env().items():
        print(f"export {k}={v}")


def fmt_elapsed(sec):
    m = int(sec // 60)
    return f"{m // 60} h {m % 60:02d} min" if m >= 60 else f"{m} min"


def session_cost(s, end=None):
    sec = (end or time.time()) - s["t0"]
    return sec, sec / 3600 * s["price"]


def record_session(s, end=None, exact_end=True):
    sec, cost = session_cost(s, end)
    os.makedirs(STATE_DIR, exist_ok=True)
    path = os.path.join(STATE_DIR, "history.json")
    try:
        with open(path) as f:
            hist = json.load(f)
    except (FileNotFoundError, json.JSONDecodeError):
        hist = []
    hist.append({"fecha": time.strftime("%Y-%m-%d %H:%M", time.localtime(s["t0"])), "modelo": s["model"],
                 "minutos": round(sec / 60), "precio_h": s["price"], "costo": round(cost, 3), "exacto": exact_end})
    with open(path, "w") as f:
        json.dump(hist[-200:], f)


def cmd_history(a):
    try:
        with open(os.path.join(STATE_DIR, "history.json")) as f:
            hist = json.load(f)
    except (FileNotFoundError, json.JSONDecodeError):
        print("sin sesiones registradas todavia.")
        return
    for h in hist[-15:]:
        mark = "" if h.get("exacto", True) else " (maximo: se destruyo sola antes)"
        print(f"{h['fecha']}  {h['minutos']:>4} min  ~${h['costo']:.2f}  {h['modelo']}{mark}")
    print(f"\nTotal estimado en {len(hist)} sesiones: ~${sum(h['costo'] for h in hist):.2f}")
    print("El monto exacto esta en la facturacion de Vast (suma almacenamiento y trafico).")


def cmd_status(a):
    s = load_state()
    if not s:
        print("sin instancia activa.")
        return
    prov = PROVIDERS[s["provider"]]()
    ep = prov.endpoint(s["ref"])
    if not ep or ep.get("status") in (None, "exited"):
        close_tunnel()
        record_session(s, exact_end=False)
        os.remove(STATE)
        sec, cost = session_cost(s)
        print("la instancia ya no existe (se destruyo sola por inactividad o la borraste).")
        print(f"Duro como maximo {fmt_elapsed(sec)}: costo estimado como maximo ~${cost:.2f}.")
        return
    sec, cost = session_cost(s)
    print(f"[{s['provider']}] {s['model']} | {ep.get('status')}")
    print(f"encendida hace {fmt_elapsed(sec)} a ${s['price']:.2f}/h")
    print(f"costo hasta ahora ~${cost:.2f}  (si la apagas ahora, pagas eso)")
    ready = api_ready(s.get("port"), s.get("path", "/v1/models"))
    print("API:", "lista" if ready else "no responde (tunel caido o aun cargando; prueba `rayo reconnect`)")


def cmd_logs(a):
    s = load_state()
    if not s:
        die("sin instancia activa.")
    ep = PROVIDERS[s["provider"]]().endpoint(s["ref"])
    if not ep or not ep.get("host"):
        die("la instancia no esta accesible.")
    print(remote_log(ep, 40))


def cmd_down(a):
    s = load_state()
    if not s:
        close_tunnel()
        print("sin instancia activa (tunel cerrado).")
        return
    if s.get("app") == "comfyui" and sys.stdin.isatty() and not getattr(a, "no_pull", False):
        if input("Traer tus resultados (imagenes, videos, audios) a tu PC antes de destruir la GPU? [S/n]: ").strip().lower() not in ("n", "no"):
            cmd_pull(argparse.Namespace(dest=None), reopen=True)
    close_tunnel()
    end = time.time()
    print("Destruyendo la GPU...", flush=True)
    if not PROVIDERS[s["provider"]]().destroy(s["ref"]):
        die("no pude confirmar que la GPU se destruyo. Sigue cobrando: revisa https://cloud.vast.ai/instances/ y destruyela ahi. (Rayo conserva el estado; reintenta con `rayo down`.)")
    print("GPU destruida.", flush=True)
    record_session(s, end)
    os.remove(STATE)
    sec, cost = session_cost(s, end)
    print("\nResumen de la sesion")
    print(f"  modelo:   {s['model']}")
    print(f"  duracion: {fmt_elapsed(sec)} (cuenta desde que se creo, incluye la descarga del modelo)")
    print(f"  precio:   ${s['price']:.2f}/h")
    print(f"  costo:    ~${cost:.2f}")
    print("Es una estimacion por tiempo. Vast cobra por segundo y suma almacenamiento y trafico; el monto exacto")
    print("esta en su panel de facturacion. `rayo history` muestra tus sesiones y el total.")


def cmd_update(a):
    if not have("pipx"):
        die("actualiza con: pip install --user --upgrade --force-reinstall " + REPO_URL)
    print("Actualizando Rayo desde GitHub...")
    r = subprocess.run(["pipx", "install", "--force", REPO_URL])
    if r.returncode != 0:
        print("Reintentando con una instalacion limpia...")
        subprocess.run(["pipx", "uninstall", "rayo"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        r = subprocess.run(["pipx", "install", REPO_URL])
    if r.returncode != 0:
        die("la actualizacion fallo; revisa tu conexion e intenta de nuevo.")
    print("Listo. Version instalada:")
    subprocess.run(["rayo", "--version"])


def cmd_reconnect(a):
    s = load_state()
    if not s:
        die("no hay GPU activa. Usa `rayo` para crear una.")
    ep = PROVIDERS[s["provider"]]().endpoint(s["ref"])
    if not ep or not ep.get("host"):
        die("la instancia no esta accesible; mira `rayo status`.")
    fwd = s.get("port", PORT)
    if not open_tunnel(ep["host"], ep["port"], ep["user"], fwd):
        die("no pude abrir el tunel SSH.")
    ok = api_ready(fwd, s.get("path", "/v1/models"))
    print(f"tunel abierto en localhost:{fwd}.", "Lista." if ok else "Aun no responde.")


def cmd_uninstall(a):
    if load_state():
        die("tienes una GPU activa. Corre `rayo down` primero para no seguir pagando.")
    if input("Esto borra el estado de Rayo y su entrada en OpenCode, y desinstala el programa. Continuar? [s/N]: ").strip().lower() not in ("s", "si", "y"):
        print("Cancelado.")
        return
    shutil.rmtree(STATE_DIR, ignore_errors=True)
    if os.path.exists(OC_CONFIG):
        try:
            with open(OC_CONFIG) as f:
                cfg = json.load(f)
            cfg.get("agent", {}).pop("rayo", None)
            try:
                os.remove(os.path.join(os.path.dirname(OC_CONFIG), "rayo-prompt.txt"))
            except OSError:
                pass
            if cfg.get("provider", {}).pop("vast", None) is not None:
                with open(OC_CONFIG, "w") as f:
                    json.dump(cfg, f, indent=2)
                print("Quitado el proveedor 'vast' de opencode.json.")
        except (json.JSONDecodeError, OSError):
            print(f"No pude editar {OC_CONFIG}; quita a mano el proveedor 'vast'.")
    print("Pendiente a mano, si lo usaste:")
    print("  - Hermes:   hermes config set model.provider <otro proveedor>")
    print("  - OpenClaw: openclaw config unset models.providers.rayo")
    print("  - Vast:     borra tu API key y tu clave SSH en la cuenta de Vast, y `pipx uninstall vastai` si ya no lo quieres")
    if have("pipx"):
        subprocess.run(["pipx", "uninstall", "rayo"])
    else:
        print("Desinstala el programa con: pip uninstall rayo")


def main():
    try:
        sys.stdout.reconfigure(line_buffering=True)
    except Exception:
        pass
    p = argparse.ArgumentParser(prog="rayo")
    sub = p.add_subparsers(dest="cmd")
    u = sub.add_parser("up")
    u.add_argument("model", nargs="?", help="repo GGUF de Hugging Face, opcional :cuantización (ej. user/modelo-GGUF:Q4_K_M)")
    u.add_argument("--provider", choices=list(PROVIDERS), default="vast",
                   help="vast = automático; ssh = cualquier máquina GPU con Docker que ya tengas")
    u.add_argument("--ssh", help="(provider ssh) usuario@host[:puerto]")
    u.add_argument("--price", type=float, help="(provider ssh) USD/h de tu máquina, solo para estimar gasto")
    u.add_argument("--client", default="opencode",
                   help="cliente(s) a configurar, separados por coma: " + ",".join(CLIENTS))
    u.add_argument("--ctx", type=int, default=65536, help="contexto en tokens (los agentes necesitan 64k o mas)")
    u.add_argument("--max-price", type=float, default=1.0, help="USD/hora máximo")
    u.add_argument("--vram", type=float, help="forzar VRAM total necesaria en GB")
    u.add_argument("--unverified", action="store_true", help="incluir hosts no verificados (más baratos, más riesgo)")
    u.add_argument("--idle-min", type=int, default=20, help="minutos sin uso antes de autodestruirse (0 = nunca)")
    u.add_argument("--cpu-moe", action="store_true", help="modelos MoE: expertos en RAM del host, GPU mucho más barata")
    u.add_argument("-y", "--yes", action="store_true", help="no pedir confirmación")
    u.add_argument("--dry-run", action="store_true", help="solo muestra la oferta y el precio, sin crear nada")
    u.set_defaults(f=cmd_up)
    p.add_argument("--version", action="version", version=f"rayo {__version__}")
    cf = sub.add_parser("comfy", help="ComfyUI en una GPU alquilada: imagen, video y audio")
    cf.add_argument("--kind", choices=list(KINDS), default="image", help="define la VRAM minima (image 16, video 24, audio 16)")
    cf.add_argument("--get", action="append", help="modelo a descargar: URL[=carpeta] o hf:usuario/repo/ruta[=carpeta] (repetible)")
    cf.add_argument("--workflow", help="workflow .json (archivo o URL); se descargan los modelos que declara")
    cf.add_argument("--vram", type=int, help="forzar VRAM minima en GB")
    cf.add_argument("--disk", type=int, default=120, help="disco en GB (los modelos de video pesan mucho)")
    cf.add_argument("--max-price", type=float, default=0.8, help="USD/hora maximo")
    cf.add_argument("--idle-min", type=int, default=30, help="minutos sin trabajos en cola antes de autodestruirse (0 = nunca)")
    cf.add_argument("--unverified", action="store_true")
    cf.add_argument("--image", default=COMFY_IMAGE, help="imagen Docker base con PyTorch+CUDA")
    cf.add_argument("-y", "--yes", action="store_true")
    cf.add_argument("--dry-run", action="store_true")
    cf.add_argument("--no-browser", action="store_true")
    cf.set_defaults(f=cmd_comfy)
    pl = sub.add_parser("pull", help="trae a tu PC los resultados de ComfyUI")
    pl.add_argument("dest", nargs="?", help="carpeta destino (por defecto ~/Rayo/resultados)")
    pl.set_defaults(f=cmd_pull)
    sub.add_parser("history", help="sesiones anteriores y gasto estimado total").set_defaults(f=cmd_history)
    sub.add_parser("update", help="actualiza Rayo a la ultima version").set_defaults(f=cmd_update)
    sub.add_parser("reconnect", help="reabre el tunel SSH de la GPU activa").set_defaults(f=cmd_reconnect)
    sub.add_parser("uninstall", help="limpia la configuracion y desinstala Rayo").set_defaults(f=cmd_uninstall)
    sub.add_parser("setup", help="configuración inicial guiada").set_defaults(f=cmd_setup)
    sub.add_parser("doctor", help="revisa que todo esté listo").set_defaults(f=lambda a: cmd_doctor())
    sr = sub.add_parser("search", help="busca modelos GGUF en Hugging Face")
    sr.add_argument("text", nargs="+")
    sr.set_defaults(f=cmd_search)
    c = sub.add_parser("connect", help="configura un cliente (opencode, hermes, openclaw) para la GPU activa")
    c.add_argument("clients", nargs="+", choices=CLIENTS)
    c.set_defaults(f=cmd_connect)
    r = sub.add_parser("run", help="lanza un cliente (claude, aider o cualquier comando) apuntando a la GPU")
    r.add_argument("cmd", nargs=argparse.REMAINDER)
    r.set_defaults(f=cmd_run)
    for name, f in (("status", cmd_status), ("logs", cmd_logs), ("down", cmd_down), ("env", cmd_env)):
        sub.add_parser(name).set_defaults(f=f)
    a = p.parse_args()
    try:
        if not a.cmd:
            wizard()
        else:
            a.f(a)
    except KeyboardInterrupt:
        print("\nCancelado." + (" Si ya se creó una GPU, corre `rayo down` para no seguir pagando." if load_state() else ""))
        sys.exit(130)
    except EOFError:
        sys.exit(1)


if __name__ == "__main__":
    main()
