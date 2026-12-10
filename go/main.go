package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const usage = `rayo %s

  rayo                                asistente paso a paso (lo mas facil)
  rayo setup | doctor | search TEXTO  configuracion inicial, revision, buscar modelos
  rayo up MODELO[:CUANT] [opciones]   crea la GPU, abre el tunel y configura tu cliente
  rayo comfy [--kind image|video|audio] ComfyUI para imagen, video y audio; rayo pull trae resultados
  rayo update | uninstall             actualizar o desinstalar
  rayo status | logs | down           ver, leer logs, apagar y ver cuanto costo
  rayo reconnect                      reabre el tunel SSH
  rayo connect CLIENTE...             configura opencode, hermes, openclaw (claude/aider: rayo run)
  rayo connect artex [ruta/.env]      configura ARTEX (en Docker) para usar tu GPU
  rayo run CLIENTE | -- COMANDO       ejecuta un cliente apuntando a la GPU
  rayo env [--dotenv] [--docker]      variables para cualquier herramienta (ARTEX, PentAGI, scripts...)
  rayo history | --version

Opciones de up: --ctx N --max-price USD --vram GB --idle-min N --cpu-moe --no-think --unverified
                --client a,b --provider vast|ssh --ssh user@host[:puerto] --price USD -y --dry-run
`

func main() {
	if len(os.Args) < 2 {
		wizard()
		return
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "--version", "version":
		fmt.Println("rayo", version)
	case "-h", "--help", "help":
		fmt.Printf(usage, version)
	case "up":
		cmdUp(args)
	case "status":
		cmdStatus()
	case "logs":
		cmdLogs()
	case "down":
		cmdDown()
	case "reconnect":
		fs := flag.NewFlagSet("reconnect", flag.ExitOnError)
		bind := fs.String("bind", "", "exponer el tunel en esta direccion (p. ej. 172.17.0.1 para contenedores Docker)")
		parseFlags(fs, args)
		if *bind != "" {
			if s := loadState(); s != nil {
				s.Bind = *bind
				saveState(s)
				if *bind == "0.0.0.0" {
					fmt.Println("AVISO: 0.0.0.0 deja el modelo accesible desde tu red local sin clave. Mejor usa la IP del puente de Docker (172.17.0.1).")
				}
			}
		}
		cmdReconnect()
	case "history":
		cmdHistory()
	case "env":
		cmdEnv(args)
	case "connect":
		if len(args) > 0 && args[0] == "artex" {
			connectArtex(args[1:])
			return
		}
		s := loadState()
		display, ctx := "modelo", 32768
		if s != nil {
			display = strings.Split(filepath.Base(s.Model), ":")[0]
			ctx = s.Ctx
		}
		for _, c := range args {
			applyClient(c, display, ctx)
		}
	case "run":
		cmdRun(args)
	case "setup":
		cmdSetup()
	case "doctor":
		cmdDoctor(false)
	case "search":
		cmdSearch(args)
	case "comfy":
		cmdComfy(args)
	case "pull":
		cmdPull(args, false)
	case "update":
		cmdUpdate()
	case "uninstall":
		cmdUninstall()
	default:
		die("comando desconocido: %s (prueba `rayo --help`). ", cmd)
	}
}

// parseFlags permite poner los flags antes o despues del modelo.
func parseFlags(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			os.Exit(2)
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	return pos
}

func cmdUp(args []string) {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	prov := fs.String("provider", "vast", "vast | ssh")
	sshT := fs.String("ssh", "", "usuario@host[:puerto]")
	priceF := fs.Float64("price", 0, "USD/h de tu maquina (provider ssh)")
	client := fs.String("client", "opencode", "clientes separados por coma")
	ctx := fs.Int("ctx", 131072, "contexto en tokens")
	maxPrice := fs.Float64("max-price", 1.0, "USD/hora maximo")
	vram := fs.Float64("vram", 0, "forzar VRAM en GB")
	unver := fs.Bool("unverified", false, "incluir hosts no verificados")
	idle := fs.Int("idle-min", 20, "minutos sin uso antes de autodestruirse (0 = nunca)")
	cpuMoe := fs.Bool("cpu-moe", false, "expertos MoE en RAM")
	noThinkF := fs.Bool("no-think", false, "apagar el razonamiento del modelo (mas rapido)")
	yes := fs.Bool("y", false, "no pedir confirmacion")
	dry := fs.Bool("dry-run", false, "solo mostrar oferta")
	pos := parseFlags(fs, args)
	if len(pos) == 0 {
		wizard()
		return
	}
	o := &upOpts{Provider: *prov, SSH: *sshT, Price: *priceF, Client: *client, Ctx: *ctx, MaxPrice: *maxPrice,
		VRAM: *vram, Unverified: *unver, Idle: *idle, CPUMoe: *cpuMoe, NoThink: *noThinkF, Yes: *yes, Dry: *dry}
	runUp(pos[0], o)
}

