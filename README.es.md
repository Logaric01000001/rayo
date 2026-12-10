# Rayo

Corre **cualquier modelo GGUF** en una GPU alquilada barata ([Vast.ai](https://vast.ai)) y
conéctalo a [OpenCode](https://opencode.ai) con un solo comando. Sin SSH manual, sin editar
configuración, y solo pagas mientras la GPU existe.

```bash
rayo up usuario/Modelo-GGUF:Q4_K_M --ctx 32768 --max-price 0.8
# ... usa `opencode`, elige "GPU Vast" con /models ...
rayo down
```

## Binario en Go (vista previa)

Rayo se esta pasando a Go: un solo binario estatico, sin Python ni pipx, arranque instantaneo y habla directo con la
API de Vast (sin el CLI `vastai`). Tiene los mismos comandos que la version Python (asistente, setup, doctor, search,
up, comfy, pull, status, logs, down, history, connect, run, update, uninstall).

```bash
cd go && go build -o ~/.local/bin/rayo-go .     # requiere Go 1.21+
rayo-go --version
```

Cuando haya un release publicado tambien puedes usar `go/install.sh`. Hasta que se valide en hardware real, la version
Python de abajo sigue siendo la soportada.

## Inicio rápido (3 pasos, sin experiencia)

```bash
pipx install git+https://github.com/Logaric01000001/rayo   # 1. instalar
rayo setup                                               # 2. configuración guiada (una sola vez)
rayo                                                     # 3. responde unas preguntas y listo
```

Si escribes `rayo` sin nada más, un asistente te deja buscar un modelo por nombre, elegir el tamaño y tu agente de
código, ver el precio y confirmar. `rayo doctor` te dice qué falta. Al terminar: `rayo down`.

Guia completa (instalar, actualizar, desinstalar, problemas): [docs/GUIA.md](docs/GUIA.md)

## Instalación

```bash
pipx install git+https://github.com/Logaric01000001/rayo
vastai set api-key TU_API_KEY_DE_VAST
# sube tu clave SSH pública en https://cloud.vast.ai/manage-keys/
```

## Proveedores

- `vast` (por defecto): automático, busca la oferta más barata que quepa, la crea y la destruye. Se autodestruye tras `--idle-min` minutos sin uso (20 por defecto).
- `ssh`: cualquier máquina con GPU NVIDIA + Docker a la que entres por SSH (RunPod, TensorDock, Hyperstack, Lambda, tu servidor...). La alquilas y apagas tú en el panel del proveedor.

```bash
rayo up usuario/Modelo-GGUF:Q4_K_M --provider ssh --ssh ubuntu@1.2.3.4:2222 --price 0.34
```

## Ahorrar dinero

- `--dry-run`: muestra la oferta y el precio sin crear nada.
- Autodestrucción por inactividad (Vast).
- `--cpu-moe`: modelos MoE con los expertos en la RAM del host, así basta una GPU mucho más barata.
- Una cuantización o `--ctx` menor cabe en una GPU más barata.

## Imagenes, video y audio

`rayo comfy` (o la opcion del asistente) alquila una GPU, instala ComfyUI, descarga los modelos de tu workflow y
lo abre en el navegador. Los resultados se traen con `rayo pull`. Modo nuevo, sin probar aun en GPUs reales.

## Clientes (agentes de código)

Rayo sirve el modelo en `localhost:8080` con la API de OpenAI y la de Anthropic (`/v1/messages`), así que funciona con casi cualquier agente:

- **OpenCode**: `rayo up ... --client opencode` (por defecto) o `rayo connect opencode`.
- **Hermes Agent**: `rayo connect hermes`.
- **OpenClaw**: `rayo connect openclaw`.
- **Claude Code**: `rayo run claude`.
- **Aider**: `rayo run aider`.
- **Cualquier otro**: `rayo run -- <comando>` o `eval "$(rayo env)"`.

Puedes configurar varios a la vez: `--client opencode,hermes,openclaw`.

## Comandos

- `rayo up <repo-hf>[:cuantización]`: alquila la GPU, carga el modelo, abre el túnel y configura OpenCode.
- `rayo status`: estado, tiempo y dinero gastado.
- `rayo logs`: log del servidor.
- `rayo down`: cierra el túnel y **destruye** la instancia (deja de cobrar).

## Límites

- Solo GGUF (llama.cpp). Validado en una corrida completa (Vast.ai + llama.cpp + OpenCode); el apagado por inactividad y otros proveedores aún sin probar. Proveedores nativos de RunPod, Salad y TensorDock: pendientes.
- Los hosts de Vast son de terceros: no envíes secretos ni datos de clientes.
- Eres responsable del uso que le des a los modelos y de cumplir la ley y los términos de Vast y de cada modelo.

Licencia: MIT
