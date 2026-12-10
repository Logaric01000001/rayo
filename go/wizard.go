package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var quantRE = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])((?:UD-)?I?Q\d(?:_[A-Z0-9]+)*|BF16|F16|F32|MXFP4)(?:[^A-Za-z0-9]|$)`)
var moeRE = regexp.MustCompile(`(?i)moe|a\d+b`)

func hfGet(path string, out any) error {
	req, _ := http.NewRequest("GET", hfURL()+"/api/"+path, nil)
	if t := os.Getenv("HF_TOKEN"); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	r, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", r.StatusCode)
	}
	return json.NewDecoder(r.Body).Decode(out)
}

type hfModel struct {
	ID        string `json:"id"`
	Downloads int    `json:"downloads"`
}

func searchModels(text string) ([]hfModel, error) {
	var res []hfModel
	err := hfGet("models?search="+url.QueryEscape(text)+"&filter=gguf&sort=downloads&direction=-1&limit=10", &res)
	return res, err
}

type quant struct {
	Name string
	GB   float64
}

func listQuants(repo string) ([]quant, error) {
	files, err := hfFiles(repo)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, f := range files {
		p := strings.ToLower(f.Path)
		if !strings.HasSuffix(p, ".gguf") || strings.Contains(p, "mmproj") {
			continue
		}
		if m := quantRE.FindStringSubmatch(filepath.Base(f.Path)); m != nil {
			names[strings.ToUpper(m[1])] = true
		}
	}
	out := make([]quant, 0, len(names))
	for n := range names {
		if _, b, ok := chooseFile(files, n); ok {
			out = append(out, quant{n, float64(b) / 1e9})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GB < out[j].GB })
	return out, nil
}

var errBack = fmt.Errorf("back")

// ask: nav=true -> 'b' devuelve errBack y 'q' sale.
func ask(prompt, def string, nav bool) (string, error) {
	d := ""
	if def != "" {
		d = " [" + def + "]"
	}
	v := strings.TrimSpace(readLine(prompt+d+": ", "", false))
	l := strings.ToLower(v)
	if nav && (l == "q" || l == "salir") {
		fmt.Println("Hasta luego.")
		os.Exit(0)
	}
	if nav && (l == "b" || l == "atras") {
		return "", errBack
	}
	if v == "" {
		return def, nil
	}
	return v, nil
}

// pick devuelve el indice elegido o errBack.
func pick(title string, opts []string, def int, nav bool) (int, error) {
	fmt.Printf("\n%s\n", title)
	for i, o := range opts {
		fmt.Printf("  %d) %s\n", i+1, o)
	}
	if nav {
		fmt.Println("  (b = volver, q = salir)")
	}
	for {
		v, err := ask("Elige un numero", strconv.Itoa(def), nav)
		if err != nil {
			return 0, err
		}
		if n, e := strconv.Atoi(v); e == nil && n >= 1 && n <= len(opts) {
			return n - 1, nil
		}
		fmt.Println("  (escribe solo el numero)")
	}
}

func have(c string) bool { _, err := exec.LookPath(c); return err == nil }

func vastKeyOK() bool {
	if apiKey() == "" {
		return false
	}
	var r map[string]any
	return vastCall("GET", "/users/current/", nil, &r) == nil
}

func sshPubKey() string {
	for _, n := range []string{"id_ed25519.pub", "id_rsa.pub"} {
		if b, err := os.ReadFile(filepath.Join(home, ".ssh", n)); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

func cmdDoctor(quiet bool) bool {
	ok := true
	line := func(good bool, msg, fix string) {
		ok = ok && good
		if good && quiet {
			return
		}
		if good {
			fmt.Println("  [ok]    " + msg)
		} else {
			fmt.Println("  [falta] " + msg)
			if fix != "" {
				fmt.Println("      -> " + fix)
			}
		}
	}
	line(have("ssh"), "ssh instalado", "instala OpenSSH (en Arch: sudo pacman -S openssh)")
	line(vastKeyOK(), "API key de Vast configurada y valida", "ejecuta: rayo setup")
	line(sshPubKey() != "", "clave SSH creada", "ejecuta: rayo setup")
	r, err := (&http.Client{Timeout: 8e9}).Get(hfURL())
	if err == nil {
		r.Body.Close()
	}
	line(err == nil, "conexion a Hugging Face", "revisa tu internet")
	var agents []string
	for _, c := range clientList {
		if have(c) {
			agents = append(agents, c)
		}
	}
	if len(agents) == 0 {
		fmt.Println("  - agentes de codigo detectados: ninguno (instala alguno, p. ej. OpenCode)")
	} else {
		fmt.Println("  - agentes de codigo detectados: " + strings.Join(agents, ", "))
	}
	return ok
}

func cmdSetup() {
	fmt.Println("\nRayo: configuracion inicial (solo una vez)")
	fmt.Println()
	if !have("ssh") {
		die("falta `ssh`. Instalalo (Arch: sudo pacman -S openssh) y vuelve a correr `rayo setup`.")
	}
	fmt.Println("1) Crea una cuenta en https://vast.ai, anade saldo (con $5 alcanza para empezar)")
	fmt.Println("   y copia tu API key desde tu cuenta (seccion de API keys).")
	fmt.Println()
	k := strings.TrimSpace(readLine("Pega tu API key de Vast (no se vera al escribir): ", "", true))
	if k == "" {
		die("no pegaste ninguna clave.")
	}
	dir := filepath.Join(home, ".config", "vastai")
	os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "vast_api_key"), []byte(k), 0o600); err != nil {
		die("no pude guardar la clave: %v", err)
	}
	if sshPubKey() == "" {
		fmt.Println("\nCreando tu clave SSH...")
		os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
		exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", filepath.Join(home, ".ssh", "id_ed25519"), "-q").Run()
	}
	if pk := sshPubKey(); pk != "" {
		if err := vastCall("POST", "/ssh/", map[string]string{"ssh_key": pk}, nil); err == nil {
			fmt.Println("Clave SSH subida a Vast.")
		} else {
			fmt.Println("Aviso: no pude subir la clave SSH sola (quiza ya estaba). Si falla el tunel, subela en tu cuenta de Vast.")
		}
	}
	fmt.Println("\nRevisando...")
	if cmdDoctor(false) {
		fmt.Println("\nTodo listo. Escribe `rayo` y sigue las preguntas.")
	} else {
		fmt.Println("\nArregla lo marcado con [falta] y corre `rayo doctor`.")
	}
}

func cmdSearch(args []string) {
	if len(args) == 0 {
		die("uso: rayo search qwen abliterated")
	}
	res, err := searchModels(strings.Join(args, " "))
	if err != nil {
		die("no pude buscar en Hugging Face: %v", err)
	}
	if len(res) == 0 {
		die("sin resultados. Prueba con otras palabras (ej. 'qwen abliterated').")
	}
	for _, r := range res {
		fmt.Printf("%-60s %9d descargas\n", r.ID, r.Downloads)
	}
	fmt.Println("\nUsa:  rayo up <nombre-del-repo>")
}

func menuActivo(s *State) {
	opts := []string{"Continuar y conectar (espera a que el modelo cargue y configura tu agente)",
		"Ver estado y gasto", "Conectar otro agente de codigo", "Apagarla y dejar de pagar", "Salir"}
	def := 2
	if !apiReady(s.Port, s.Path) {
		def = 1
	}
	i, _ := pick(fmt.Sprintf("Ya tienes una GPU activa (%s). Que quieres hacer?", s.Model), opts, def, false)
	switch i {
	case 0:
		if s.App == "comfyui" {
			cmdReconnect()
		} else {
			finishUp(s)
		}
	case 1:
		cmdStatus()
	case 2:
		c, err := pick("Que agente?", clientList, 1, true)
		if err == nil {
			applyClient(clientList[c], filepath.Base(strings.Split(s.Model, ":")[0]), s.Ctx)
		}
	case 3:
		cmdDown()
	}
}

type wstate struct {
	text, repo, quant, client string
	res                       []hfModel
	quants                    []quant
	haveQuants, allQuants     bool
	ctx                       int
	maxp                      float64
	cpuMoe                    bool
	noThink                   bool
}

// Cada paso devuelve +1 (siguiente), -1 (volver) o 0 (repetir).
func stepBuscar(w *wstate) int {
	t, err := ask("Que modelo quieres? Escribe palabras para buscar (ej. qwen abliterated)", w.text, true)
	if err != nil {
		return -1
	}
	if t == "" {
		return 0
	}
	w.text = t
	res, e := searchModels(t)
	if e != nil {
		die("no pude buscar en Hugging Face: %v", e)
	}
	if len(res) == 0 {
		fmt.Println("  Sin resultados, prueba otras palabras.")
		return 0
	}
	w.res = res
	return 1
}

func stepRepo(w *wstate) int {
	opts := make([]string, len(w.res))
	for i, r := range w.res {
		opts[i] = fmt.Sprintf("%s  (%d descargas)", r.ID, r.Downloads)
	}
	i, err := pick("Resultados (ordenados por popularidad):", opts, 1, true)
	if err != nil {
		return -1
	}
	w.repo, w.haveQuants, w.allQuants = w.res[i].ID, false, false
	return 1
}

func stepQuant(w *wstate) int {
	if !w.haveQuants {
		q, err := listQuants(w.repo)
		if err != nil {
			die("no pude leer el repo: %v", err)
		}
		w.quants, w.haveQuants = q, true
	}
	if len(w.quants) == 0 {
		fmt.Println("  Ese repo no tiene archivos .gguf que pueda usar. Elige otro.")
		return -1
	}
	var common []quant
	for _, q := range w.quants {
		l := strings.ToLower(q.Name)
		if q.GB <= 45 && !strings.HasPrefix(l, "f16") && !strings.HasPrefix(l, "bf16") && !strings.HasPrefix(l, "f32") {
			common = append(common, q)
		}
	}
	shown := w.quants
	if len(common) > 0 && !w.allQuants {
		shown = common
	}
	labels := make([]string, 0, len(shown)+1)
	def := 1
	found := false
	for n, q := range shown {
		labels = append(labels, fmt.Sprintf("%s  (%.1f GB)", q.Name, q.GB))
		u := strings.ToUpper(q.Name)
		if strings.HasSuffix(u, "Q4_K_M") && !found {
			def, found = n+1, true
		}
	}
	if !found {
		for n, q := range shown {
			u := strings.ToUpper(q.Name)
			if strings.HasPrefix(u, "Q4") || strings.HasPrefix(u, "IQ4") || strings.HasPrefix(u, "UD-Q4") {
				def = n + 1
				break
			}
		}
	}
	more := len(shown) < len(w.quants)
	if more {
		labels = append(labels, fmt.Sprintf("Ver todas las opciones (%d)", len(w.quants)))
	}
	i, err := pick("Tamano/calidad (mas grande = mejor calidad pero mas caro). Q4 es un buen equilibrio:", labels, def, true)
	if err != nil {
		return -1
	}
	if i >= len(shown) {
		w.allQuants = true
		return 0
	}
	w.quant = shown[i].Name
	return 1
}

func stepCtx(w *wstate) int {
	i, err := pick("Contexto (memoria de la conversacion). Los agentes de codigo necesitan 64k o mas; mas contexto = mas VRAM = mas caro:",
		[]string{"32k (mas barato, se llena rapido con agentes)", "64k (justo para agentes)", "128k (recomendado para agentes)",
			"256k (el maximo de muchos modelos; mucha VRAM)", "Otro (escribir el numero)"}, 3, true)
	if err != nil {
		return -1
	}
	if i < 4 {
		w.ctx = []int{32768, 65536, 131072, 262144}[i]
		return 1
	}
	for {
		v, err := ask("Contexto en tokens (ej. 96k, 200k o 150000)", "128k", true)
		if err != nil {
			return -1
		}
		v = strings.ToLower(strings.TrimSpace(v))
		mult := 1
		if strings.HasSuffix(v, "k") {
			mult, v = 1024, strings.TrimSuffix(v, "k")
		}
		n, e := strconv.Atoi(v)
		if e != nil || n*mult < 4096 || n*mult > 1048576 {
			fmt.Println("  Numero no valido (entre 4k y 1024k).")
			continue
		}
		w.ctx = n * mult
		return 1
	}
}

func stepRazona(w *wstate) int {
	i, err := pick("Razonamiento del modelo (si lo tiene, escribe un bloque de 'pensamiento' antes de responder):",
		[]string{"Rapido: sin razonar (recomendado para agentes: mucho mas veloz y gasta menos contexto)",
			"Con razonamiento (mejor en problemas dificiles, pero lento)"}, 1, true)
	if err != nil {
		return -1
	}
	w.noThink = i == 0
	return 1
}

func stepCliente(w *wstate) int {
	opts := append(append([]string{}, clientList...), "Todos (opencode, hermes, openclaw)")
	i, err := pick("Con que agente de codigo lo vas a usar?", opts, 1, true)
	if err != nil {
		return -1
	}
	if i < len(clientList) {
		w.client = clientList[i]
	} else {
		w.client = "opencode,hermes,openclaw"
	}
	return 1
}

func stepPrecio(w *wstate) int {
	def := "0.80"
	if w.maxp > 0 {
		def = fmt.Sprint(w.maxp)
	}
	v, err := ask("\nPrecio maximo por hora en USD", def, true)
	if err != nil {
		return -1
	}
	f, e := strconv.ParseFloat(strings.ReplaceAll(v, ",", "."), 64)
	if e != nil || f <= 0 {
		fmt.Println("  Escribe un numero, por ejemplo 0.80")
		return 0
	}
	w.maxp = f
	return 1
}

func stepMoE(w *wstate) int {
	if !moeRE.MatchString(w.repo) {
		w.cpuMoe = false
		return 1
	}
	v, err := ask("Parece un modelo MoE. Ahorrar usando la RAM del servidor? (mas barato, mas lento) s/N", "n", true)
	if err != nil {
		return -1
	}
	w.cpuMoe = strings.HasPrefix(strings.ToLower(v), "s")
	return 1
}

func wizard() {
	fmt.Println("\nRayo: corre cualquier modelo en una GPU barata y conectalo a tu agente de codigo")
	if s := loadState(); s != nil {
		menuActivo(s)
		return
	}
	if !cmdDoctor(true) {
		fmt.Println("\nFalta algo para empezar. Corre `rayo setup` y yo te guio.")
		return
	}
	t, _ := pick("Que quieres hacer?", []string{"Chatear o programar con un modelo de lenguaje (texto)",
		"Generar imagenes, video o audio (ComfyUI)"}, 1, false)
	if t == 1 {
		wizardComfy()
		return
	}
	steps := []func(*wstate) int{stepBuscar, stepRepo, stepQuant, stepCtx, stepRazona, stepCliente, stepPrecio, stepMoE}
	w := &wstate{}
	for i := 0; i < len(steps); {
		i += steps[i](w)
		if i < 0 {
			i = 0
		}
	}
	runUp(w.repo+":"+w.quant, &upOpts{Provider: "vast", Client: w.client, Ctx: w.ctx, MaxPrice: w.maxp,
		Idle: 20, CPUMoe: w.cpuMoe, NoThink: w.noThink})
}
