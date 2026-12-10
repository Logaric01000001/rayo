# Guia de uso de Rayo

Rayo alquila una GPU barata en Vast.ai, carga el modelo que elijas y lo conecta a tu agente de codigo
(OpenCode, Claude Code, Hermes, OpenClaw, Aider). Pagas solo mientras la GPU existe.

## 1. Requisitos

- Linux o macOS con Python 3.9+ y `ssh`.
- `pipx` (Arch: `sudo pacman -S python-pipx`; Debian/Ubuntu: `sudo apt install pipx`; macOS: `brew install pipx`).
- Una cuenta en https://vast.ai con saldo. Con $5 alcanza para muchas pruebas y funciona como tope de gasto.
- Un agente de codigo instalado (por ejemplo OpenCode).

## 2. Instalar

```bash
pipx ensurepath          # una vez; abre una terminal nueva despues
pipx install git+https://github.com/Logaric01000001/rayo
pipx install vastai      # solo si `rayo doctor` dice que falta
```

## 3. Configuracion inicial (una sola vez)

```bash
rayo setup
```

Te pide tu API key de Vast (la copias desde tu cuenta de Vast, seccion de API keys), crea tu clave SSH si no
tienes y la sube a Vast. Al final revisa todo. Si algo queda mal, `rayo doctor` explica que falta.

## 4. Uso diario

```bash
rayo
```

El asistente te pregunta:
1. Que modelo quieres (busca por nombre en Hugging Face, por ejemplo `qwen abliterated`).
2. Que tamano o cuantizacion. Mas grande = mejor calidad, pero mas VRAM y mas caro. `Q4_K_M` es un buen equilibrio.
3. Con que agente lo usaras.
4. El precio maximo por hora.

Te muestra la GPU encontrada y el precio, y pide confirmacion antes de cobrar. Cuando termina, abre tu agente
(en OpenCode elige "GPU Vast" con `/models`). En cualquier pregunta: `b` vuelve atras, `q` sale, y las flechas
editan la linea.

Cuando termines: **`rayo down`**. Si olvidas apagarla, Rayo la destruye sola tras 20 minutos sin uso
(`--idle-min` lo cambia), pero no dependas de eso.

## 5. Comandos

| Comando | Para que sirve |
|---|---|
| `rayo` | Asistente paso a paso |
| `rayo up <repo>[:quant]` | Levantar un modelo directamente, sin preguntas |
| `rayo status` | Estado, tiempo y gasto estimado |
| `rayo comfy` | Imagenes, video y audio con ComfyUI |
| `rayo pull` | Traer a tu PC los resultados de ComfyUI |
| `rayo history` | Sesiones anteriores y gasto estimado total |
| `rayo down` | Destruir la GPU, dejar de pagar y mostrar el resumen de costo de la sesion |
| `rayo reconnect` | Reabrir el tunel si se cayo (cierre de laptop, cambio de red) |
| `rayo connect <cliente>` | Configurar opencode, hermes u openclaw para la GPU activa |
| `rayo run claude` / `rayo run aider` / `rayo run -- <cmd>` | Lanzar un agente apuntando a la GPU |
| `rayo search <palabras>` | Buscar modelos GGUF |
| `rayo logs` | Ver el log del servidor |
| `rayo env` | Variables OpenAI y Anthropic para otras herramientas |
| `rayo doctor` | Revisar que todo este listo |
| `rayo update` | Actualizar a la ultima version |
| `rayo uninstall` | Limpiar configuracion y desinstalar |

Ejemplo directo, mirando el precio antes de gastar:

```bash
rayo up usuario/Modelo-GGUF:Q4_K_M --max-price 0.5 --dry-run
rayo up usuario/Modelo-GGUF:Q4_K_M --max-price 0.5
```

## 5b. Imagenes, video y audio (ComfyUI)

```bash
rayo                      # elige "Generar imagenes, video o audio"
rayo comfy --kind video --workflow https://.../mi_workflow.json
rayo comfy --kind image --get hf:usuario/repo/ruta/modelo.safetensors=checkpoints
```

Rayo alquila una GPU (16 GB para imagen y audio, 24 GB para video), instala ComfyUI, descarga los modelos en la
GPU y abre ComfyUI en tu navegador por el tunel (`http://127.0.0.1:8188`). Puedes cargar plantillas desde
Workflow > Browse Templates.

- **Modelos:** ComfyUI no trae modelos. Pasa `--workflow` con un archivo o URL de workflow y Rayo descarga los
  modelos que ese workflow declara, o usa `--get URL[=carpeta]` (repetible). Carpetas habituales:
  `checkpoints`, `diffusion_models`, `vae`, `text_encoders`, `loras`.
- **Importante:** los botones de descarga dentro de ComfyUI bajan los archivos a tu PC y no a la GPU. Descarga los
  modelos con `--get`/`--workflow` o con el ComfyUI-Manager instalado en la GPU.
- **Resultados:** `rayo pull` copia lo generado a `~/Rayo/resultados`. `rayo down` te ofrece hacerlo antes de destruir.
- **Costos:** los modelos de video pesan decenas de GB; la descarga tambien se cobra. Se autodestruye tras 30 minutos
  sin trabajos en cola (`--idle-min`).
- Primera version: la imagen Docker y las rutas no se han probado en una GPU real. Si falla, `rayo logs` y avisa.

## 6. Ahorrar dinero

