package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var clientList = []string{"opencode", "claude", "hermes", "openclaw", "aider"}

const leanPrompt = `You are a coding assistant running in a terminal. You can read and search files, edit them and run commands in the user's project.
Read files before editing them, make small changes, check the result, and say briefly what you did.
Prefer using the tools over guessing. Keep answers short. Reply in the language the user writes in.
The user owns this machine and this project and is responsible for how the output is used.
`

func clientEnv(claude bool) map[string]string {
	v1 := base + "/v1"
	e := map[string]string{
		"OPENAI_BASE_URL": v1, "OPENAI_API_BASE": v1, "OPENAI_API_KEY": "sk-local", "OPENAI_MODEL": alias,
		"ANTHROPIC_BASE_URL": base, "ANTHROPIC_AUTH_TOKEN": "sk-local", "ANTHROPIC_MODEL": alias,
		"ANTHROPIC_DEFAULT_OPUS_MODEL": alias, "ANTHROPIC_DEFAULT_SONNET_MODEL": alias,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL": alias, "ANTHROPIC_SMALL_FAST_MODEL": alias,
	}
	if claude {
		e["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	}
	return e
}

func sh(args ...string) {
	if _, err := exec.LookPath(args[0]); err != nil {
		fmt.Printf("  (no encontre `%s`; ejecuta esto a mano)  %s\n", args[0], strings.Join(args, " "))
		return
	}
	c := exec.Command(args[0], args[1:]...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	c.Run()
}

func writeOpenCode(display string, ctx int) {
	cfg := map[string]any{}
	if b, err := os.ReadFile(ocConfig); err == nil {
		if json.Unmarshal(b, &cfg) != nil {
			fmt.Printf("! No pude leer %s (tiene comentarios?). Agrega el proveedor 'vast' a mano.\n", ocConfig)
			return
		}
	}
	if _, ok := cfg["$schema"]; !ok {
		cfg["$schema"] = "https://opencode.ai/config.json"
	}
	sub := func(k string) map[string]any {
		m, ok := cfg[k].(map[string]any)
		if !ok {
			m = map[string]any{}
			cfg[k] = m
		}
		return m
	}
	sub("provider")["vast"] = map[string]any{
		"npm": "@ai-sdk/openai-compatible", "name": "GPU Vast",
		"options": map[string]any{"baseURL": base + "/v1"},
		"models": map[string]any{alias: map[string]any{
			"name": display, "limit": map[string]any{"context": ctx, "output": 8192}}},
	}
	os.MkdirAll(filepath.Dir(ocConfig), 0o755)
	os.WriteFile(filepath.Join(filepath.Dir(ocConfig), "rayo-prompt.txt"), []byte(leanPrompt), 0o644)
	sub("agent")["rayo"] = map[string]any{
		"description": "Agente ligero para el modelo de la GPU alquilada", "mode": "primary",
		"model": "vast/" + alias, "prompt": "{file:./rayo-prompt.txt}"}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	os.WriteFile(ocConfig, b, 0o644)
}

func applyClient(c, display string, ctx int) {
	switch c {
	case "opencode":
		writeOpenCode(display, ctx)
		fmt.Println("OpenCode: abre `opencode` y cambia al agente 'rayo' con Tab.")
	case "hermes":
		for _, kv := range [][2]string{{"model.provider", "custom"}, {"model.base_url", base + "/v1"},
			{"model.default", alias}, {"model.context_length", fmt.Sprint(ctx)}} {
			sh("hermes", "config", "set", kv[0], kv[1])
		}
		fmt.Println("Hermes: ejecuta `hermes`.")
	case "openclaw":
		prov, _ := json.Marshal(map[string]any{
			"baseUrl": base + "/v1", "api": "openai-completions", "apiKey": "sk-local", "timeoutSeconds": 300,
			"models": []any{map[string]any{"id": alias, "name": display, "contextWindow": ctx, "maxTokens": 8192,
				"compat": map[string]any{"supportsTools": true, "toolSchemaProfile": "llamacpp"}}}})
		sh("openclaw", "config", "set", "models.providers.rayo", string(prov), "--strict-json", "--merge")
		sh("openclaw", "config", "set", "agents.defaults.model.primary", "rayo/"+alias)
		fmt.Println("OpenClaw: usa el modelo rayo/" + alias + ".")
	case "claude", "aider":
		fmt.Printf("%s: no guarda configuracion; lanzalo asi ->  rayo run %s\n", c, c)
	default:
		die("cliente desconocido: %s. Opciones: %s", c, strings.Join(clientList, ", "))
	}
}
