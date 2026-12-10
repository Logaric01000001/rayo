package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const releaseBase = "https://github.com/Logaric01000001/rayo/releases/latest/download/"

const repoURL = "https://github.com/Logaric01000001/rayo"

// updateFromSource compila la ultima version desde el codigo cuando no hay release publicado.
func updateFromSource(exe string) bool {
	if _, err := exec.LookPath("go"); err != nil {
		return false
	}
	if _, err := exec.LookPath("git"); err != nil {
		return false
	}
	fmt.Println("No hay release publicado; compilando desde el codigo (tarda ~30 s)...")
	tmp, err := os.MkdirTemp("", "rayo-src")
	if err != nil {
		return false
	}
	defer os.RemoveAll(tmp)
	if out, err := exec.Command("git", "clone", "-q", "--depth", "1", repoURL, tmp).CombinedOutput(); err != nil {
		fmt.Println("git clone fallo:", strings.TrimSpace(string(out)))
		return false
	}
	newExe := exe + ".new"
	c := exec.Command("go", "build", "-ldflags=-s -w", "-o", newExe, ".")
	c.Dir = filepath.Join(tmp, "go")
	c.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := c.CombinedOutput(); err != nil {
		fmt.Println("la compilacion fallo:", strings.TrimSpace(string(out)))
		os.Remove(newExe)
		return false
	}
	if err := os.Rename(newExe, exe); err != nil {
		fmt.Println("no pude reemplazar el ejecutable:", err)
		os.Remove(newExe)
		return false
	}
	return true
}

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
		if updateFromSource(exe) {
			fmt.Println("Listo. Ejecuta `rayo --version` para ver la version.")
			return
		}
		die("no pude descargar %s y tampoco compilar desde el codigo (hace falta `go` y `git`). Reinstala con el instalador de una linea del README.", releaseBase+name)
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
