package main

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type endpoint struct {
	Status, Host, Port, User, Log string
}

func sshBase(host, port, user string) []string {
	return []string{"-S", sockPth, "-p", port, user + "@" + host}
}

func closeTunnel() {
	if _, err := os.Stat(sockPth); err == nil {
		exec.Command("ssh", "-S", sockPth, "-O", "exit", "x").Run()
		os.Remove(sockPth)
	}
}

func openTunnel(host, port, user string, fwd int) bool {
	ok, _ := openTunnelErr(host, port, user, fwd)
	return ok
}

// openTunnelErr abre siempre el tunel en 127.0.0.1 y, si hay --bind, tambien en esa direccion.
// Si la direccion extra falla, deja al menos el tunel local y devuelve el motivo.
func openTunnelErr(host, port, user string, fwd int) (bool, string) {
	if fwd == 0 {
		fwd = port0()
	}
	os.MkdirAll(stateDir, 0o755)
	closeTunnel()
	try := func(extra string) (bool, string) {
		args := []string{"-M", "-S", sockPth, "-f", "-N", "-p", port,
			"-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=/dev/null",
			"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ExitOnForwardFailure=yes",
			"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", fwd, fwd)}
		if extra != "" {
			args = append(args, "-L", fmt.Sprintf("%s:%d:127.0.0.1:%d", extra, fwd, fwd))
		}
		c := exec.Command("ssh", append(args, user+"@"+host)...)
		c.WaitDelay = 8 * time.Second
		var eb bytes.Buffer
		c.Stderr = &eb
		err := c.Run()
		return err == nil, strings.TrimSpace(eb.String())
	}
	bind := ""
	if s := loadState(); s != nil {
		bind = s.Bind
	}
	if ok, msg := try(bind); ok {
		return true, ""
	} else if bind != "" {
		closeTunnel()
		if ok2, _ := try(""); ok2 {
			return true, "no pude abrir el tunel en " + bind + " (" + truncate(msg, 160) + "); queda solo en 127.0.0.1"
		}
		return false, msg
	} else {
		return false, msg
	}
}

func port0() int { return port }

func apiReady(p int, path string) bool {
	if p == 0 {
		p = port
	}
	if path == "" {
		path = "/v1/models"
	}
	cl := http.Client{Timeout: 3 * time.Second}
	r, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d%s", p, path))
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == 200
}

// apiState distingue: "ready" (200), "loading" (503: el modelo aun carga) y "down" (sin conexion).
func apiState(p int, path string) string {
	if p == 0 {
		p = port
	}
	if path == "" {
		path = "/v1/models"
	}
	cl := http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d%s", p, path))
	if err != nil {
		return "down"
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		return "ready"
	case 503:
		return "loading"
	}
	return "down"
}

func remoteLog(ep *endpoint, n int) string {
	cmd := fmt.Sprintf("tail -n %d /var/log/llama.log", n)
	if ep.Log == "docker" {
		cmd = fmt.Sprintf("docker logs --tail %d rayo 2>&1", n)
	}
	args := append(sshBase(ep.Host, ep.Port, ep.User), cmd)
	c := exec.Command("ssh", args...)
	c.WaitDelay = 20 * time.Second
	var out bytes.Buffer
	c.Stdout = &out
	c.Run()
	return strings.TrimSpace(out.String())
}

// noThink apaga el razonamiento del modelo (llama-server --reasoning off): respuestas mucho mas rapidas.
var noThink bool

func llamaArgs(repo, quant, file string, ctx int, cpuMoe bool, host string) string {
	moe := ""
	if cpuMoe {
		moe = " --cpu-moe"
	}
	src := fmt.Sprintf("-hf %s:%s", repo, quant)
	if file != "" {
		src = fmt.Sprintf("-hf %s --hf-file %s", repo, file)
	}
	think := ""
	if noThink {
		think = " --reasoning off"
	}
	return fmt.Sprintf("%s --alias %s --host %s --port %d -ngl 99 -c %d -np 1 --jinja -fa on "+
		"--cache-type-k q8_0 --cache-type-v q8_0 --metrics --no-reasoning-preserve%s%s", src, alias, host, port, ctx, think, moe)
}