type upOpts struct {
	Provider, SSH, Client string
	Price, MaxPrice, VRAM float64
	Ctx, Idle             int
	Unverified, CPUMoe    bool
	NoThink               bool
	Yes, Dry              bool
}

func runUp(model string, o *upOpts) {
	noThink = o.NoThink
	repo, quant, _ := strings.Cut(model, ":")
	if quant == "" {
		quant = "Q4_K_M"
	}
	if loadState() != nil && !o.Dry {
		die("ya hay una instancia activa. Usa `rayo status` o `rayo down` primero.")
	}

	var size, need, ram float64
	var file string
	if o.VRAM > 0 {
		need = o.VRAM
	} else {
		f, sz, err := resolveModel(repo, quant)
		file = f
		if err != nil {
			die("%v  (puedes forzar con --vram GB)", err)
		}
		size, need = sz, neededVRAM(sz, o.Ctx)
		if file != "" {
			fmt.Printf("archivo: %s\n", file)
		}
		fmt.Printf("modelo ~ %.1f GB -> VRAM estimada %.0f GB\n", size, need)
	}
	if o.CPUMoe {
		if size == 0 {
			die("--cpu-moe necesita conocer el tamano del modelo; no lo combines con --vram")
		}
		ram = size*1.15 + 8
		need = 6 + float64(o.Ctx)/32768*3
		fmt.Printf("--cpu-moe: expertos en RAM (>=%.0f GB de RAM del host), GPU ~ %.0f GB.\n", ram, need)
	}
	if size == 0 {
		size = need
	}
	disk := int(size*1.5) + 30

	var price float64
	var offerID int
	var label string
	switch o.Provider {
	case "vast":
		of, err := findOffer(need, o.MaxPrice, !o.Unverified, disk, ram, 12.4, 0)
		if err != nil {
			die("%v", err)
		}
		if of == nil {
			die("no hay ofertas <= $%.2f/h con %.0f GB de VRAM. Sube --max-price, baja --ctx, usa otra cuantizacion o prueba --cpu-moe.", o.MaxPrice, need)
		}
		offerID, price, label = of.ID, of.Price, fmt.Sprintf("%dx %s", of.NumGPUs, of.GPUName)
	case "ssh":
		if o.SSH == "" {
			die("--provider ssh requiere --ssh usuario@host[:puerto]")
		}
		price, label = o.Price, "maquina propia "+o.SSH
	default:
		die("proveedor desconocido: %s", o.Provider)
	}
	fmt.Printf("[%s] %s a $%.2f/h (~ $%.2f por 2 h de uso)\n", o.Provider, label, price, price*2)
	if o.Dry {
		fmt.Println("--dry-run: no se creo nada.")
		return
	}
	if !o.Yes && isTTY() {
		fmt.Print("Crear la GPU y empezar a pagar? [S/n]: ")
		var ans string
		fmt.Scanln(&ans)
		if a := strings.ToLower(strings.TrimSpace(ans)); a == "n" || a == "no" {
			fmt.Println("Cancelado, no se gasto nada.")
			return
		}
	}

	st := &State{Provider: o.Provider, Model: model, Ctx: o.Ctx, Price: price, T0: now()}
	if o.Provider == "vast" {
		id, err := createInstance(offerID, image, onstartScript(repo, quant, file, o.Ctx, o.CPUMoe, o.Idle), "rayo", disk)
		if err != nil {
			die("no se creo la instancia: %v", err)
		}
		st.Ref = map[string]any{"id": id}
	} else {
		user, host, p := parseSSH(o.SSH)
		if err := dockerRun(user, host, p, repo, quant, file, o.Ctx, o.CPUMoe); err != nil {
			die("%v", err)
		}
		st.Ref = map[string]any{"user": user, "host": host, "port": p}
	}
	st.Client, st.Idle = o.Client, o.Idle
	saveState(st)
	fmt.Println("instancia creada.")
	finishUp(st)
}

