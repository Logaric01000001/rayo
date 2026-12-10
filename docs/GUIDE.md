# Rayo user guide

Rayo rents a cheap GPU on Vast.ai, loads the model you pick and connects it to your coding agent
(OpenCode, Claude Code, Hermes, OpenClaw, Aider). You pay only while the GPU exists.

## 1. Requirements

- Linux or macOS with Python 3.9+ and `ssh`.
- `pipx` (Arch: `sudo pacman -S python-pipx`; Debian/Ubuntu: `sudo apt install pipx`; macOS: `brew install pipx`).
- A https://vast.ai account with credit. $5 is enough for many tests and acts as a spending cap.
- A coding agent installed (for example OpenCode).

## 2. Install

```bash
pipx ensurepath          # once; open a new terminal afterwards
pipx install git+https://github.com/Logaric01000001/rayo
pipx install vastai      # only if `rayo doctor` says it is missing
```

## 3. First-time setup

```bash
rayo setup
```

It asks for your Vast API key (copy it from your Vast account), creates an SSH key if you have none and uploads
it to Vast. Then it checks everything. If something is wrong, `rayo doctor` explains what is missing.

## 4. Everyday use

```bash
rayo
```

The wizard asks for:
1. The model (searches Hugging Face by name, e.g. `qwen abliterated`).
2. The size / quantization. Bigger = better quality but more VRAM and more cost. `Q4_K_M` is a good balance.
3. Your coding agent.
4. The maximum price per hour.

It shows the GPU it found and the price, and asks for confirmation before billing starts. When it finishes, open
your agent (in OpenCode pick "GPU Vast" with `/models`). At any prompt: `b` goes back, `q` quits, arrow keys edit
the line.

When you are done run **`rayo down`**. If you forget, Rayo destroys the instance after 20 idle minutes
(`--idle-min` changes it), but do not rely on that.

## 5. Commands

| Command | Purpose |
|---|---|
| `rayo` | Step-by-step wizard |
| `rayo up <repo>[:quant]` | Start a model directly, no questions |
| `rayo status` | State, elapsed time and estimated cost |
| `rayo comfy` | Images, video and audio with ComfyUI |
| `rayo pull` | Copy ComfyUI results to your PC |
| `rayo history` | Past sessions and estimated total spend |
| `rayo down` | Destroy the GPU and stop paying |
| `rayo reconnect` | Reopen the tunnel if it dropped (laptop sleep, network change) |
| `rayo connect <client>` | Configure opencode, hermes or openclaw for the active GPU |
| `rayo run claude` / `rayo run aider` / `rayo run -- <cmd>` | Launch an agent pointed at the GPU |
| `rayo search <words>` | Search GGUF models |
| `rayo logs` | Show the server log |
| `rayo env` | OpenAI and Anthropic env vars for other tools |
| `rayo doctor` | Check that everything is ready |
| `rayo update` | Update to the latest version |
| `rayo uninstall` | Clean up configuration and uninstall |

Direct example, checking the price before spending:

```bash
rayo up user/Model-GGUF:Q4_K_M --max-price 0.5 --dry-run
rayo up user/Model-GGUF:Q4_K_M --max-price 0.5
```

## 5b. Images, video and audio (ComfyUI)

```bash
rayo                      # pick "Generate images, video or audio"
rayo comfy --kind video --workflow https://.../my_workflow.json
rayo comfy --kind image --get hf:user/repo/path/model.safetensors=checkpoints
```

Rayo rents a GPU (16 GB for image and audio, 24 GB for video), installs ComfyUI, downloads the models on the GPU
and opens ComfyUI in your browser through the tunnel (`http://127.0.0.1:8188`). Load templates from
Workflow > Browse Templates.

- **Models:** ComfyUI ships none. Pass `--workflow` (file or URL) and Rayo downloads the models that workflow
  declares, or use `--get URL[=folder]` (repeatable). Common folders: `checkpoints`, `diffusion_models`, `vae`,
  `text_encoders`, `loras`.
- **Important:** the download buttons inside ComfyUI save files to your PC, not to the GPU. Use `--get` /
  `--workflow`, or the ComfyUI-Manager installed on the GPU.
- **Results:** `rayo pull` copies generated files to `~/Rayo/resultados`. `rayo down` offers to do it before destroying the GPU.
- **Cost:** video models weigh tens of GB and the download is billed too. It self-destroys after 30 minutes with an
  empty queue (`--idle-min`).
- First version: the Docker image and paths have not been tested on a real GPU. If it fails, check `rayo logs`.

## 6. Saving money

