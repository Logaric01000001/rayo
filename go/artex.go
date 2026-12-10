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

// connectArtex configura ARTEX para usar el modelo de Rayo.
func connectArtex(args []string) {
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