// finishUp espera a la instancia, abre el tunel, espera a que el modelo cargue y configura los clientes.
// Se puede repetir sin riesgo: `rayo` -> "Continuar" vuelve a llamarla si cortaste con Ctrl+C.
func finishUp(st *State) {
	repo, _, _ := strings.Cut(st.Model, ":")
	fmt.Println("Esperando a que arranque... (Ctrl+C para salir sin apagar la GPU; luego `rayo` y elige Continuar)")
	ep := waitInstance(st, port)
	fmt.Printf("tunel abierto -> localhost:%d. Descargando/cargando el modelo (puede tardar varios minutos)...\n", port)

	t := time.Now()
	seen := ""
	for !apiReady(port, "") {
		if time.Since(t) > 25*time.Minute {
			die("el modelo no respondio. Mira `rayo logs` (llama.cpp aun no soporta esta arquitectura?).")
		}
		for _, l := range reverse(strings.Split(remoteLog(ep, 12), "\n")) {
			l = strings.TrimSpace(l)
			if l == "" || strings.Contains(l, "security:") || strings.Contains(l, "CORS") {
				continue
			}
			if l != seen {
				seen = l
				d := int(time.Since(t).Seconds())
				fmt.Printf("  [%02d:%02d] %s\n", d/60, d%60, truncateTail(l, 100))
			}
			break
		}
		time.Sleep(8 * time.Second)
	}
	sec, cost := sessionCost(st, 0)
	fmt.Printf("\nListo en %s (ya van ~$%.2f; la descarga del modelo tambien cuenta).\n", elapsed(sec), cost)
	client := st.Client
	if client == "" {
		client = "opencode"
	}
	for _, c := range strings.Split(client, ",") {
		applyClient(strings.TrimSpace(c), filepath.Base(repo), st.Ctx)
	}
	if st.Provider == "vast" && st.Idle > 0 {
		fmt.Printf("Cuesta $%.2f/h. Se autodestruye tras %d min sin uso.\n", st.Price, st.Idle)
	} else {
		fmt.Printf("Cuesta $%.2f/h. No se apaga solo: cuando termines, `rayo down`.\n", st.Price)
	}
}

func isTTY() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func reverse(s []string) []string {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
	return s
}

func truncateTail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func parseSSH(t string) (user, host, port string) {
	user = "root"
	if i := strings.LastIndex(t, "@"); i >= 0 {
		if i > 0 {
			user = t[:i]
		}
		t = t[i+1:]
	}
	host, port, _ = strings.Cut(t, ":")
	if port == "" {
		port = "22"
	}
	return
}

func dockerRun(user, host, p, repo, quant, file string, ctx int, cpuMoe bool) error {
	tok := ""
	if t := os.Getenv("HF_TOKEN"); t != "" {
		tok = "-e HF_TOKEN=" + t + " "
	}
	cmd := fmt.Sprintf("docker rm -f rayo >/dev/null 2>&1; docker run -d --name rayo --gpus all -p 127.0.0.1:%d:%d "+
		"-v $HOME/.cache/rayo:/root/.cache %s%s %s", port, port, tok, image, llamaArgs(repo, quant, file, ctx, cpuMoe, "0.0.0.0"))
	out, err := exec.Command("ssh", "-p", p, "-o", "StrictHostKeyChecking=accept-new", user+"@"+host, cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("no pude arrancar el contenedor en %s: %s", host, truncate(string(out), 300))
	}
	return nil
}

func getEndpoint(s *State) *endpoint {
	ep, _ := getEndpointErr(s)
	return ep
}