- Start with small models (8B-14B) to test; a 27B at Q4 needs ~20 GB of VRAM.
- `--dry-run` shows the price without creating anything.
- Lower `--ctx` (default 32768) or pick a smaller quantization if there are no cheap offers.
- MoE models: `--cpu-moe` keeps experts in the host RAM so a smaller GPU is enough, at the cost of speed.
- Check the Vast dashboard after `rayo down` to confirm nothing is still running.

## 7. Other providers (SSH mode)

If you rent the GPU elsewhere (RunPod, TensorDock, Hyperstack...), the machine needs an NVIDIA GPU, Docker and
nvidia-container-toolkit:

```bash
rayo up user/Model-GGUF:Q4_K_M --provider ssh --ssh ubuntu@IP:PORT --price 0.34
```

In this mode Rayo does not stop the machine: destroy it in the provider's dashboard.

## 8. Update

```bash
rayo update
```

It is equivalent to `pipx install --force git+https://github.com/Logaric01000001/rayo`. You do not need to clone the repo.

## 9. Uninstall

```bash
rayo down          # if a GPU is active
rayo uninstall
```

`rayo uninstall` removes local state, removes the `vast` provider from `opencode.json` and runs
`pipx uninstall rayo`. Manually, if you used them: Hermes/OpenClaw configuration, your API key and SSH key in the
Vast account, and `pipx uninstall vastai`.

## 10. Troubleshooting

| Symptom | What to do |
|---|---|
| Vast CLI missing | `pipx install vastai`, then `rayo setup` again |
| "No offers" | Raise `--max-price`, lower `--ctx`, use a smaller quantization or `--cpu-moe` |
| Tunnel does not open | Check that `rayo setup` uploaded your SSH key; upload it manually in your Vast account if needed |
| Model does not answer after ~25 min | `rayo logs`. It may be an architecture llama.cpp does not support yet, or an unusual repo; try another quantization or repo |
| OpenCode does not show the model | `rayo connect opencode`, and check `curl http://127.0.0.1:8080/v1/models` |
| Hermes or another agent says the conversation is too long | The server context is too small. Start with `--ctx 65536` or more and run `rayo connect hermes` (it tells Hermes the real context). Meanwhile use `/new` or `/compress` in Hermes |
| OpenCode refuses requests even with an abliterated model | OpenCode adds its own system prompt with refusal rules. Use the `rayo` agent (Tab in OpenCode), which ships a short prompt without them; `rayo connect opencode` creates it |
| Connection dropped | `rayo reconnect` |
| Cost doubts | `rayo status` and the Vast dashboard |

## 11. Security

- The model API is never exposed to the internet: it is only reachable through the SSH tunnel to your `localhost:8080`.
- Vast hosts are third-party machines: do not send secrets, keys or customer data.
- Use a Hugging Face token (`export HF_TOKEN=...`) only if the model requires it.
- You are responsible for how you use the models and for following the law, Vast's terms and each model's license.

## 5c. Connecting other tools (ARTEX, PentAGI, scripts...)

Any tool that accepts an OpenAI-compatible endpoint works. Rayo serves it at `http://127.0.0.1:8080/v1` (any key,
model `vast-model`). To print the variables:

```bash
rayo env                       # export OPENAI_BASE_URL=...  (for your shell)
rayo env --dotenv              # KEY=value format, for a .env file
rayo env --dotenv --base-url-var LLM_BASE_URL --key-var LLM_API_KEY --model-var LLM_MODEL   # with YOUR tool's names
```

If the tool runs in Docker (for example with `docker compose`), `127.0.0.1` inside the container is the container
itself. Use:

```bash
rayo reconnect --bind 172.17.0.1      # also open the tunnel on the Docker bridge (find yours: ip addr show docker0)
rayo env --dotenv --docker            # URL using host.docker.internal
```

and add `extra_hosts: ["host.docker.internal:host-gateway"]` to the service in its `docker-compose.yml`. Avoid
`--bind 0.0.0.0`: it would expose the model to your network with no key.

For **ARTEX** there is a shortcut that writes its `.env` for you (variables taken from its `.env.example`: `ARTEX_LLM_PROVIDER=openai`, `ARTEX_LLM_BASE_URL`, `ARTEX_LLM_MODEL`, `OPENAI_API_KEY` and `ARTEX_LLM_PRIVATE_ENDPOINTS`):

```bash
rayo connect artex path/to/ARTEX     # edits its .env (keeps a .rayo.bak copy) and opens the tunnel on the Docker bridge
docker compose up -d                 # restart ARTEX
```

Rayo does not know each tool's variable names; check your tool's `.env.example` and pass them with `--base-url-var`,
`--key-var` and `--model-var`.
