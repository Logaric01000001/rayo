package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// docker0IP devuelve la IP del puente por defecto de Docker, o "".
func docker0IP() string {
	ifc, err := net.InterfaceByName("docker0")
	if err != nil {
		return ""
	}
	addrs, _ := ifc.Addrs()
	for _, a := range addrs {
		if ip, _, err := net.ParseCIDR(a.String()); err == nil && ip.To4() != nil {
			return ip.String()
		}
	}
	return ""
}

// updateDotenv cambia (o agrega) las claves en un .env sin tocar el resto. Deja una copia .rayo.bak.
func updateDotenv(path string, vars [][2]string) error {
	var lines []string
	if b, err := os.ReadFile(path); err == nil {
		os.WriteFile(path+".rayo.bak", b, 0o600)
		lines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	}
	done := map[string]bool{}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		for _, kv := range vars {
			if strings.HasPrefix(t, kv[0]+"=") || strings.HasPrefix(t, "# "+kv[0]+"=") || strings.HasPrefix(t, "#"+kv[0]+"=") {
				lines[i] = kv[0] + "=" + kv[1]
				done[kv[0]] = true
				break
			}
		}
	}
	for _, kv := range vars {
		if !done[kv[0]] {
			lines = append(lines, kv[0]+"="+kv[1])
		}
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// findArtexDir busca la carpeta de ARTEX: la indicada, la actual, o subiendo desde donde este el comando `artex`.
func findArtexDir(explicit string) string {
	isDir := func(d string) bool {
		return fileExists(filepath.Join(d, ".env")) || fileExists(filepath.Join(d, ".env.example")) ||
			fileExists(filepath.Join(d, "docker-compose.yml"))
	}
	if explicit != "" {
		return explicit
	}
	if cwd, err := os.Getwd(); err == nil && isDir(cwd) {
		return cwd
	}
	if p, err := exec.LookPath("artex"); err == nil {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		d := filepath.Dir(p)
		for i := 0; i < 5; i++ {
			if isDir(d) {
				return d
			}
			d = filepath.Dir(d)
		}
	}
	for _, n := range []string{"ARTEX", "artex", "Artex"} {
		if d := filepath.Join(home, n); isDir(d) {
			return d
		}
	}
	return ""
}

// connectArtexSystemd configura ARTEX cuando corre como servicio systemd de usuario (binario en el host).
// Escribe un drop-in, sin tocar el archivo de la unidad. Las variables de LLM de ARTEX vienen del entorno.
func connectArtexSystemd(remove bool) {
	dir := filepath.Join(home, ".config", "systemd", "user", "artex.service.d")
	conf := filepath.Join(dir, "rayo.conf")
	if remove {
		if err := os.Remove(conf); err != nil && !os.IsNotExist(err) {
			die("no pude borrar %s: %v", conf, err)
		}
		exec.Command("systemctl", "--user", "daemon-reload").Run()
		fmt.Println("Quite la configuracion de Rayo de ARTEX. Aplica con: artex rest")
		return
	}
	ep := fmt.Sprintf("127.0.0.1:%d", port)
	body := "# Generado por rayo connect artex. Se quita con: rayo connect artex --quitar\n[Service]\n" +
		"Environment=ARTEX_LLM_PROVIDER=openai\n" +
		fmt.Sprintf("Environment=ARTEX_LLM_BASE_URL=http://%s/v1\n", ep) +
		"Environment=ARTEX_LLM_MODEL=" + alias + "\n" +
		"Environment=OPENAI_API_KEY=sk-local\n" +
		"Environment=ARTEX_LLM_PRIVATE_ENDPOINTS=" + ep + "\n"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		die("no pude crear %s: %v", dir, err)
	}
	if err := os.WriteFile(conf, []byte(body), 0o644); err != nil {
		die("no pude escribir %s: %v", conf, err)
	}
	if out, err := exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput(); err != nil {
		fmt.Printf("Aviso: systemctl --user daemon-reload fallo: %s\n", strings.TrimSpace(string(out)))
	}
	fmt.Println("ARTEX corre como servicio de usuario (systemd), directo en tu maquina.")
	fmt.Println("Escribi", conf, "(la unidad original no se toco).")
	if loadState() == nil {
		fmt.Println("No hay GPU activa todavia: crea una con `rayo` antes de usar ARTEX.")
	}
	fmt.Println("Aplica el cambio:  artex rest   (reinicia ARTEX; si hay tareas en curso, espera a que terminen)")
	fmt.Println("Si el modelo no aparece: revisa en la web de ARTEX (System > LLM) que no haya un perfil que mande sobre el entorno,")
	fmt.Println("o que la unidad no tenga un EnvironmentFile con ARTEX_LLM_* (ese pisa a Environment=).")
	fmt.Println("Para dejarlo como estaba: rayo connect artex --quitar")
}