func getEndpointErr(s *State) (*endpoint, error) {
	if s.Provider == "ssh" {
		return &endpoint{Status: "running", Host: fmt.Sprint(s.Ref["host"]), Port: fmt.Sprint(s.Ref["port"]),
			User: fmt.Sprint(s.Ref["user"]), Log: "docker"}, nil
	}
	in, err := showInstance(refID(s))
	if err != nil || in == nil {
		return nil, err
	}
	ep := &endpoint{Status: in.Status, User: "root", Log: "file"}
	ep.Host, ep.Port = in.sshTarget()
	return ep, nil
}

func refID(s *State) int {
	if f, ok := s.Ref["id"].(float64); ok {
		return int(f)
	}
	return 0
}

func destroy(s *State) error {
	if s.Provider == "ssh" {
		exec.Command("ssh", "-p", fmt.Sprint(s.Ref["port"]), fmt.Sprint(s.Ref["user"])+"@"+fmt.Sprint(s.Ref["host"]), "docker rm -f rayo").Run()
		fmt.Println("Contenedor detenido. OJO: apaga la maquina en el panel de tu proveedor para dejar de pagar.")
		return nil
	}
	id := refID(s)
	if err := destroyInstance(id); err != nil {
		in, e2 := showInstance(id)
		if e2 == nil && in == nil {
			return nil
		}
		return err
	}
	return nil
}

func cmdStatus() {
	s := loadState()
	if s == nil {
		fmt.Println("sin instancia activa.")
		return
	}
	ep := getEndpoint(s)
	if ep == nil || ep.Status == "" || ep.Status == "exited" {
		closeTunnel()
		recordSession(s, 0, false)
		os.Remove(statePth)
		sec, cost := sessionCost(s, 0)
		fmt.Println("la instancia ya no existe (se destruyo sola por inactividad o la borraste).")
		fmt.Printf("Duro como maximo %s: costo estimado como maximo ~$%.2f.\n", elapsed(sec), cost)
		return
	}
	sec, cost := sessionCost(s, 0)
	fmt.Printf("[%s] %s | %s\n", s.Provider, s.Model, ep.Status)
	fmt.Printf("encendida hace %s a $%.2f/h\n", elapsed(sec), s.Price)
	fmt.Printf("costo hasta ahora ~$%.2f  (si la apagas ahora, pagas eso)\n", cost)
	st := apiState(s.Port, s.Path)
	if st == "down" && ep.Status == "running" && ep.Host != "" {
		// El tunel puede haberse caido: lo reabrimos solos en vez de pedirte que lo hagas.
		if ok, _ := openTunnelErr(ep.Host, ep.Port, ep.User, s.Port); ok {
			fmt.Println("(el tunel estaba caido; lo reabri)")
			st = apiState(s.Port, s.Path)
		}
	}
	switch st {
	case "ready":
		fmt.Println("API: lista")
	case "loading":
		fmt.Println("API: el modelo se esta cargando (es normal los primeros minutos). Espera y repite `rayo status`.")
	default:
		if ep.Status == "running" {
			fmt.Println("API: no responde. El servidor aun arranca o falla; mira `rayo logs`.")
		} else {
			fmt.Printf("API: aun no, la maquina esta en estado '%s' (descargando la imagen). Espera unos minutos.\n", ep.Status)
		}
	}
}

func cmdLogs() {
	s := loadState()
	if s == nil {
		die("sin instancia activa.")
	}
	ep := getEndpoint(s)
	if ep == nil || ep.Host == "" {
		die("la instancia no esta accesible.")
	}
	fmt.Println(remoteLog(ep, 40))
}