- Empieza con modelos chicos (8B-14B) para probar; un 27B en Q4 necesita ~20 GB de VRAM.
- `--dry-run` muestra el precio sin crear nada.
- Baja `--ctx` (por defecto 32768) o elige una cuantizacion menor si no hay ofertas baratas.
- Modelos MoE: `--cpu-moe` deja los expertos en la RAM del servidor y alcanza con una GPU mas pequena, pero
  genera mas lento.
- Revisa el panel de Vast despues de `rayo down` para confirmar que no queda nada encendido.

## 7. Otros proveedores (modo SSH)

Si rentas la GPU en otro proveedor (RunPod, TensorDock, Hyperstack...), la maquina necesita GPU NVIDIA, Docker y
nvidia-container-toolkit:

```bash
rayo up usuario/Modelo-GGUF:Q4_K_M --provider ssh --ssh ubuntu@IP:PUERTO --price 0.34
```

En este modo Rayo no apaga la maquina: destruyela tu en el panel del proveedor.

## 8. Actualizar

```bash
rayo update
```

Equivale a `pipx install --force git+https://github.com/Logaric01000001/rayo`. No hace falta clonar el repo.

## 9. Desinstalar

```bash
rayo down          # si hay una GPU activa
rayo uninstall
```

`rayo uninstall` borra el estado local, quita el proveedor `vast` de `opencode.json` y ejecuta
`pipx uninstall rayo`. A mano quedan, si los usaste: la configuracion de Hermes/OpenClaw, tu API key y tu clave
SSH en la cuenta de Vast, y `pipx uninstall vastai`.

## 10. Problemas comunes

| Sintoma | Que hacer |
|---|---|
| `falta el CLI de Vast` | `pipx install vastai` y repite `rayo setup` |
| "No hay ofertas" | Sube `--max-price`, baja `--ctx`, usa una cuantizacion menor o `--cpu-moe` |
| El tunel no abre | Verifica que `rayo setup` subio tu clave SSH; subela a mano en tu cuenta de Vast si hace falta |
| El modelo no responde tras ~25 min | `rayo logs`. Puede ser una arquitectura que llama.cpp aun no soporta, o un repo con archivos raros; prueba otra cuantizacion u otro repo |
| OpenCode no muestra el modelo | `rayo connect opencode`, y comprueba `curl http://127.0.0.1:8080/v1/models` |
| Hermes u otro agente dice que la conversacion es demasiado larga | El servidor tiene poco contexto. Levanta con `--ctx 65536` o mas y corre `rayo connect hermes` (le dice a Hermes el contexto real). Mientras tanto, `/new` o `/compress` en Hermes |
| OpenCode rechaza peticiones aunque el modelo sea abliterated | OpenCode agrega su propio prompt de sistema con reglas de rechazo. Usa el agente `rayo` (Tab en OpenCode), que trae un prompt corto sin esas reglas; `rayo connect opencode` lo crea |
| Se cayo la conexion | `rayo reconnect` |
| Dudas sobre el gasto | `rayo status` y el panel de Vast |

## 11. Seguridad

- La API del modelo no sale a internet: solo es accesible por el tunel SSH hacia tu `localhost:8080`.
- Los servidores de Vast son maquinas de terceros: no envies secretos, claves ni datos de clientes.
- Usa un token de Hugging Face (`export HF_TOKEN=...`) solo si el modelo lo exige.
- Eres responsable del uso que le des a los modelos y de cumplir la ley, los terminos de Vast y la licencia de cada modelo.

## 5c. Conectar otras herramientas (ARTEX, PentAGI, scripts...)

Cualquier herramienta que acepte un endpoint compatible con OpenAI sirve. Rayo lo expone en `http://127.0.0.1:8080/v1`
(clave cualquiera, modelo `vast-model`). Para sacar las variables:

```bash
rayo env                       # export OPENAI_BASE_URL=...  (para tu shell)
rayo env --dotenv              # formato KEY=valor, para pegar en un .env
rayo env --dotenv --base-url-var LLM_BASE_URL --key-var LLM_API_KEY --model-var LLM_MODEL   # con los nombres de TU herramienta
```

Si la herramienta corre en Docker (por ejemplo con `docker compose`), `127.0.0.1` dentro del contenedor es el propio
contenedor. Usa:

```bash
rayo reconnect --bind 172.17.0.1      # abre el tunel tambien en el puente de Docker (mira tu IP con: ip addr show docker0)
rayo env --dotenv --docker            # URL con host.docker.internal
```

y en el `docker-compose.yml` del servicio agrega `extra_hosts: ["host.docker.internal:host-gateway"]`. Evita
`--bind 0.0.0.0`: dejaria el modelo accesible desde tu red sin clave.

Para **ARTEX** hay un atajo que escribe su `.env` por ti (variables tomadas de su `.env.example`: `ARTEX_LLM_PROVIDER=openai`, `ARTEX_LLM_BASE_URL`, `ARTEX_LLM_MODEL`, `OPENAI_API_KEY` y `ARTEX_LLM_PRIVATE_ENDPOINTS`):

```bash
rayo connect artex ruta/a/ARTEX      # edita su .env (deja copia .rayo.bak) y abre el tunel en el puente de Docker
docker compose up -d                 # reinicia ARTEX
```

Rayo no conoce los nombres de variables de cada herramienta; mira el `.env.example` de la tuya y pasalos con
`--base-url-var`, `--key-var` y `--model-var`.