// connectArtex configura ARTEX para usar el modelo de Rayo.
func connectArtex(args []string) {
	for _, a := range args {
		if a == "--quitar" {
			connectArtexSystemd(true)
			return
		}
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "artex.service")
	if (len(args) == 0 || args[0] == "systemd") && fileExists(unit) {
		connectArtexSystemd(false)
		return
	}
	arg := ""
	if len(args) > 0 {
		arg = expand(args[0])
	}
	dir := findArtexDir(arg)
	envPath := ".env"
	if dir != "" {
		envPath = filepath.Join(dir, ".env")
		if fi, err := os.Stat(arg); arg != "" && err == nil && !fi.IsDir() {
			envPath = arg
			dir = filepath.Dir(arg)
		}
		fmt.Println("Carpeta de ARTEX:", dir)
	} else {
		fmt.Println("No encontre la carpeta de ARTEX (ni con el comando `artex`). Dime donde esta: rayo connect artex RUTA")
	}
	docker := dir == "" || fileExists(filepath.Join(dir, "docker-compose.yml")) || fileExists(filepath.Join(dir, "compose.yml"))
	host := "host.docker.internal"
	if !docker {
		host = "127.0.0.1"
	}
	vars := [][2]string{
		{"ARTEX_LLM_PROVIDER", "openai"},
		{"ARTEX_LLM_BASE_URL", fmt.Sprintf("http://%s:%d/v1", host, port)},
		{"ARTEX_LLM_MODEL", alias},
		{"OPENAI_API_KEY", "sk-local"},
		{"ARTEX_LLM_PRIVATE_ENDPOINTS", fmt.Sprintf("%s:%d", host, port)},
	}
	if !fileExists(envPath) {
		fmt.Printf("No existe %s. Estas son las lineas para el .env de ARTEX:\n\n", envPath)
		for _, kv := range vars {
			fmt.Printf("%s=%s\n", kv[0], kv[1])
		}
		fmt.Println("\nTambien puedes ponerlo en la web de ARTEX (System > LLM): proveedor OpenAI, URL", vars[1][1], ", modelo", alias, ", clave cualquiera.")
	} else if err := updateDotenv(envPath, vars); err != nil {
		die("no pude escribir %s: %v", envPath, err)
	} else {
		fmt.Printf("Actualice %s (copia en %s.rayo.bak).\n", envPath, envPath)
	}
	if s := loadState(); s != nil {
		if docker {
			if ip := docker0IP(); ip != "" && s.Bind == "" {
				s.Bind = ip
				saveState(s)
				fmt.Printf("Abriendo el tunel tambien en el puente de Docker (%s), solo visible para tus contenedores.\n", ip)
				cmdReconnect()
			} else if ip == "" {
				fmt.Println("No encontre la interfaz docker0. Si ARTEX no llega al modelo: rayo reconnect --bind <IP del puente de Docker>.")
			}
		}
	} else {
		fmt.Println("No hay GPU activa todavia: crea una con `rayo`, y vuelve a correr `rayo connect artex`.")
	}
	fmt.Println("Reinicia ARTEX para que tome el .env:  artex down && artex up")
	if docker {
		fmt.Println("Si el contenedor no resuelve host.docker.internal, agrega al servicio en docker-compose.yml:")
		fmt.Println("  extra_hosts: [\"host.docker.internal:host-gateway\"]")
	}
	fmt.Println("Usa un modelo con buen soporte de herramientas y contexto de 64k o mas.")
}