func cmdDown() {
	s := loadState()
	if s == nil {
		closeTunnel()
		fmt.Println("sin instancia activa (tunel cerrado).")
		return
	}
	closeTunnel()
	end := now()
	fmt.Println("Destruyendo la GPU...")
	if err := destroy(s); err != nil {
		die("no pude confirmar que la GPU se destruyo (%v). Sigue cobrando: revisa https://cloud.vast.ai/instances/ y destruyela ahi. Rayo conserva el estado; reintenta con `rayo down`.", err)
	}
	fmt.Println("GPU destruida.")
	recordSession(s, end, true)
	os.Remove(statePth)
	sec, cost := sessionCost(s, end)
	fmt.Println("\nResumen de la sesion")
	fmt.Printf("  modelo:   %s\n", s.Model)
	fmt.Printf("  duracion: %s (cuenta desde que se creo, incluye la descarga del modelo)\n", elapsed(sec))
	fmt.Printf("  precio:   $%.2f/h\n", s.Price)
	fmt.Printf("  costo:    ~$%.2f\n", cost)
	fmt.Println("Es una estimacion por tiempo. Vast cobra por segundo y suma almacenamiento y trafico; el monto exacto")
	fmt.Println("esta en su panel de facturacion. `rayo history` muestra tus sesiones y el total.")
}

func cmdReconnect() {
	s := loadState()
	if s == nil {
		die("no hay GPU activa. Usa `rayo up` para crear una.")
	}
	ep := getEndpoint(s)
	if ep == nil || ep.Host == "" {
		die("la instancia no esta accesible; mira `rayo status`.")
	}
	fwd := s.Port
	if fwd == 0 {
		fwd = port
	}
	ok, msg := openTunnelErr(ep.Host, ep.Port, ep.User, fwd)
	if !ok {
		die("no pude abrir el tunel SSH: %s", msg)
	}
	if msg != "" {
		fmt.Println("Aviso:", msg)
	}
	switch apiState(fwd, s.Path) {
	case "ready":
		fmt.Printf("tunel abierto en localhost:%d. Lista.\n", fwd)
	case "loading":
		fmt.Printf("tunel abierto en localhost:%d. El modelo esta cargando; espera unos minutos y mira `rayo status`.\n", fwd)
	default:
		fmt.Printf("tunel abierto en localhost:%d. El servidor no responde todavia; mira `rayo logs`.\n", fwd)
	}
}

func cmdHistory() {
	b, err := os.ReadFile(filepath.Join(stateDir, "history.json"))
	var hist []histEntry
	if err != nil || json.Unmarshal(b, &hist) != nil || len(hist) == 0 {
		fmt.Println("sin sesiones registradas todavia.")
		return
	}
	start := 0
	if len(hist) > 15 {
		start = len(hist) - 15
	}
	total := 0.0
	for _, h := range hist {
		total += h.Costo
	}
	for _, h := range hist[start:] {
		mark := ""
		if !h.Exacto {
			mark = " (maximo: se destruyo sola antes)"
		}
		fmt.Printf("%s  %4d min  ~$%.2f  %s%s\n", h.Fecha, h.Minutos, h.Costo, h.Modelo, mark)
	}
	fmt.Printf("\nTotal estimado en %d sesiones: ~$%.2f\n", len(hist), total)
	fmt.Println("El monto exacto esta en la facturacion de Vast (suma almacenamiento y trafico).")
}

func cmdRun(args []string) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		die("uso: rayo run claude | rayo run aider | rayo run -- <comando>")
	}
	if args[0] == "aider" {
		args = append([]string{"aider", "--model", "openai/" + alias}, args[1:]...)
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		die("no encontre `%s` en el PATH", args[0])
	}
	if !apiReady(port, "") {
		fmt.Fprintln(os.Stderr, "! la API local no responde (rayo up termino y el tunel sigue abierto?)")
	}
	env := os.Environ()
	for k, v := range clientEnv(args[0] == "claude") {
		env = append(env, k+"="+v)
	}
	if err := syscall.Exec(path, args, env); err != nil {
		die("%v", err)
	}
}

