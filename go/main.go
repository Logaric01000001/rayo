package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const usage = `rayo %s

  rayo up MODELO[:CUANT] [opciones]   crea la GPU, abre el tunel y configura tu cliente
  rayo status | logs | down           ver, leer logs, apagar y ver cuanto costo
  rayo reconnect                      reabre el tunel SSH
  rayo connect CLIENTE...             configura opencode, hermes, openclaw (claude/aider: rayo run)
  rayo run CLIENTE | -- COMANDO       ejecuta un cliente apuntando a la GPU
  rayo history | env | --version

Opciones de up: --ctx N --max-price USD --vram GB --idle-min N --cpu-moe --unverified
                --client a,b --provider vast|ssh --ssh user@host[:puerto] --price USD -y --dry-run
`

func main() {
	if len(os.Args) < 2 {
		fmt.Printf(usage, version)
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
		cmdReconnect()
	case "history":
		cmdHistory()
	case "env":
		keys := make([]string, 0)
		e := clientEnv(false)
		for k := range e {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("export %s=%s\n", k, e[k])
		}
	case "connect":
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
	default:
		die("comando desconocido: %s (prueba `rayo --help`). El asistente, comfy, setup y doctor siguen en la version Python.", cmd)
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
	ctx := fs.Int("ctx", 65536, "contexto en tokens")
	maxPrice := fs.Float64("max-price", 1.0, "USD/hora maximo")
	vram := fs.Float64("vram", 0, "forzar VRAM en GB")
	unver := fs.Bool("unverified", false, "incluir hosts no verificados")
	idle := fs.Int("idle-min", 20, "minutos sin uso antes de autodestruirse (0 = nunca)")
	cpuMoe := fs.Bool("cpu-moe", false, "expertos MoE en RAM")
	yes := fs.Bool("y", false, "no pedir confirmacion")
	dry := fs.Bool("dry-run", false, "solo mostrar oferta")
	pos := parseFlags(fs, args)
	if len(pos) == 0 {
		die("indica el modelo: rayo up usuario/modelo-GGUF:Q4_K_M  (para el asistente interactivo usa la version Python)")
	}
	model := pos[0]
	repo, quant, _ := strings.Cut(model, ":")
	if quant == "" {
		quant = "Q4_K_M"
	}
	if loadState() != nil && !*dry {
		die("ya hay una instancia activa. Usa `rayo status` o `rayo down` primero.")
	}

	var size, need, ram float64
	if *vram > 0 {
		need = *vram
	} else {
		sz, err := modelSizeGB(repo, quant)
		if err != nil {
			die("%v  (puedes forzar con --vram GB)", err)
		}
		size, need = sz, neededVRAM(sz, *ctx)
		fmt.Printf("modelo ~ %.1f GB -> VRAM estimada %.0f GB\n", size, need)
	}
	if *cpuMoe {
		if size == 0 {
			die("--cpu-moe necesita conocer el tamano del modelo; no lo combines con --vram")
		}
		ram = size*1.15 + 8
		need = 6 + float64(*ctx)/32768*3
		fmt.Printf("--cpu-moe: expertos en RAM (>=%.0f GB de RAM del host), GPU ~ %.0f GB.\n", ram, need)
	}
	if size == 0 {
		size = need
	}
	disk := int(size*1.5) + 30

	var price float64
	var offerID int
	var label string
	autodestroy := *prov == "vast"
	switch *prov {
	case "vast":
		o, err := findOffer(need, *maxPrice, !*unver, disk, ram)
		if err != nil {
			die("%v", err)
		}
		if o == nil {
			die("no hay ofertas <= $%.2f/h con %.0f GB de VRAM. Sube --max-price, baja --ctx, usa otra cuantizacion o prueba --cpu-moe.", *maxPrice, need)
		}
		offerID, price, label = o.ID, o.Price, fmt.Sprintf("%dx %s", o.NumGPUs, o.GPUName)
	case "ssh":
		if *sshT == "" {
			die("--provider ssh requiere --ssh usuario@host[:puerto]")
		}
		price, label = *priceF, "maquina propia "+*sshT
	default:
		die("proveedor desconocido: %s", *prov)
	}
	fmt.Printf("[%s] %s a $%.2f/h (~ $%.2f por 2 h de uso)\n", *prov, label, price, price*2)
	if *dry {
		fmt.Println("--dry-run: no se creo nada.")
		return
	}
	if !*yes && isTTY() {
		fmt.Print("Crear la GPU y empezar a pagar? [S/n]: ")
		var ans string
		fmt.Scanln(&ans)
		if a := strings.ToLower(strings.TrimSpace(ans)); a == "n" || a == "no" {
			fmt.Println("Cancelado, no se gasto nada.")
			return
		}
	}

	st := &State{Provider: *prov, Model: model, Ctx: *ctx, Price: price, T0: now()}
	if *prov == "vast" {
		id, err := createInstance(offerID, onstartScript(repo, quant, *ctx, *cpuMoe, *idle), "rayo", disk)
		if err != nil {
			die("no se creo la instancia: %v", err)
		}
		st.Ref = map[string]any{"id": id}
	} else {
		user, host, p := parseSSH(*sshT)
		if err := dockerRun(user, host, p, repo, quant, *ctx, *cpuMoe); err != nil {
			die("%v", err)
		}
		st.Ref = map[string]any{"user": user, "host": host, "port": p}
	}
	saveState(st)
	fmt.Println("instancia creada. Esperando a que arranque...")

	var ep *endpoint
	for i := 0; i < 240; i++ {
		ep = getEndpoint(st)
		if ep != nil && ep.Status == "running" && ep.Host != "" && openTunnel(ep.Host, ep.Port, ep.User, port) {
			break
		}
		ep = nil
		time.Sleep(5 * time.Second)
	}
	if ep == nil {
		die("la instancia no arranco a tiempo. Revisa `rayo status`; destruyela con `rayo down`.")
	}
	fmt.Printf("tunel abierto -> localhost:%d. Descargando/cargando el modelo (puede tardar varios minutos)...\n", port)

	t := time.Now()
	seen := ""
	for ready := false; !ready; {
		if time.Since(t) > 25*time.Minute {
			die("el modelo no respondio. Mira `rayo logs` (llama.cpp aun no soporta esta arquitectura?).")
		}
		if apiReady(port, "") {
			break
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
	for _, c := range strings.Split(*client, ",") {
		applyClient(strings.TrimSpace(c), filepath.Base(repo), *ctx)
	}
	if autodestroy && *idle > 0 {
		fmt.Printf("Cuesta $%.2f/h. Se autodestruye tras %d min sin uso.\n", price, *idle)
	} else {
		fmt.Printf("Cuesta $%.2f/h. Este proveedor NO se apaga solo: cuando termines, `rayo down` y apaga la maquina.\n", price)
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

func dockerRun(user, host, p, repo, quant string, ctx int, cpuMoe bool) error {
	tok := ""
	if t := os.Getenv("HF_TOKEN"); t != "" {
		tok = "-e HF_TOKEN=" + t + " "
	}
	cmd := fmt.Sprintf("docker rm -f rayo >/dev/null 2>&1; docker run -d --name rayo --gpus all -p 127.0.0.1:%d:%d "+
		"-v $HOME/.cache/rayo:/root/.cache %s%s %s", port, port, tok, image, llamaArgs(repo, quant, ctx, cpuMoe, "0.0.0.0"))
	out, err := exec.Command("ssh", "-p", p, "-o", "StrictHostKeyChecking=accept-new", user+"@"+host, cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("no pude arrancar el contenedor en %s: %s", host, truncate(string(out), 300))
	}
	return nil
}

func getEndpoint(s *State) *endpoint {
	if s.Provider == "ssh" {
		return &endpoint{Status: "running", Host: fmt.Sprint(s.Ref["host"]), Port: fmt.Sprint(s.Ref["port"]),
			User: fmt.Sprint(s.Ref["user"]), Log: "docker"}
	}
	id := refID(s)
	in, err := showInstance(id)
	if err != nil || in == nil {
		return nil
	}
	ep := &endpoint{Status: in.Status, User: "root", Log: "file"}
	ep.Host, ep.Port = in.sshTarget()
	if ep.Host == "" {
		ep.Host = ""
	}
	return ep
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
	if apiReady(s.Port, s.Path) {
		fmt.Println("API: lista")
	} else {
		fmt.Println("API: no responde (tunel caido o aun cargando; prueba `rayo reconnect`)")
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
	if !openTunnel(ep.Host, ep.Port, ep.User, fwd) {
		die("no pude abrir el tunel SSH.")
	}
	if apiReady(fwd, s.Path) {
		fmt.Printf("tunel abierto en localhost:%d. Lista.\n", fwd)
	} else {
		fmt.Printf("tunel abierto en localhost:%d. Aun no responde.\n", fwd)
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
