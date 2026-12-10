package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	comfyPort  = 8188
	comfyDir   = "/workspace/ComfyUI"
	comfyImage = "pytorch/pytorch:2.7.1-cuda12.8-cudnn9-runtime"
)

var kinds = map[string]struct {
	Label string
	VRAM  int
}{"image": {"imagenes", 16}, "video": {"video", 24}, "audio": {"audio y musica", 16}}
var kindOrder = []string{"image", "video", "audio"}

type dl struct{ URL, Dir string }

func hfDirect(spec string) string {
	if strings.HasPrefix(spec, "hf:") {
		p := strings.SplitN(spec[3:], "/", 3)
		if len(p) == 3 {
			return fmt.Sprintf("https://huggingface.co/%s/%s/resolve/main/%s", p[0], p[1], p[2])
		}
	}
	return spec
}

func parseGets(items []string) []dl {
	var out []dl
	for _, it := range items {
		u, d, _ := strings.Cut(it, "=")
		d = strings.TrimSpace(d)
		if d == "" {
			d = "checkpoints"
		}
		out = append(out, dl{hfDirect(strings.TrimSpace(u)), d})
	}
	return out
}

func workflowModels(src string) ([]dl, error) {
	var raw []byte
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		r, err := httpc.Get(src)
		if err != nil {
			return nil, err
		}
		defer r.Body.Close()
		var buf []byte
		buf = make([]byte, 0, 1<<16)
		b := make([]byte, 1<<16)
		for {
			n, e := r.Body.Read(b)
			buf = append(buf, b[:n]...)
			if e != nil {
				break
			}
		}
		raw = buf
	} else {
		var err error
		if raw, err = os.ReadFile(expand(src)); err != nil {
			return nil, err
		}
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	seen := map[dl]bool{}
	var found []dl
	var walk func(x any)
	walk = func(x any) {
		switch v := x.(type) {
		case map[string]any:
			u, ok1 := v["url"].(string)
			d, ok2 := v["directory"].(string)
			_, ok3 := v["name"]
			if ok1 && ok2 && ok3 {
				e := dl{u, d}
				if !seen[e] {
					seen[e] = true
					found = append(found, e)
				}
			}
			for _, c := range v {
				walk(c)
			}
		case []any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	walk(data)
	return found, nil
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func comfyScript(downloads []dl, idleMin int) string {
	var dls []string
	for _, d := range downloads {
		dls = append(dls, fmt.Sprintf("dl %q %q", d.URL, d.Dir))
	}
	dlText := "true"
	if len(dls) > 0 {
		dlText = strings.Join(dls, "\n")
	}
	wd := ""
	if idleMin > 0 {
		wd = strings.ReplaceAll(`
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
`, "@IDLE@", fmt.Sprint(idleMin))
	}
	body := fmt.Sprintf(`#!/bin/bash
export PATH=/opt/conda/bin:$PATH
export DEBIAN_FRONTEND=noninteractive
C=%s
dl() {
  mkdir -p "$C/models/$2" && cd "$C/models/$2" || return
  if [ -n "$HF_TOKEN" ] && echo "$1" | grep -q huggingface.co; then
    wget -nv -nc --content-disposition --header="Authorization: Bearer $HF_TOKEN" "$1"
  else
    wget -nv -nc --content-disposition "$1"
  fi
}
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
%s
cd $C
echo "[rayo] arrancando ComfyUI"
nohup python main.py --listen 127.0.0.1 --port %d > /var/log/comfyui.log 2>&1 &
%s
wait
`, comfyDir, dlText, comfyPort, wd)
	return "cat > /root/rayo-comfy.sh <<'RAYO_EOF'\n" + body + "RAYO_EOF\nnohup bash /root/rayo-comfy.sh > /var/log/llama.log 2>&1 &\n"
}

type getList []string

func (g *getList) String() string     { return strings.Join(*g, ",") }
func (g *getList) Set(v string) error { *g = append(*g, v); return nil }

type comfyOpts struct {
	Kind, Workflow, Image string
	Gets                  []string
	VRAM, Disk, Idle      int
	MaxPrice              float64
	Unverified, Yes, Dry  bool
	NoBrowser             bool
}

func cmdComfy(args []string) {
	fs := flag.NewFlagSet("comfy", flag.ExitOnError)
	o := &comfyOpts{}
	var gets getList
	fs.StringVar(&o.Kind, "kind", "image", "image | video | audio")
	fs.Var(&gets, "get", "modelo: URL[=carpeta] o hf:usuario/repo/ruta[=carpeta] (repetible)")
	fs.StringVar(&o.Workflow, "workflow", "", "workflow .json (archivo o URL)")
	fs.IntVar(&o.VRAM, "vram", 0, "VRAM minima en GB")
	fs.IntVar(&o.Disk, "disk", 120, "disco en GB")
	fs.Float64Var(&o.MaxPrice, "max-price", 0.8, "USD/hora maximo")
	fs.IntVar(&o.Idle, "idle-min", 30, "minutos sin trabajos antes de autodestruirse (0 = nunca)")
	fs.BoolVar(&o.Unverified, "unverified", false, "incluir hosts no verificados")
	fs.StringVar(&o.Image, "image", comfyImage, "imagen Docker base")
	fs.BoolVar(&o.Yes, "y", false, "no pedir confirmacion")
	fs.BoolVar(&o.Dry, "dry-run", false, "solo mostrar oferta")
	fs.BoolVar(&o.NoBrowser, "no-browser", false, "no abrir el navegador")
	parseFlags(fs, args)
	o.Gets = gets
	runComfy(o)
}

func runComfy(o *comfyOpts) {
	if loadState() != nil && !o.Dry {
		die("ya hay una instancia activa. Usa `rayo status` o `rayo down` primero.")
	}
	k, ok := kinds[o.Kind]
	if !ok {
		die("--kind debe ser image, video o audio")
	}
	downloads := parseGets(o.Gets)
	if o.Workflow != "" {
		wm, err := workflowModels(o.Workflow)
		if err != nil {
			die("no pude leer el workflow: %v", err)
		}
		fmt.Printf("workflow: %d modelos declarados, se descargaran en la GPU.\n", len(wm))
		downloads = append(wm, downloads...)
	}
	need := o.VRAM
	if need == 0 {
		need = k.VRAM
	}
	off, err := findOffer(float64(need), o.MaxPrice, !o.Unverified, o.Disk, 0, 12.8, 500)
	if err != nil {
		die("%v", err)
	}
	if off == nil {
		die("no hay ofertas <= $%.2f/h con %d GB de VRAM. Sube --max-price, baja --vram o prueba --unverified.", o.MaxPrice, need)
	}
	fmt.Printf("[vast] %dx %s a $%.2f/h, %d GB de VRAM minimo, %d GB de disco\n", off.NumGPUs, off.GPUName, off.Price, need, o.Disk)
	fmt.Printf("%d descargas de modelos. Con modelos grandes de video espera 10-30 min (tambien se cobran).\n", len(downloads))
	if o.Dry {
		fmt.Println("--dry-run: no se creo nada.")
		return
	}
	if !o.Yes && isTTY() {
		if a := strings.ToLower(strings.TrimSpace(readLine("Crear la GPU y empezar a pagar? [S/n]: ", "", false))); a == "n" || a == "no" {
			fmt.Println("Cancelado, no se gasto nada.")
			return
		}
	}
	id, err := createInstance(off.ID, o.Image, comfyScript(downloads, o.Idle), "rayo-comfy", o.Disk)
	if err != nil {
		die("no se creo la instancia: %v", err)
	}
	st := &State{Provider: "vast", Ref: map[string]any{"id": id}, Model: "ComfyUI (" + o.Kind + ")", App: "comfyui",
		Port: comfyPort, Path: "/system_stats", Price: off.Price, T0: now()}
	saveState(st)
	fmt.Println("instancia creada. Esperando a que arranque...")
	var ep *endpoint
	for i := 0; i < 240; i++ {
		ep = getEndpoint(st)
		if ep != nil && ep.Status == "running" && ep.Host != "" && openTunnel(ep.Host, ep.Port, ep.User, comfyPort) {
			break
		}
		ep = nil
		time.Sleep(5 * time.Second)
	}
	if ep == nil {
		die("la instancia no arranco a tiempo. Revisa `rayo status`; destruyela con `rayo down`.")
	}
	fmt.Printf("tunel abierto -> localhost:%d. Instalando ComfyUI y descargando modelos...\n", comfyPort)
	t, seen := time.Now(), ""
	for !apiReady(comfyPort, "/system_stats") {
		if time.Since(t) > 90*time.Minute {
			die("ComfyUI no respondio. Mira `rayo logs`; destruye con `rayo down` si no lo necesitas.")
		}
		lines := strings.Split(remoteLog(ep, 6), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if l := strings.TrimSpace(lines[i]); l != "" {
				if l != seen {
					seen = l
					d := int(time.Since(t).Seconds())
					fmt.Printf("  [%02d:%02d] %s\n", d/60, d%60, truncateTail(l, 100))
				}
				break
			}
		}
		time.Sleep(10 * time.Second)
	}
	sec, cost := sessionCost(st, 0)
	fmt.Printf("\nListo en %s (ya van ~$%.2f).\n", elapsed(sec), cost)
	u := fmt.Sprintf("http://127.0.0.1:%d", comfyPort)
	fmt.Println("ComfyUI:", u)
	fmt.Println("Plantillas: menu Workflow > Browse Templates. Resultados: `rayo pull`. Al terminar: `rayo down`.")
	if !o.NoBrowser {
		openBrowser(u)
	}
}

func openBrowser(u string) {
	for _, c := range []string{"xdg-open", "open"} {
		if have(c) {
			exec.Command(c, u).Start()
			return
		}
	}
}

func cmdPull(args []string, reopen bool) {
	s := loadState()
	if s == nil || s.App != "comfyui" {
		die("no hay una sesion de ComfyUI activa.")
	}
	ep := getEndpoint(s)
	if ep == nil || ep.Host == "" {
		die("la instancia no esta accesible.")
	}
	if _, err := os.Stat(sockPth); err != nil {
		openTunnel(ep.Host, ep.Port, ep.User, comfyPort)
	}
	dest := filepath.Join(home, "Rayo", "resultados")
	if len(args) > 0 {
		dest = expand(args[0])
	}
	os.MkdirAll(dest, 0o755)
	c := exec.Command("scp", "-r", "-P", ep.Port, "-o", "ControlPath="+sockPth, "-o", "StrictHostKeyChecking=accept-new",
		fmt.Sprintf("%s@%s:%s/output/.", ep.User, ep.Host, comfyDir), dest)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if c.Run() == nil {
		fmt.Println("Resultados copiados a", dest)
	} else {
		fmt.Println("No pude copiar los resultados; revisa que exista la carpeta output en la GPU (`rayo logs`).")
	}
}

func wizardComfy() {
	labels := make([]string, 0, 3)
	for _, k := range kindOrder {
		labels = append(labels, fmt.Sprintf("%s (GPU de ~%d GB)", kinds[k].Label, kinds[k].VRAM))
	}
	i, err := pick("Que vas a generar?", labels, 1, true)
	if err != nil {
		return
	}
	o := &comfyOpts{Kind: kindOrder[i], Disk: 120, MaxPrice: 0.8, Idle: 30, Image: comfyImage}
	fmt.Println("\nPuedes pasar un workflow de ComfyUI (archivo o URL): Rayo descarga en la GPU los modelos que declara.")
	o.Workflow, _ = ask("Workflow (Enter para omitir)", "", true)
	fmt.Println("Modelos extra (URL, o hf:usuario/repo/ruta/archivo=carpeta). Enter vacio para terminar.")
	for {
		g, _ := ask("  modelo", "", true)
		if g == "" {
			break
		}
		o.Gets = append(o.Gets, g)
	}
	if v, _ := ask("\nPrecio maximo por hora en USD", "0.80", true); v != "" {
		fmt.Sscanf(strings.ReplaceAll(v, ",", "."), "%f", &o.MaxPrice)
	}
	runComfy(o)
}

var _ = http.StatusOK
