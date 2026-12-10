package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

func vastURL() string {
	if u := os.Getenv("RAYO_VAST_URL"); u != "" {
		return u
	}
	return "https://console.vast.ai/api/v0"
}

func apiKey() string {
	for _, p := range []string{filepath.Join(home, ".config", "vastai", "vast_api_key"), filepath.Join(home, ".vast_api_key")} {
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return os.Getenv("VAST_API_KEY")
}

var httpc = &http.Client{Timeout: 30 * time.Second}

// vastCall hace una llamada JSON a la API de Vast y decodifica la respuesta en out.
func vastCall(method, path string, body any, out any) error {
	key := apiKey()
	if key == "" {
		return fmt.Errorf("no hay API key de Vast; corre `rayo setup` (version Python) o `vastai set api-key TU_KEY`")
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, vastURL()+path, rd)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("Vast respondio %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

type offer struct {
	ID      int     `json:"id"`
	Price   float64 `json:"dph_total"`
	NumGPUs int     `json:"num_gpus"`
	GPUName string  `json:"gpu_name"`
}

func cmp(op string, v any) map[string]any { return map[string]any{op: v} }

// findOffer busca en paralelo con 1, 2 y 4 GPUs y devuelve la mas barata (con una pequena penalizacion por cada GPU extra).
func findOffer(needGB, maxPrice float64, verified bool, disk int, ramGB, cuda float64, minNet int) (*offer, error) {
	net := 300
	if needGB > 15 {
		net = 500
	}
	if minNet > 0 {
		net = minNet
	}
	type res struct {
		offers []offer
		err    error
	}
	counts := []int{1, 2, 4}
	out := make([]res, len(counts))
	var wg sync.WaitGroup
	for i, n := range counts {
		wg.Add(1)
		go func(i, n int) {
			defer wg.Done()
			q := map[string]any{
				"external": cmp("eq", false), "rentable": cmp("eq", true), "rented": cmp("eq", false),
				"num_gpus":          cmp("eq", n),
				"cpu_arch":          cmp("eq", "amd64"),
				"gpu_ram":           cmp("gte", (int(needGB)/n+1)*1000),
				"compute_cap":       cmp("gte", 800),
				"reliability":       cmp("gt", 0.98),
				"disk_space":        cmp("gte", disk),
				"inet_down":         cmp("gte", net),
				"direct_port_count": cmp("gte", 2),
				"cuda_max_good":     cmp("gte", cuda),
				"order":             [][]string{{"dph_total", "asc"}},
				"type":              "on-demand",
				"limit":             20,
				"allocated_storage": disk,
			}
			if verified {
				q["verified"] = cmp("eq", true)
			}
			if ramGB > 0 {
				q["cpu_ram"] = cmp("gte", int(ramGB)*1000)
			}
			var r struct {
				Offers []offer `json:"offers"`
			}
			err := vastCall("POST", "/bundles/", q, &r)
			out[i] = res{r.Offers, err}
		}(i, n)
	}
	wg.Wait()
	failed := 0
	var lastErr error
	var all []offer
	for _, r := range out {
		if r.err != nil {
			failed++
			lastErr = r.err
			continue
		}
		for _, o := range r.offers {
			if o.Price <= maxPrice {
				all = append(all, o)
			}
		}
	}
	if failed == len(counts) {
		return nil, fmt.Errorf("la busqueda en Vast fallo (revisa tu API key y saldo): %v", lastErr)
	}
	if len(all) == 0 {
		return nil, nil
	}
	// Repartir un modelo entre varias GPUs por PCIe es mas lento: cada GPU extra pesa un 25% en la comparacion.
	score := func(o offer) float64 {
		n := o.NumGPUs
		if n < 1 {
			n = 1
		}
		return o.Price * (1 + 0.25*float64(n-1))
	}
	sort.SliceStable(all, func(i, j int) bool { return score(all[i]) < score(all[j]) })
	return &all[0], nil
}

func createInstance(id int, img, onstart, label string, disk int) (int, error) {
	env := map[string]string{}
	if t := os.Getenv("HF_TOKEN"); t != "" {
		env["HF_TOKEN"] = t
	}
	body := map[string]any{
		"client_id": "me", "image": img, "env": env, "disk": disk, "label": label,
		"onstart": onstart, "runtype": "ssh_direc ssh_proxy", "force": false, "cancel_unavail": false,
	}
	var r struct {
		Success     bool `json:"success"`
		NewContract int  `json:"new_contract"`
	}
	if err := vastCall("PUT", fmt.Sprintf("/asks/%d/", id), body, &r); err != nil {
		return 0, err
	}
	if r.NewContract == 0 {
		return 0, fmt.Errorf("Vast no devolvio el id de la instancia")
	}
	return r.NewContract, nil
}

type instance struct {
	Status   string
	PublicIP string
	SSHHost  string
	SSHPort  string
	Ports22  string
}

func str(m map[string]any, k string) string {
	switch x := m[k].(type) {
	case string:
		return x
	case float64:
		return fmt.Sprint(int(x))
	}
	return ""
}

func parseInstance(m map[string]any) *instance {
	in := &instance{Status: str(m, "actual_status"), PublicIP: strings.TrimSpace(str(m, "public_ipaddr")),
		SSHHost: str(m, "ssh_host"), SSHPort: str(m, "ssh_port")}
	if ports, ok := m["ports"].(map[string]any); ok {
		if l, ok := ports["22/tcp"].([]any); ok && len(l) > 0 {
			if p, ok := l[0].(map[string]any); ok {
				in.Ports22 = str(p, "HostPort")
			}
		}
	}
	if in.Status == "" {
		in.Status = str(m, "cur_state")
	}
	return in
}

// showInstance devuelve (nil, nil) si la instancia ya no existe. Acepta las dos formas que usa la API
// (objeto unico o lista) y cae al listado completo si la consulta directa falla.
func showInstance(id int) (*instance, error) {
	var raw map[string]any
	err := vastCall("GET", fmt.Sprintf("/instances/%d/?owner=me", id), nil, &raw)
	if err == nil {
		switch x := raw["instances"].(type) {
		case map[string]any:
			return parseInstance(x), nil
		case []any:
			if len(x) > 0 {
				if m, ok := x[0].(map[string]any); ok {
					return parseInstance(m), nil
				}
			}
			return nil, nil
		case nil:
			if _, has := raw["instances"]; has {
				return nil, nil
			}
		}
	}
	var list map[string]any
	if err2 := vastCall("GET", "/instances/?owner=me", nil, &list); err2 != nil {
		if err != nil {
			return nil, err
		}
		return nil, err2
	}
	items, _ := list["instances"].([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && str(m, "id") == fmt.Sprint(id) {
			return parseInstance(m), nil
		}
	}
	return nil, nil
}

func destroyInstance(id int) error {
	return vastCall("DELETE", fmt.Sprintf("/instances/%d/", id), map[string]any{}, nil)
}

func (i *instance) sshTarget() (string, string) {
	if i.PublicIP != "" && i.Ports22 != "" {
		return i.PublicIP, i.Ports22
	}
	return i.SSHHost, i.SSHPort
}
