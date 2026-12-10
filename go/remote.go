package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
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
	if fwd == 0 {
		fwd = port0()
	}
	os.MkdirAll(stateDir, 0o755)
	closeTunnel()
	c := exec.Command("ssh", "-M", "-S", sockPth, "-f", "-N", "-p", port,
		"-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=/dev/null",
		"-o", "ServerAliveInterval=30", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("%d:127.0.0.1:%d", fwd, fwd), user+"@"+host)
	c.WaitDelay = 8 * time.Second
	return c.Run() == nil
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

func llamaArgs(repo, quant string, ctx int, cpuMoe bool, host string) string {
	moe := ""
	if cpuMoe {
		moe = " --cpu-moe"
	}
	return fmt.Sprintf("-hf %s:%s --alias %s --host %s --port %d -ngl 99 -c %d -np 1 --jinja -fa on "+
		"--cache-type-k q8_0 --cache-type-v q8_0 --metrics%s", repo, quant, alias, host, port, ctx, moe)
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

func onstartScript(repo, quant string, ctx int, cpuMoe bool, idleMin int) string {
	s := fmt.Sprintf("nohup /app/llama-server %s > /var/log/llama.log 2>&1 &\n", llamaArgs(repo, quant, ctx, cpuMoe, "127.0.0.1"))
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

// modelSizeGB suma los .gguf del repo que coinciden con la cuantizacion (excluye mmproj).
func modelSizeGB(repo, quant string) (float64, error) {
	req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/models/%s/tree/main?recursive=true", hfURL(), repo), nil)
	if t := os.Getenv("HF_TOKEN"); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("no pude leer %s en Hugging Face (%v)", repo, err)
	}
	defer resp.Body.Close()
	var files []struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
		LFS  *struct {
			Size int64 `json:"size"`
		} `json:"lfs"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&files) != nil {
		return 0, fmt.Errorf("no pude leer %s en Hugging Face (HTTP %d)", repo, resp.StatusCode)
	}
	var total int64
	q := strings.ToLower(quant)
	for _, f := range files {
		p := strings.ToLower(f.Path)
		if strings.HasSuffix(p, ".gguf") && strings.Contains(p, q) && !strings.Contains(p, "mmproj") {
			if f.LFS != nil && f.LFS.Size > 0 {
				total += f.LFS.Size
			} else {
				total += f.Size
			}
		}
	}
	if total == 0 {
		return 0, fmt.Errorf("no encontre archivos .gguf con cuantizacion %q en %s", quant, repo)
	}
	return float64(total) / 1e9, nil
}

func neededVRAM(sizeGB float64, ctx int) float64 {
	return sizeGB*1.08 + 2 + float64(ctx)/32768*3
}
