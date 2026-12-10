# Rayo

Run **any GGUF model** on a cheap rented GPU ([Vast.ai](https://vast.ai)) and plug it into
[OpenCode](https://opencode.ai) with a single command. No manual SSH, no config editing,
and you pay only while the GPU exists.

```bash
rayo up someuser/Some-Model-GGUF:Q4_K_M --ctx 32768 --max-price 0.8
# ... use `opencode`, pick "GPU Vast" with /models ...
rayo down
```

## Go binary (preview)

Rayo is being moved to Go: one static binary, no Python or pipx, instant start, and it talks to the Vast API
directly (no `vastai` CLI). It has the same commands as the Python version (wizard, setup, doctor, search, up,
comfy, pull, status, logs, down, history, connect, run, update, uninstall).

```bash
cd go && go build -o ~/.local/bin/rayo-go .     # needs Go 1.21+
rayo-go --version
```

When a release is published you can also run `go/install.sh`. Until it is validated on real hardware, the Python
version below stays the supported one.

## Quick start (3 steps, no experience needed)

```bash
pipx install git+https://github.com/Logaric01000001/rayo   # 1. install
rayo setup                                              # 2. one-time guided setup (Vast API key + SSH key)
rayo                                                    # 3. answer a few questions; Rayo does the rest
```

Running `rayo` with no arguments starts a wizard: search a model by name, pick a size, pick your coding agent,
see the price, confirm. `rayo doctor` tells you in plain words what is missing. `rayo search <words>` finds GGUF models.
When you are done: `rayo down`.

Full guide (install, update, uninstall, troubleshooting): [docs/GUIDE.md](docs/GUIDE.md) | [docs/GUIA.md](docs/GUIA.md) (Spanish)

## What `rayo up` does

1. Reads the GGUF size from Hugging Face and estimates the VRAM you need (model + context).
2. Finds the cheapest Vast.ai offer that fits (1, 2 or 4 GPUs) under your max price.
3. Creates the instance with a recent llama.cpp server and downloads the model directly.
4. Opens an SSH tunnel to `localhost:8080` (the API is never exposed to the internet).
5. Writes a `vast` provider into `~/.config/opencode/opencode.json`. The model id is always
   the same, so switching models needs no reconfiguration.

## Install

```bash
pipx install git+https://github.com/Logaric01000001/rayo
vastai set api-key YOUR_VAST_API_KEY
# upload your SSH public key at https://cloud.vast.ai/manage-keys/
```

Requirements: Python 3.9+, `ssh`, a Vast.ai account with credit.

## Providers

| Provider | How | Auto-destroy on idle |
|---|---|---|
| `vast` (default) | Fully automatic: finds the cheapest offer that fits, creates and destroys it | Yes (`--idle-min`, default 20) |
| `ssh` | Any machine with an NVIDIA GPU + Docker + nvidia-container-toolkit you can SSH into (RunPod, TensorDock, Hyperstack, Lambda, Salad VMs, your own server). You rent/destroy it in the provider's panel | No: run `rayo down` and shut the machine off |

```bash
rayo up someuser/Some-Model-GGUF:Q4_K_M --provider ssh --ssh ubuntu@1.2.3.4:2222 --price 0.34
```

Native automatic providers (RunPod, Salad, TensorDock...) are planned; see Roadmap.

## Saving money

- `rayo up ... --dry-run` shows the cheapest offer and price without creating anything.
- Vast instances destroy themselves after `--idle-min` minutes without requests (and if the model never loads).
- `--cpu-moe` keeps MoE experts in the host's RAM so a much cheaper, smaller GPU is enough (slower per token).
- Pick a smaller quant or `--ctx` to fit a cheaper GPU.

## Images, video and audio

`rayo comfy` (or pick it in the wizard) rents a GPU, installs ComfyUI, downloads the models of any workflow you
give it and opens ComfyUI in your browser. Results come back with `rayo pull`. See the guide for details.
This mode is new and untested on real GPUs.

## Clients (coding agents)

Rayo exposes the model on `localhost:8080` through both the OpenAI API (`/v1/chat/completions`) and the
Anthropic Messages API (`/v1/messages`, served by llama.cpp), so most agents work:

| Client | How |
|---|---|
| OpenCode | `rayo up ... --client opencode` (default) or `rayo connect opencode` writes `opencode.json` |
| Hermes Agent | `rayo connect hermes` runs `hermes config set model.provider custom ...` |
| OpenClaw | `rayo connect openclaw` adds a `rayo` custom provider via `openclaw config set` |
| Claude Code | `rayo run claude` launches it with `ANTHROPIC_BASE_URL` pointing at the GPU |
| Aider | `rayo run aider` |
| Anything else | `rayo run -- <command>` (sets OpenAI + Anthropic env vars) or `eval "$(rayo env)"` |

You can configure several at once: `rayo up <model> --client opencode,hermes,openclaw`.
Tool calling quality depends on the model; abliterated/small models may be weaker at agentic edits.

## Commands

| Command | Description |
|---|---|
| `rayo up <hf-repo>[:quant]` | Rent a GPU, load the model, open the tunnel, configure OpenCode |
| `rayo status` | Instance state, elapsed time and money spent so far |
| `rayo logs` | Last lines of the server log (useful if the model fails to load) |
| `rayo connect <client>` | Configure OpenCode / Hermes / OpenClaw for the active GPU |
| `rayo run <client or -- cmd>` | Launch Claude Code, Aider or any command pointed at the GPU |
| `rayo env` | Print OpenAI + Anthropic env vars |
| `rayo reconnect` | Reopen the SSH tunnel |
| `rayo update` / `rayo uninstall` | Update or remove Rayo |
| `rayo down` | Close the tunnel and **destroy** the instance (stops billing) |

Options for `up`: `--ctx` (default 32768), `--max-price` USD/h (default 1.0),
`--vram GB` to override the estimate, `--unverified` to include cheaper unverified hosts.
Set `HF_TOKEN` for gated models.

## Notes and limits

- GGUF only (llama.cpp). Safetensors/vLLM is not supported yet.
- Very new architectures need llama.cpp support; if loading fails, check `rayo logs`.
- The VRAM estimate is approximate. If it is tight, lower `--ctx` or pick a smaller quant.
- Idle auto-destroy only exists for the `vast` provider and has not been verified on real hosts. Always check `rayo status` / your provider panel.
- Vast.ai hosts are third-party machines: don't send secrets or customer data to them.
- You are responsible for how you use the models and for following the laws and the terms
  of Vast.ai and of each model's license.

## Roadmap

- Native providers: RunPod, Salad, TensorDock
- vLLM backend for safetensors models
- Persistent model cache between sessions
- Web UI

Status: early (0.1.0), validated in one end-to-end run (Vast.ai + llama.cpp + OpenCode); idle auto-destroy and other providers are still untested. Issues and PRs welcome.

## License

MIT