const watchdog = `
(
  last=""; idle=0; loading=0
  while true; do
    sleep 60
    cur=$(curl -s localhost:{PORT}/metrics | grep -E '^llamacpp:(prompt_tokens_total|tokens_predicted_total)' | tr '\n' ' ')
    if [ -z "$cur" ]; then loading=$((loading+1)); idle=0
    elif [ "$cur" = "$last" ]; then idle=$((idle+1)); else idle=0; fi
    last="$cur"
    if [ $idle -ge {IDLE} ] || [ $loading -ge 45 ]; then
      curl -s -X DELETE -H "Authorization: Bearer $CONTAINER_API_KEY" \
        "https://console.vast.ai/api/v0/instances/$CONTAINER_ID/"
      sleep 300
    fi
  done
) > /var/log/watchdog.log 2>&1 &
`

func onstartScript(repo, quant, file string, ctx int, cpuMoe bool, idleMin int) string {
	s := fmt.Sprintf("nohup /app/llama-server %s > /var/log/llama.log 2>&1 &\n", llamaArgs(repo, quant, file, ctx, cpuMoe, "127.0.0.1"))
	if idleMin > 0 {
		w := strings.ReplaceAll(watchdog, "{PORT}", fmt.Sprint(port))
		w = strings.ReplaceAll(w, "{IDLE}", fmt.Sprint(idleMin))
		s += w
	}
	return s
}

func hfURL() string {
	if u := os.Getenv("RAYO_HF_URL"); u != "" {
		return u
	}
	return "https://huggingface.co"
}

type hfFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		Size int64 `json:"size"`
	} `json:"lfs"`
}

func (f hfFile) bytes() int64 {
	if f.LFS != nil && f.LFS.Size > 0 {
		return f.LFS.Size
	}
	return f.Size
}

var shardRE = regexp.MustCompile(`-\d+-of-\d+`)

// chooseFile elige UN archivo para una cuantizacion. Si el repo trae variantes (multilingual, mtp, vision...)
// se queda con la de nombre mas corto (la base). Si son fragmentos (-00001-of-0000N) los suma y devuelve file="".
func chooseFile(files []hfFile, quant string) (file string, bytes int64, ok bool) {
	var cands []hfFile
	for _, f := range files {
		p := strings.ToLower(f.Path)
		if !strings.HasSuffix(p, ".gguf") || strings.Contains(p, "mmproj") {
			continue
		}
		if m := quantRE.FindStringSubmatch(filepath.Base(f.Path)); m != nil && strings.EqualFold(m[1], quant) {
			cands = append(cands, f)
		}
	}
	if len(cands) == 0 {
		return "", 0, false
	}
	var shards int64
	n := 0
	for _, f := range cands {
		if shardRE.MatchString(f.Path) {
			shards += f.bytes()
			n++
		}
	}
	if n > 0 && n == len(cands) {
		return "", shards, true
	}
	best := cands[0]
	for _, f := range cands[1:] {
		if len(f.Path) < len(best.Path) {
			best = f
		}
	}
	return best.Path, best.bytes(), true
}

func hfFiles(repo string) ([]hfFile, error) {
	var files []hfFile
	if err := hfGet("models/"+repo+"/tree/main?recursive=true", &files); err != nil {
		return nil, fmt.Errorf("no pude leer %s en Hugging Face (%v)", repo, err)
	}
	return files, nil
}

// resolveModel devuelve el archivo exacto a usar (vacio si son fragmentos) y su tamano en GB.
func resolveModel(repo, quant string) (string, float64, error) {
	files, err := hfFiles(repo)
	if err != nil {
		return "", 0, err
	}
	f, b, ok := chooseFile(files, quant)
	if !ok {
		return "", 0, fmt.Errorf("no encontre archivos .gguf con cuantizacion %q en %s", quant, repo)
	}
	return f, float64(b) / 1e9, nil
}

func neededVRAM(sizeGB float64, ctx int) float64 {
	return sizeGB*1.08 + 2 + float64(ctx)/32768*3
}