// waitInstance espera a que la instancia este corriendo y abre el tunel, mostrando el estado.
func waitInstance(st *State, fwd int) *endpoint {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() {
		<-sig
		fmt.Println("\nInterrumpido. La GPU sigue encendida y cobrando.")
		fmt.Println("  Para seguir: `rayo` y elige Continuar.   Para apagarla: `rayo down`.")
		os.Exit(130)
	}()
	t, last := time.Now(), ""
	warned := false
	fmt.Println("  Esto tarda de 3 a 10 minutos: la GPU descarga la imagen de llama.cpp y el modelo. No esta trabado.")
	for time.Since(t) < 20*time.Minute {
		ep, qerr := getEndpointErr(st)
		status := "esperando a Vast"
		if qerr != nil {
			status = "no pude consultar Vast: " + truncate(qerr.Error(), 160)
		} else if ep == nil {
			if time.Since(t) < 90*time.Second {
				status = "Vast esta registrando la instancia"
			} else {
				status = "Vast no encuentra la instancia (puede haberse caido; prueba `rayo status`)"
			}
		}
		if ep != nil {
			status = ep.Status
			switch status {
			case "":
				status = "creando"
			case "loading":
				status = "cargando (descargando la imagen y el modelo)"
			}
			if ep.Status == "running" && ep.Host != "" && openTunnel(ep.Host, ep.Port, ep.User, fwd) {
				signal.Stop(sig)
				return ep
			}
		}
		if status != last {
			d := int(time.Since(t).Seconds())
			fmt.Printf("  [%02d:%02d] estado de la instancia: %s\n", d/60, d%60, status)
			last = status
		}
		if int(time.Since(t).Seconds())%30 < 5 && time.Since(t) > 20*time.Second && status == last && status != "running" {
			d := int(time.Since(t).Seconds())
			fmt.Printf("  [%02d:%02d] sigue esperando (%s)...\n", d/60, d%60, status)
		}
		if !warned && time.Since(t) > 6*time.Minute {
			warned = true
			fmt.Println("  Tarda mas de lo normal (algunas maquinas descargan la imagen lento o no sirven).")
			fmt.Println("  Puedes esperar, o cortar con Ctrl+C y correr `rayo down` para no pagar mas.")
		}
		time.Sleep(5 * time.Second)
	}
	die("la instancia no arranco a tiempo. Destruyela con `rayo down` y prueba otra oferta (sube --max-price).")
	return nil
}

func cmdEnv(args []string) {
	fs := flag.NewFlagSet("env", flag.ExitOnError)
	dotenv := fs.Bool("dotenv", false, "formato KEY=valor (para archivos .env) en vez de export")
	docker := fs.Bool("docker", false, "URL para herramientas que corren en Docker (host.docker.internal)")
	urlVar := fs.String("base-url-var", "", "nombre de la variable de la URL en tu herramienta")
	keyVar := fs.String("key-var", "", "nombre de la variable de la clave")
	modelVar := fs.String("model-var", "", "nombre de la variable del modelo")
	parseFlags(fs, args)
	host := "127.0.0.1"
	if *docker {
		host = "host.docker.internal"
	}
	url := fmt.Sprintf("http://%s:%d/v1", host, port)
	vars := [][2]string{}
	if *urlVar != "" || *keyVar != "" || *modelVar != "" {
		if *urlVar != "" {
			vars = append(vars, [2]string{*urlVar, url})
		}
		if *keyVar != "" {
			vars = append(vars, [2]string{*keyVar, "sk-local"})
		}
		if *modelVar != "" {
			vars = append(vars, [2]string{*modelVar, alias})
		}
	} else {
		vars = [][2]string{{"OPENAI_BASE_URL", url}, {"OPENAI_API_BASE", url}, {"OPENAI_API_KEY", "sk-local"}, {"OPENAI_MODEL", alias}}
		if !*docker {
			e := clientEnv(false)
			keys := make([]string, 0)
			for k := range e {
				if strings.HasPrefix(k, "ANTHROPIC_") {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			for _, k := range keys {
				vars = append(vars, [2]string{k, e[k]})
			}
		}
	}
	for _, kv := range vars {
		if *dotenv {
			fmt.Printf("%s=%s\n", kv[0], kv[1])
		} else {
			fmt.Printf("export %s=%s\n", kv[0], kv[1])
		}
	}
	if *docker {
		fmt.Fprintln(os.Stderr, "\nPara que un contenedor llegue al modelo:")
		fmt.Fprintln(os.Stderr, "  1) rayo reconnect --bind 172.17.0.1      (IP del puente docker0; revisa la tuya con `ip addr show docker0`)")
		fmt.Fprintln(os.Stderr, "  2) en su docker-compose.yml, bajo el servicio:  extra_hosts: [\"host.docker.internal:host-gateway\"]")
	}
}
