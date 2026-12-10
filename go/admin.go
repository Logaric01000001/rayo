package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const releaseBase = "https://github.com/Logaric01000001/rayo/releases/latest/download/"

func cmdUpdate() {
	exe, err := os.Executable()
	if err != nil {
		die("no pude ubicar el ejecutable: %v", err)
	}
	name := fmt.Sprintf("rayo-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fmt.Println("Descargando la ultima version...")
	resp, err := http.Get(releaseBase + name)
	if err != nil || resp.StatusCode != 200 {
		die("no pude descargar %s (hay un release publicado en GitHub?)", releaseBase+name)
	}
	defer resp.Body.Close()
	tmp := exe + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		die("no puedo escribir en %s: %v", filepath.Dir(exe), err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		die("la descarga se corto: %v", err)
	}
	f.Close()
	if err := os.Rename(tmp, exe); err != nil {
		die("no pude reemplazar el ejecutable: %v", err)
	}
	fmt.Println("Listo. Ejecuta `rayo --version` para ver la version.")
}

func cmdUninstall() {
	if loadState() != nil {
		die("tienes una GPU activa. Corre `rayo down` primero para no seguir pagando.")
	}
	a := strings.ToLower(strings.TrimSpace(readLine("Esto borra el estado de Rayo y su entrada en OpenCode, y borra el programa. Continuar? [s/N]: ", "", false)))
	if a != "s" && a != "si" && a != "y" {
		fmt.Println("Cancelado.")
		return
	}
	os.RemoveAll(stateDir)
	if b, err := os.ReadFile(ocConfig); err == nil {
		var cfg map[string]any
		if json.Unmarshal(b, &cfg) == nil {
			if ag, ok := cfg["agent"].(map[string]any); ok {
				delete(ag, "rayo")
			}
			os.Remove(filepath.Join(filepath.Dir(ocConfig), "rayo-prompt.txt"))
			if pv, ok := cfg["provider"].(map[string]any); ok {
				if _, had := pv["vast"]; had {
					delete(pv, "vast")
					out, _ := json.MarshalIndent(cfg, "", "  ")
					os.WriteFile(ocConfig, out, 0o644)
					fmt.Println("Quitado el proveedor 'vast' de opencode.json.")
				}
			}
		} else {
			fmt.Printf("No pude editar %s; quita a mano el proveedor 'vast'.\n", ocConfig)
		}
	}
	fmt.Println("Pendiente a mano, si lo usaste:")
	fmt.Println("  - Hermes:   hermes config set model.provider <otro proveedor>")
	fmt.Println("  - OpenClaw: openclaw config unset models.providers.rayo")
	fmt.Println("  - Vast:     borra tu API key y tu clave SSH en la cuenta de Vast")
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe)
		fmt.Println("Programa borrado:", exe)
	}
}
