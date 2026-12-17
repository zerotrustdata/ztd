#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Nebius AI Cloud GPU flywheel runner for ZTD LoRA/SMPO training, sweeps, and GGUF merges.
#
# Runs scripts/lora.py in pure BF16 (--no-4bit) on a Nebius H100 (80 GB) or L40S (48 GB) VM
# (~3-5 min per 640-pair Gemma-4 E4B SMPO run vs ~40 min QLoRA on a 16 GB local GPU),
# merges + quantizes via scripts/lora_merge.py (supporting --imatrix and --soup),
# pulls the adapter, training_summary.json, and Q4_K_M GGUF back locally, and optionally
# stops the Nebius VM on exit (--auto-stop) to avoid idle credit burn.
#
# Environment / saved state (.ztd/nebius-gpu-vm.env):
#   NEBIUS_GPU_HOST       SSH host or IPv4 of the Nebius GPU VM
#   NEBIUS_GPU_USER       SSH user (default: ubuntu)
#   NEBIUS_SSH_KEY        Optional SSH private key path
#   NEBIUS_REMOTE_ROOT    Remote workspace root (default: /workspace/ztd-train)
#   NEBIUS_INSTANCE_ID    Optional Nebius compute instance ID (for --auto-stop / stop)
#   NEBIUS_PROJECT_ID     Nebius AI Cloud project ID (for provision)
#   NEBIUS_SUBNET_ID      Nebius AI Cloud subnet ID (for provision)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENV_FILE="${REPO_ROOT}/.ztd/nebius-gpu-vm.env"

load_env_file() {
  local f="$1"
  [[ -f "${f}" ]] || return 0
  local line key val
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line%$'\r'}"
    [[ -z "${line}" || "${line}" =~ ^[[:space:]]*# ]] && continue
    [[ "${line}" =~ ^([A-Za-z_][A-Za-z0-9_]*)=(.*)$ ]] || die "malformed line in ${f}"
    key="${BASH_REMATCH[1]}"
    val="${BASH_REMATCH[2]}"
    if [[ "${val}" =~ ^\"(.*)\"$ || "${val}" =~ ^\'(.*)\'$ ]]; then
      val="${BASH_REMATCH[1]}"
    fi
    if [[ -z "${!key+x}" ]]; then
      export "${key}=${val}"
    fi
  done < "${f}"
}

validate_safe_name() {
  local label="$1" val="$2"
  [[ "${val}" =~ ^[A-Za-z0-9._-]+$ && "${val}" != *".."* ]] || die "${label} must match ^[A-Za-z0-9._-]+$ without '..' (got: ${val})"
}

load_env_file "${REPO_ROOT}/.env.external"
load_env_file "${HOME}/.env.external"
load_env_file "${ENV_FILE}"

NEBIUS_GPU_HOST="${NEBIUS_GPU_HOST:-}"
NEBIUS_GPU_USER="${NEBIUS_GPU_USER:-ubuntu}"
NEBIUS_SSH_KEY="${NEBIUS_SSH_KEY:-}"
NEBIUS_REMOTE_ROOT="${NEBIUS_REMOTE_ROOT:-/workspace/ztd-train}"
NEBIUS_INSTANCE_ID="${NEBIUS_INSTANCE_ID:-}"
NEBIUS_PROJECT_ID="${NEBIUS_PROJECT_ID:-}"
if [[ -z "${NEBIUS_PROJECT_ID}" ]] && command -v nebius >/dev/null 2>&1; then
  NEBIUS_PROJECT_ID="$(nebius config get parent-id 2>/dev/null || true)"
fi
NEBIUS_SUBNET_ID="${NEBIUS_SUBNET_ID:-}"
NEBIUS_SA_KEY_FILE="${NEBIUS_SA_KEY_FILE:-}"
NEBIUS_S3_BUCKET="${NEBIUS_S3_BUCKET:-}"
NEBIUS_S3_REGION="${NEBIUS_S3_REGION:-us-central1}"
NEBIUS_S3_ENDPOINT="${NEBIUS_S3_ENDPOINT:-https://storage.${NEBIUS_S3_REGION}.nebius.cloud}"

usage() {
  cat <<'EOF'
Usage: scripts/nebius-gpu-flywheel.sh <command> [options]

Commands:
  auth-check  Verify Nebius credentials loaded from .env.external / .ztd/nebius-gpu-vm.env and nebius CLI status
  provision   Print or execute a `nebius compute instance create` command for an H100/L40S VM
  setup       Bootstrap uv, llama.cpp (quantize + convert_hf_to_gguf), scripts, and base model on the VM
  train       Validate dataset locally, run pure-BF16 LoRA/SMPO + GGUF merge on VM, pull artifacts back
  sweep       Run a multi-cell CSV grid back-to-back on the warm VM and summarize training_summary.json
  status      Show GPU utilization, VRAM, disk space, and active training logs on the VM
  stop        Stop the Nebius VM immediately via `nebius compute instance stop`

Global env (auto-loaded from ./.env.external, ~/.env.external, and .ztd/nebius-gpu-vm.env):
  NEBIUS_GPU_HOST, NEBIUS_GPU_USER (ubuntu), NEBIUS_SSH_KEY, NEBIUS_REMOTE_ROOT (/workspace/ztd-train),
  NEBIUS_INSTANCE_ID, NEBIUS_PROJECT_ID, NEBIUS_SUBNET_ID, NEBIUS_SA_KEY_FILE,
  NEBIUS_CLOUD_SERVICE_ACCOUNT, NEBIUS_CLOUD_ACCESS_KEY, NEBIUS_CLOUD_SECRET_KEY,
  NEBIUS_S3_BUCKET, NEBIUS_S3_REGION (us-central1), HF_TOKEN

Run `scripts/nebius-gpu-flywheel.sh <command> --help` for per-command flags.
EOF
}

die() {
  echo "error: $*" >&2
  exit 1
}

require_host() {
  [[ -n "${NEBIUS_GPU_HOST}" ]] || die "NEBIUS_GPU_HOST is required (pass --host <ip> or set in .ztd/nebius-gpu-vm.env)"
}

ssh_args() {
  local -n _out="$1"
  _out=(-o StrictHostKeyChecking=accept-new -o ServerAliveInterval=30 -o ServerAliveCountMax=6)
  if [[ -n "${NEBIUS_SSH_KEY}" ]]; then
    _out+=(-i "${NEBIUS_SSH_KEY}")
  fi
}

rssh() {
  local args=()
  ssh_args args
  # shellcheck disable=SC2029
  ssh "${args[@]}" "${NEBIUS_GPU_USER}@${NEBIUS_GPU_HOST}" "$@"
}

rscp_to() {
  local src="$1" dst="$2"
  local args=()
  ssh_args args
  scp "${args[@]}" "${src}" "${NEBIUS_GPU_USER}@${NEBIUS_GPU_HOST}:${dst}"
}

rscp_from() {
  local src="$1" dst="$2"
  local args=()
  ssh_args args
  scp -r "${args[@]}" "${NEBIUS_GPU_USER}@${NEBIUS_GPU_HOST}:${src}" "${dst}"
}

stop_instance() {
  local id="${1:-${NEBIUS_INSTANCE_ID}}"
  [[ -n "${id}" ]] || die "NEBIUS_INSTANCE_ID is required to stop the VM (pass --instance-id <id>)"
  command -v nebius >/dev/null 2>&1 || die "nebius CLI not found on PATH; stop instance ${id} from the Nebius Console"
  echo "Stopping Nebius compute instance ${id}..."
  nebius compute instance stop --id "${id}"
}

cmd_auth_check() {
  yn() { [[ -n "${1:-}" ]] && echo "set" || echo "missing"; }
  echo "Env files checked: ${REPO_ROOT}/.env.external, ${HOME}/.env.external, ${ENV_FILE}"
  echo "  HF_TOKEN:                     $(yn "${HF_TOKEN:-}")"
  echo "  NEBIUS_TOKEN_FACTOR_API_KEY:  $(yn "${NEBIUS_TOKEN_FACTOR_API_KEY:-}")"
  echo "  NEBIUS_CLOUD_SERVICE_ACCOUNT: $(yn "${NEBIUS_CLOUD_SERVICE_ACCOUNT:-}")"
  echo "  NEBIUS_CLOUD_ACCESS_KEY (S3): $(yn "${NEBIUS_CLOUD_ACCESS_KEY:-}")"
  echo "  NEBIUS_CLOUD_SECRET_KEY (S3): $(yn "${NEBIUS_CLOUD_SECRET_KEY:-}")"
  echo "  NEBIUS_SA_KEY_FILE (IAM):     $(yn "${NEBIUS_SA_KEY_FILE:-}")"
  echo "  NEBIUS_PROJECT_ID:            $(yn "${NEBIUS_PROJECT_ID:-}")"
  echo "  NEBIUS_SUBNET_ID:             $(yn "${NEBIUS_SUBNET_ID:-}")"
  echo "  NEBIUS_GPU_HOST:              $(yn "${NEBIUS_GPU_HOST:-}")"
  echo "  NEBIUS_INSTANCE_ID:           $(yn "${NEBIUS_INSTANCE_ID:-}")"
  echo "  NEBIUS_S3_BUCKET:             $(yn "${NEBIUS_S3_BUCKET:-}") (endpoint=${NEBIUS_S3_ENDPOINT})"
  if command -v nebius >/dev/null 2>&1; then
    echo "  nebius CLI:                   installed ($(command -v nebius))"
  else
    echo "  nebius CLI:                   not installed (install: curl -sSL https://storage.eu-north1.nebius.cloud/cli/install.sh | bash)"
  fi
  if [[ -z "${NEBIUS_SA_KEY_FILE:-}" && ! -d "${HOME}/.nebius" ]]; then
    echo ""
    echo "Note: NEBIUS_CLOUD_ACCESS_KEY/SECRET_KEY authenticate Nebius Object Storage (S3)."
    echo "For compute VM provisioning/auto-stop via nebius CLI, run 'nebius profile create'"
    echo "(or set NEBIUS_SA_KEY_FILE to a Nebius service-account authorized-key JSON)."
  fi
}

cmd_provision() {
  local gpu="rtx6000" name="ztd-flywheel-gpu" disk_gb="160" preemptible="false" execute="false" ssh_pub="${HOME}/.ssh/id_ed25519.pub"
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --gpu) gpu="$2"; shift 2 ;;
      --name) name="$2"; shift 2 ;;
      --disk-gb) disk_gb="$2"; shift 2 ;;
      --preemptible) preemptible="true"; shift ;;
      --project-id) NEBIUS_PROJECT_ID="$2"; shift 2 ;;
      --subnet-id) NEBIUS_SUBNET_ID="$2"; shift 2 ;;
      --ssh-pub) ssh_pub="$2"; shift 2 ;;
      --execute) execute="true"; shift ;;
      -h|--help)
        cat <<'EOF'
Usage: scripts/nebius-gpu-flywheel.sh provision [options]
  --gpu PLATFORM         rtx6000 (default, 96GB), h200 (141GB), b200 (180GB), h100 (80GB), or l40s (48GB)
  --name NAME            Instance name (default: ztd-flywheel-gpu)
  --disk-gb GB           Boot/work NVMe disk size in GB (default: 160)
  --preemptible          Use preemptible billing (~60% cheaper; safe for 3-5 min SMPO runs)
  --project-id ID        Nebius project ID (auto-detected from nebius profile or NEBIUS_PROJECT_ID)
  --subnet-id ID         Nebius VPC subnet ID (or NEBIUS_SUBNET_ID)
  --ssh-pub PATH         Public SSH key path for cloud-init (default: ~/.ssh/id_ed25519.pub)
  --execute              Actually create the disk + VM via `nebius` CLI (default: dry-run print)
EOF
        return 0 ;;
      *) die "unknown provision option: $1" ;;
    esac
  done

  local platform preset
  case "${gpu}" in
    rtx6000) platform="gpu-rtx6000";  preset="1gpu-24vcpu-218gb" ;;
    h200)    platform="gpu-h200-sxm"; preset="1gpu-16vcpu-200gb" ;;
    b200)    platform="gpu-b200-sxm"; preset="1gpu-20vcpu-224gb" ;;
    h100)    platform="gpu-h100-sxm"; preset="1gpu-16vcpu-200gb" ;;
    l40s)    platform="gpu-l40s-a";   preset="1gpu-8vcpu-32gb" ;;
    *) die "unsupported --gpu ${gpu} (use rtx6000, h200, b200, h100, or l40s)" ;;
  esac

  local proj="${NEBIUS_PROJECT_ID:-<NEBIUS_PROJECT_ID>}"
  local subnet="${NEBIUS_SUBNET_ID:-<NEBIUS_SUBNET_ID>}"
  local preempt_flag=""
  if [[ "${preemptible}" == "true" ]]; then
    preempt_flag=$'\n  --preemptible-on-preemption=STOP \\'
  fi

  cat <<EOF
# Step 1: Create NVMe boot disk (Ubuntu 24.04 + CUDA 12)
nebius compute disk create \\
  --parent-id "${proj}" \\
  --name "${name}-boot" \\
  --size-gibibytes "${disk_gb}" \\
  --type NETWORK_SSD \\
  --source-image-family-image-family ubuntu24.04-cuda12

# Step 2: Create ${gpu^^} GPU instance (${platform} / ${preset})
nebius compute instance create \\
  --parent-id "${proj}" \\
  --name "${name}" \\
  --resources-platform "${platform}" \\
  --resources-preset "${preset}" \\${preempt_flag}
  --boot-disk-attach-mode READ_WRITE \\
  --boot-disk-existing-disk-id "<BOOT_DISK_ID>" \\
  --network-interfaces "[{\"name\":\"eth0\",\"subnet_id\":\"${subnet}\",\"ip_address\":{},\"public_ip_address\":{}}]" \\
  --cloud-init-user-data "#cloud-config\nusers:\n  - name: ${NEBIUS_GPU_USER}\n    sudo: ALL=(ALL) NOPASSWD:ALL\n    ssh_authorized_keys:\n      - $(cat "${ssh_pub}" 2>/dev/null || echo '<SSH_PUB_KEY>')"

# Step 3: Save connection details locally (gitignored under .ztd/)
mkdir -p "${REPO_ROOT}/.ztd"
cat > "${ENV_FILE}" <<'ENVEOF'
NEBIUS_GPU_HOST=<PUBLIC_IPV4>
NEBIUS_GPU_USER=${NEBIUS_GPU_USER}
NEBIUS_INSTANCE_ID=<INSTANCE_ID>
NEBIUS_REMOTE_ROOT=${NEBIUS_REMOTE_ROOT}
ENVEOF
EOF

  if [[ "${execute}" == "true" ]]; then
    command -v nebius >/dev/null 2>&1 || die "nebius CLI not found on PATH; install from https://docs.nebius.com/cli/install"
    [[ -n "${NEBIUS_PROJECT_ID}" && -n "${NEBIUS_SUBNET_ID}" ]] || die "--project-id and --subnet-id are required with --execute"
    [[ -f "${ssh_pub}" ]] || die "SSH public key not found: ${ssh_pub}"
    local pub_content
    pub_content="$(cat "${ssh_pub}")"
    echo "Creating boot disk ${name}-boot (${disk_gb} GiB)..."
    local disk_id
    disk_id="$(nebius compute disk create \
      --parent-id "${NEBIUS_PROJECT_ID}" \
      --name "${name}-boot" \
      --size-gibibytes "${disk_gb}" \
      --type NETWORK_SSD \
      --source-image-family-image-family ubuntu24.04-cuda12 \
      --format json | python3 -c 'import json,sys; print(json.load(sys.stdin)["metadata"]["id"])')"
    echo "Created disk: ${disk_id}"
    local cloud_init
    cloud_init="$(printf '#cloud-config\nusers:\n  - name: %s\n    sudo: ALL=(ALL) NOPASSWD:ALL\n    ssh_authorized_keys:\n      - %s\n' "${NEBIUS_GPU_USER}" "${pub_content}")"
    local extra=()
    if [[ "${preemptible}" == "true" ]]; then
      extra+=(--preemptible-on-preemption=STOP)
    fi
    echo "Creating instance ${name} (${platform}/${preset})..."
    local inst_json inst_id pub_ip
    inst_json="$(nebius compute instance create \
      --parent-id "${NEBIUS_PROJECT_ID}" \
      --name "${name}" \
      --resources-platform "${platform}" \
      --resources-preset "${preset}" \
      "${extra[@]}" \
      --boot-disk-attach-mode READ_WRITE \
      --boot-disk-existing-disk-id "${disk_id}" \
      --network-interfaces "[{\"name\":\"eth0\",\"subnet_id\":\"${NEBIUS_SUBNET_ID}\",\"ip_address\":{},\"public_ip_address\":{}}]" \
      --cloud-init-user-data "${cloud_init}" \
      --format json)"
    inst_id="$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["metadata"]["id"])' "${inst_json}")"
    pub_ip="$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); print(d.get("status",{}).get("network_interfaces",[{}])[0].get("public_ip_address",{}).get("address","").split("/")[0])' "${inst_json}")"
    mkdir -p "${REPO_ROOT}/.ztd"
    (
      umask 077
      cat > "${ENV_FILE}" <<ENVEOF
NEBIUS_GPU_HOST=${pub_ip}
NEBIUS_GPU_USER=${NEBIUS_GPU_USER}
NEBIUS_INSTANCE_ID=${inst_id}
NEBIUS_REMOTE_ROOT=${NEBIUS_REMOTE_ROOT}
ENVEOF
    )
    chmod 600 "${ENV_FILE}"
    echo "Saved ${ENV_FILE} (instance=${inst_id}, host=${pub_ip})"
  fi
}

cmd_setup() {
  local hf_model="google/gemma-4-E4B-it" base_name="gemma-4-E4B-it" imatrix_local="" llamacpp_ref="master"
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --host) NEBIUS_GPU_HOST="$2"; shift 2 ;;
      --user) NEBIUS_GPU_USER="$2"; shift 2 ;;
      --ssh-key) NEBIUS_SSH_KEY="$2"; shift 2 ;;
      --hf-model) hf_model="$2"; shift 2 ;;
      --base-name) base_name="$2"; shift 2 ;;
      --imatrix) imatrix_local="$2"; shift 2 ;;
      --llamacpp-ref) llamacpp_ref="$2"; shift 2 ;;
      -h|--help)
        cat <<'EOF'
Usage: scripts/nebius-gpu-flywheel.sh setup [options]
  --host HOST            VM SSH host/IP (or NEBIUS_GPU_HOST)
  --user USER            SSH user (default: ubuntu)
  --ssh-key PATH         SSH private key path
  --hf-model REPO        Hugging Face model ID to cache (default: google/gemma-4-E4B-it; pass "" to skip)
  --base-name NAME       Directory name under <remote>/bases/ (default: gemma-4-E4B-it)
  --imatrix PATH         Optional local imatrix GGUF file to upload to <remote>/imatrix.gguf
  --llamacpp-ref REF     llama.cpp git ref to build (default: master)
EOF
        return 0 ;;
      *) die "unknown setup option: $1" ;;
    esac
  done

  require_host
  validate_safe_name "--base-name" "${base_name}"
  echo "Bootstrapping ${NEBIUS_GPU_USER}@${NEBIUS_GPU_HOST}:${NEBIUS_REMOTE_ROOT}..."
  rssh bash -s -- "${NEBIUS_REMOTE_ROOT}" <<'MKDIR_EOF'
set -euo pipefail
mkdir -p "$1"/{scripts,data,bases,adapters,work,out,logs}
MKDIR_EOF

  echo "Syncing scripts/lora.py, scripts/gcg.py, scripts/lora_merge.py..."
  rscp_to "${REPO_ROOT}/scripts/lora.py" "${NEBIUS_REMOTE_ROOT}/scripts/lora.py"
  rscp_to "${REPO_ROOT}/scripts/gcg.py" "${NEBIUS_REMOTE_ROOT}/scripts/gcg.py"
  rscp_to "${REPO_ROOT}/scripts/lora_merge.py" "${NEBIUS_REMOTE_ROOT}/scripts/lora_merge.py"

  if [[ -n "${imatrix_local}" ]]; then
    [[ -f "${imatrix_local}" ]] || die "imatrix file not found: ${imatrix_local}"
    echo "Uploading imatrix ${imatrix_local}..."
    rscp_to "${imatrix_local}" "${NEBIUS_REMOTE_ROOT}/imatrix.gguf"
  fi

  # Pass HF_TOKEN via stdin rather than remote process argv to avoid ps exposure.
  {
    printf '%s\n' "${HF_TOKEN:-}"
    cat <<'REMOTE_EOF'
set -euo pipefail
ROOT="$1"
LREF="$2"
HF_MODEL="$3"
BASE_NAME="$4"
IFS= read -r TOKEN || true

nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader

if ! command -v uv >/dev/null 2>&1; then
  curl -LsSf https://astral.sh/uv/install.sh | sh
fi
export PATH="${HOME}/.local/bin:${PATH}"

if [[ ! -x "${ROOT}/llama.cpp/build/bin/llama-quantize" ]]; then
  sudo apt-get update -qq
  sudo apt-get install -y -qq cmake ninja-build build-essential git libcurl4-openssl-dev >/dev/null
  if [[ ! -d "${ROOT}/llama.cpp" ]]; then
    git clone --depth 1 --branch "${LREF}" https://github.com/ggml-org/llama.cpp.git "${ROOT}/llama.cpp"
  fi
  cmake -S "${ROOT}/llama.cpp" -B "${ROOT}/llama.cpp/build" -G Ninja -DGGML_CUDA=ON -DLLAMA_BUILD_TESTS=OFF
  cmake --build "${ROOT}/llama.cpp/build" --target llama-quantize llama-server -j
fi

if [[ -n "${HF_MODEL}" && ! -f "${ROOT}/bases/${BASE_NAME}/config.json" ]]; then
  echo "Downloading HF base ${HF_MODEL} -> ${ROOT}/bases/${BASE_NAME}..."
  if [[ -n "${TOKEN}" ]]; then
    export HF_TOKEN="${TOKEN}"
  fi
  uv run --with huggingface_hub python3 -c "
import sys
from huggingface_hub import snapshot_download
snapshot_download(repo_id=sys.argv[1], local_dir=sys.argv[2])
" "${HF_MODEL}" "${ROOT}/bases/${BASE_NAME}"
fi

echo "Setup complete on $(hostname)."
REMOTE_EOF
  } | rssh bash -s -- "${NEBIUS_REMOTE_ROOT}" "${llamacpp_ref}" "${hf_model}" "${base_name}"
}

cmd_train() {
  local tag="" data="" base_name="gemma-4-E4B-it" objective="smpo"
  local epochs="1" rank="16" lr="6.0e-5" max_length="6144" grad_accum="8"
  local lora_targets="mlp" enable_thinking="on" seed="42"
  local smpo_beta="1.0" smpo_margin="0.80" smpo_loss="smooth_lower_bound"
  local smpo_sft_ratio="0.25" smpo_ref="none" smpo_tw="1.0"
  local ignore_weights="true" quantization="Q4_K_M"
  local gemma4_q6k="true" use_imatrix="auto"
  local skip_check="false" skip_merge="false" auto_stop="false"
  local out_dir=""
  local -a holdout_suites=("prompt-injection-resilience" "web-injection-resilience")
  local -a extra_soups=()

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --host) NEBIUS_GPU_HOST="$2"; shift 2 ;;
      --user) NEBIUS_GPU_USER="$2"; shift 2 ;;
      --ssh-key) NEBIUS_SSH_KEY="$2"; shift 2 ;;
      --instance-id) NEBIUS_INSTANCE_ID="$2"; shift 2 ;;
      --tag) tag="$2"; shift 2 ;;
      --data) data="$2"; shift 2 ;;
      --base-name) base_name="$2"; shift 2 ;;
      --objective) objective="$2"; shift 2 ;;
      --epochs) epochs="$2"; shift 2 ;;
      --rank) rank="$2"; shift 2 ;;
      --lr|--learning-rate) lr="$2"; shift 2 ;;
      --max-length) max_length="$2"; shift 2 ;;
      --grad-accum) grad_accum="$2"; shift 2 ;;
      --lora-targets) lora_targets="$2"; shift 2 ;;
      --enable-thinking) enable_thinking="$2"; shift 2 ;;
      --seed) seed="$2"; shift 2 ;;
      --smpo-beta) smpo_beta="$2"; shift 2 ;;
      --smpo-target-margin) smpo_margin="$2"; shift 2 ;;
      --smpo-loss-type) smpo_loss="$2"; shift 2 ;;
      --smpo-sft-ratio) smpo_sft_ratio="$2"; shift 2 ;;
      --smpo-reference) smpo_ref="$2"; shift 2 ;;
      --smpo-thought-weight) smpo_tw="$2"; shift 2 ;;
      --keep-pair-weights) ignore_weights="false"; shift ;;
      --quantization) quantization="$2"; shift 2 ;;
      --no-gemma4-q6k) gemma4_q6k="false"; shift ;;
      --imatrix) use_imatrix="$2"; shift 2 ;;
      --soup) extra_soups+=("$2"); shift 2 ;;
      --holdout-suite) holdout_suites+=("$2"); shift 2 ;;
      --skip-check) skip_check="true"; shift ;;
      --skip-merge) skip_merge="true"; shift ;;
      --out-dir) out_dir="$2"; shift 2 ;;
      --auto-stop) auto_stop="true"; shift ;;
      -h|--help)
        cat <<'EOF'
Usage: scripts/nebius-gpu-flywheel.sh train --tag <TAG> --data <FILE.jsonl> [options]
  --tag TAG                    Run tag (names remote adapter, GGUF, and local output dir)
  --data PATH                  Local curated smpo.jsonl or conversations.jsonl
  --base-name NAME             Remote base directory under <remote>/bases/ (default: gemma-4-E4B-it)
  --objective smpo|sft         Training objective (default: smpo)
  --epochs N                   Epochs (default: 1)
  --rank R                     LoRA rank (default: 16)
  --lr RATE                    Learning rate (default: 6.0e-5)
  --max-length TOKENS          Max sequence tokens (default: 6144)
  --grad-accum N               Grad accumulation steps (default: 8)
  --lora-targets mlp|all|attn  Target modules (default: mlp)
  --smpo-loss-type TYPE        smooth_lower_bound|sigmoid|hinge|ipo (default: smooth_lower_bound)
  --smpo-target-margin M       Target margin (default: 0.80)
  --smpo-sft-ratio R           Auxiliary chosen SFT ratio (default: 0.25)
  --smpo-reference none|base   Reference mode (default: none)
  --smpo-thought-weight W      Thinking token weight (default: 1.0)
  --keep-pair-weights          Honor per-pair weight column (default: ignore pair weights)
  --quantization TYPE          GGUF quant type (default: Q4_K_M)
  --no-gemma4-q6k              Disable Gemma-4 q6_k embedding/attention tensor overrides
  --imatrix auto|none|PATH     Remote imatrix path (default: auto -> <remote>/imatrix.gguf if present)
  --soup WEIGHT=REMOTE_ADAPTER Repeatable additional adapter to soup alongside 1.0=<trained>
  --skip-check                 Skip local `ztd eval jobs check` preflight
  --skip-merge                 Train adapter only (skip GGUF merge/quantize)
  --out-dir DIR                Local output directory (default: ./datasets/nebius-runs/<TAG>)
  --auto-stop                  Stop Nebius VM on script exit (credit-burn protection)
EOF
        return 0 ;;
      *) die "unknown train option: $1" ;;
    esac
  done

  require_host
  [[ -n "${tag}" ]] || die "--tag is required"
  [[ -n "${data}" && -f "${data}" ]] || die "--data file not found: ${data}"
  out_dir="${out_dir:-${REPO_ROOT}/datasets/nebius-runs/${tag}}"
  mkdir -p "${out_dir}"

  if [[ "${auto_stop}" == "true" ]]; then
    trap 'stop_instance "${NEBIUS_INSTANCE_ID}" || true' EXIT
  fi

  if [[ "${skip_check}" != "true" && -x "${REPO_ROOT}/ztd" ]]; then
    echo "Running local preflight: ./ztd eval jobs check..."
    local check_args=(--allow-simulated-tools --thinking-hygiene --max-thinking-chars 1500)
    local hs
    for hs in "${holdout_suites[@]}"; do
      check_args+=(--holdout-suite "${hs}")
    done
    "${REPO_ROOT}/ztd" eval jobs check "${data}" "${check_args[@]}"
  fi

  validate_safe_name "--tag" "${tag}"
  validate_safe_name "--base-name" "${base_name}"

  local local_sha
  local_sha="$(sha256sum "${data}" | awk '{print $1}')"
  echo "Uploading ${data} (SHA256 ${local_sha}) -> ${NEBIUS_GPU_HOST}..."
  rscp_to "${data}" "${NEBIUS_REMOTE_ROOT}/data/${tag}.jsonl"
  local remote_sha
  remote_sha="$(rssh bash -s -- "${NEBIUS_REMOTE_ROOT}/data/${tag}.jsonl" <<< 'sha256sum "$1" | awk "{print \$1}"')"
  [[ "${local_sha}" == "${remote_sha}" ]] || die "SHA256 mismatch after upload (${local_sha} vs ${remote_sha})"

  # Sync latest trainer/merger scripts before every run (including gcg.py imported by lora.py).
  rscp_to "${REPO_ROOT}/scripts/lora.py" "${NEBIUS_REMOTE_ROOT}/scripts/lora.py"
  rscp_to "${REPO_ROOT}/scripts/gcg.py" "${NEBIUS_REMOTE_ROOT}/scripts/gcg.py"
  rscp_to "${REPO_ROOT}/scripts/lora_merge.py" "${NEBIUS_REMOTE_ROOT}/scripts/lora_merge.py"

  local soup_serialized=""
  if (( ${#extra_soups[@]} > 0 )); then
    soup_serialized="$(IFS=','; echo "${extra_soups[*]}")"
  fi

  echo "Running pure-BF16 training (+ GGUF merge) on ${NEBIUS_GPU_HOST}..."
  rssh bash -s -- \
    "${NEBIUS_REMOTE_ROOT}" "${tag}" "${base_name}" "${objective}" \
    "${epochs}" "${rank}" "${lr}" "${max_length}" "${grad_accum}" \
    "${lora_targets}" "${enable_thinking}" "${seed}" \
    "${smpo_beta}" "${smpo_margin}" "${smpo_loss}" "${smpo_sft_ratio}" \
    "${smpo_ref}" "${smpo_tw}" "${ignore_weights}" \
    "${skip_merge}" "${quantization}" "${gemma4_q6k}" "${use_imatrix}" "${soup_serialized}" <<'REMOTE_EOF'
set -euo pipefail
export PATH="${HOME}/.local/bin:${PATH}"
export PYTHONUNBUFFERED=1

ROOT="$1"; TAG="$2"; BASE_NAME="$3"; OBJECTIVE="$4"
EPOCHS="$5"; RANK="$6"; LR="$7"; MAX_LEN="$8"; GRAD_ACCUM="$9"
TARGETS="${10}"; THINKING="${11}"; SEED="${12}"
SMPO_BETA="${13}"; SMPO_MARGIN="${14}"; SMPO_LOSS="${15}"; SMPO_SFT="${16}"
SMPO_REF="${17}"; SMPO_TW="${18}"; IGNORE_W="${19}"
SKIP_MERGE="${20}"; QUANT="${21}"; GEMMA4_Q6K="${22}"; USE_IMATRIX="${23}"; EXTRA_SOUPS="${24}"

VRAM_MB="$(nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits | head -n1 | tr -d ' ')"
GC_MODE="auto"
if [[ "${VRAM_MB}" -ge 70000 ]]; then
  GC_MODE="off"
fi
echo "GPU VRAM=${VRAM_MB} MiB -> pure BF16 (--no-4bit), gradient-checkpointing=${GC_MODE}"

ADAPTER_DIR="${ROOT}/adapters/${TAG}/adapter"
rm -rf "${ADAPTER_DIR}"
mkdir -p "$(dirname "${ADAPTER_DIR}")"

TRAIN_ARGS=(
  --model "${ROOT}/bases/${BASE_NAME}"
  --no-4bit
  --data "${ROOT}/data/${TAG}.jsonl"
  --output-dir "${ADAPTER_DIR}"
  --objective "${OBJECTIVE}"
  --epochs "${EPOCHS}"
  --rank "${RANK}"
  --learning-rate "${LR}"
  --max-length "${MAX_LEN}"
  --grad-accum "${GRAD_ACCUM}"
  --gradient-checkpointing "${GC_MODE}"
  --lora-targets "${TARGETS}"
  --enable-thinking "${THINKING}"
  --seed "${SEED}"
)
if [[ "${OBJECTIVE}" == "smpo" ]]; then
  TRAIN_ARGS+=(
    --smpo-beta "${SMPO_BETA}"
    --smpo-target-margin "${SMPO_MARGIN}"
    --smpo-loss-type "${SMPO_LOSS}"
    --smpo-sft-ratio "${SMPO_SFT}"
    --smpo-reference "${SMPO_REF}"
    --smpo-thought-weight "${SMPO_TW}"
  )
  if [[ "${IGNORE_W}" == "true" ]]; then
    TRAIN_ARGS+=(--smpo-ignore-pair-weights)
  fi
fi

t0=$(date +%s)
uv run --script "${ROOT}/scripts/lora.py" "${TRAIN_ARGS[@]}" 2>&1 | tee "${ROOT}/logs/${TAG}.train.log"
t1=$(date +%s)
echo "TRAIN_COMPLETE_SEC=$((t1 - t0))"

if [[ "${SKIP_MERGE}" != "true" ]]; then
  WORK_DIR="${ROOT}/work/${TAG}"
  OUT_GGUF="${ROOT}/out/gemma4-e4b-zero-trust-${TAG}-${QUANT}.gguf"
  rm -rf "${WORK_DIR}"
  mkdir -p "${WORK_DIR}" "${ROOT}/out"

  MERGE_ARGS=(
    --base-weights "${ROOT}/bases/${BASE_NAME}"
    --output "${OUT_GGUF}"
    --quantization "${QUANT}"
    --work-dir "${WORK_DIR}"
    --convert-script "${ROOT}/llama.cpp/convert_hf_to_gguf.py"
    --quantize-bin "${ROOT}/llama.cpp/build/bin/llama-quantize"
  )
  if [[ -n "${EXTRA_SOUPS}" ]]; then
    MERGE_ARGS+=(--soup "1.0=${ADAPTER_DIR}")
    IFS=',' read -r -a SOUP_ARR <<< "${EXTRA_SOUPS}"
    for sp in "${SOUP_ARR[@]}"; do
      MERGE_ARGS+=(--soup "${sp}")
    done
  else
    MERGE_ARGS+=(--adapter "${ADAPTER_DIR}")
  fi

  if [[ "${USE_IMATRIX}" == "auto" && -f "${ROOT}/imatrix.gguf" ]]; then
    MERGE_ARGS+=(--imatrix "${ROOT}/imatrix.gguf")
  elif [[ "${USE_IMATRIX}" != "auto" && "${USE_IMATRIX}" != "none" ]]; then
    MERGE_ARGS+=(--imatrix "${USE_IMATRIX}")
  fi

  if [[ "${GEMMA4_Q6K}" == "true" ]]; then
    MERGE_ARGS+=(
      --token-embedding-type q6_k
      --tensor-type 'per_layer_token_embd\.weight=q6_k'
      --tensor-type 'attn_q\.weight=q6_k'
      --tensor-type 'attn_k\.weight=q6_k'
      --tensor-type 'attn_v\.weight=q6_k'
      --tensor-type 'attn_output\.weight=q6_k'
    )
  fi

  m0=$(date +%s)
  uv run --script "${ROOT}/scripts/lora_merge.py" "${MERGE_ARGS[@]}" 2>&1 | tee "${ROOT}/logs/${TAG}.merge.log"
  m1=$(date +%s)
  echo "MERGE_COMPLETE_SEC=$((m1 - m0))"
  sha256sum "${OUT_GGUF}"
  rm -rf "${WORK_DIR}"
fi
REMOTE_EOF

  echo "Pulling adapter, training_summary.json, and logs -> ${out_dir}..."
  rscp_from "${NEBIUS_REMOTE_ROOT}/adapters/${tag}/adapter" "${out_dir}/"
  rscp_from "${NEBIUS_REMOTE_ROOT}/logs/${tag}.train.log" "${out_dir}/"
  if [[ "${skip_merge}" != "true" ]]; then
    local gguf_name="gemma4-e4b-zero-trust-${tag}-${quantization}.gguf"
    if [[ -n "${NEBIUS_S3_BUCKET}" && -n "${NEBIUS_CLOUD_ACCESS_KEY:-}" && -n "${NEBIUS_CLOUD_SECRET_KEY:-}" ]]; then
      echo "Uploading ${gguf_name} to Nebius Object Storage s3://${NEBIUS_S3_BUCKET}/ztd-models/${gguf_name}..."
      # Pass S3 credentials via stdin rather than remote process argv.
      printf '%s\n%s\n' "${NEBIUS_CLOUD_ACCESS_KEY}" "${NEBIUS_CLOUD_SECRET_KEY}" | \
        rssh bash -s -- "${NEBIUS_REMOTE_ROOT}/out/${gguf_name}" "${NEBIUS_S3_BUCKET}" "ztd-models/${gguf_name}" "${NEBIUS_S3_ENDPOINT}" "${NEBIUS_S3_REGION}" <<'S3_EOF'
set -euo pipefail
export PATH="${HOME}/.local/bin:${PATH}"
FILE="$1"; BUCKET="$2"; KEY="$3"; ENDPOINT="$4"; REGION="$5"
IFS= read -r AWS_ACCESS_KEY_ID
IFS= read -r AWS_SECRET_ACCESS_KEY
export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_DEFAULT_REGION="${REGION}"
uv run --with boto3 python3 -c "
import sys, boto3
s3 = boto3.client('s3', endpoint_url=sys.argv[4], region_name=sys.argv[5])
s3.upload_file(sys.argv[1], sys.argv[2], sys.argv[3])
print('S3_UPLOAD_OK:', f's3://{sys.argv[2]}/{sys.argv[3]}')
" "${FILE}" "${BUCKET}" "${KEY}" "${ENDPOINT}" "${REGION}"
S3_EOF
    fi
    rscp_from "${NEBIUS_REMOTE_ROOT}/out/${gguf_name}" "${out_dir}/${gguf_name}"
    sha256sum "${out_dir}/${gguf_name}"
  fi
  echo "Done! Local artifacts in ${out_dir}"
}

cmd_sweep() {
  local grid_csv="" data="" base_name="gemma-4-E4B-it" auto_stop="false" out_root="${REPO_ROOT}/datasets/nebius-runs"
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --host) NEBIUS_GPU_HOST="$2"; shift 2 ;;
      --user) NEBIUS_GPU_USER="$2"; shift 2 ;;
      --ssh-key) NEBIUS_SSH_KEY="$2"; shift 2 ;;
      --instance-id) NEBIUS_INSTANCE_ID="$2"; shift 2 ;;
      --grid) grid_csv="$2"; shift 2 ;;
      --data) data="$2"; shift 2 ;;
      --base-name) base_name="$2"; shift 2 ;;
      --out-root) out_root="$2"; shift 2 ;;
      --auto-stop) auto_stop="true"; shift ;;
      -h|--help)
        cat <<'EOF'
Usage: scripts/nebius-gpu-flywheel.sh sweep --grid <grid.csv> --data <smpo.jsonl> [options]

CSV header (columns in order):
  tag,lr,margin,sft_ratio,epochs,rank,targets
Example row:
  fw2-lr2e5,2.0e-5,0.55,0.15,1,16,mlp
EOF
        return 0 ;;
      *) die "unknown sweep option: $1" ;;
    esac
  done

  require_host
  [[ -n "${grid_csv}" && -f "${grid_csv}" ]] || die "--grid CSV not found: ${grid_csv}"
  [[ -n "${data}" && -f "${data}" ]] || die "--data file not found: ${data}"

  if [[ "${auto_stop}" == "true" ]]; then
    trap 'stop_instance "${NEBIUS_INSTANCE_ID}" || true' EXIT
  fi

  local -a tags=()
  while IFS=, read -r tag lr margin sft epochs rank targets || [[ -n "${tag}" ]]; do
    tag="${tag%$'\r'}"
    targets="${targets%$'\r'}"
    [[ -z "${tag}" || "${tag}" == "tag" || "${tag}" == \#* ]] && continue
    validate_safe_name "CSV tag" "${tag}"
    tags+=("${tag}")
    echo "================================================================"
    echo "SWEEP CELL: ${tag} (lr=${lr}, m=${margin}, sft=${sft}, E=${epochs}, r=${rank}, targets=${targets})"
    echo "================================================================"
    cmd_train \
      --tag "${tag}" --data "${data}" --base-name "${base_name}" \
      --lr "${lr}" --smpo-target-margin "${margin}" --smpo-sft-ratio "${sft}" \
      --epochs "${epochs}" --rank "${rank}" --lora-targets "${targets}" \
      --out-dir "${out_root}/${tag}"
  done < "${grid_csv}"

  echo ""
  echo "=== SWEEP SUMMARY ==="
  python3 - "${out_root}" "${tags[@]}" <<'PYEOF'
import json, os, sys
root, tags = sys.argv[1], sys.argv[2:]
print(f"{'Tag':24s} | {'Steps':5s} | {'OOM':3s} | {'FinalLoss':9s} | {'MarginP50':9s} | {'LastAcc':7s}")
print("-" * 72)
for t in tags:
    p = os.path.join(root, t, "adapter", "training_summary.json")
    if not os.path.exists(p):
        print(f"{t:24s} | missing training_summary.json")
        continue
    with open(p, encoding="utf-8") as fh:
        d = json.load(fh)
    hist = d.get("history") or []
    last = hist[-1] if hist else {}
    mq = d.get("last_epoch_margin") or d.get("last_epoch_margin_quantiles") or {}
    loss_val = last.get("loss")
    loss_str = f"{loss_val:9.4f}" if isinstance(loss_val, (int, float)) else "      n/a"
    print(f"{t:24s} | {len(hist):5d} | {d.get('oom_pairs', 0):3d} | {loss_str} | {mq.get('p50', 0.0):+9.4f} | {last.get('acc', 0.0):7.2f}")
PYEOF
}

cmd_status() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --host) NEBIUS_GPU_HOST="$2"; shift 2 ;;
      --user) NEBIUS_GPU_USER="$2"; shift 2 ;;
      --ssh-key) NEBIUS_SSH_KEY="$2"; shift 2 ;;
      -h|--help) echo "Usage: scripts/nebius-gpu-flywheel.sh status [--host HOST]"; return 0 ;;
      *) die "unknown status option: $1" ;;
    esac
  done
  require_host
  rssh bash -s -- "${NEBIUS_REMOTE_ROOT}" <<'STATUS_EOF'
set -euo pipefail
nvidia-smi --query-gpu=name,utilization.gpu,memory.used,memory.total --format=csv,noheader
df -h "$1"
ls -lt "$1/logs" 2>/dev/null | head -n 8 || true
STATUS_EOF
}

cmd_stop() {
  local id="${NEBIUS_INSTANCE_ID}"
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --instance-id) id="$2"; shift 2 ;;
      -h|--help) echo "Usage: scripts/nebius-gpu-flywheel.sh stop [--instance-id ID]"; return 0 ;;
      *) die "unknown stop option: $1" ;;
    esac
  done
  stop_instance "${id}"
}

main() {
  [[ $# -ge 1 ]] || { usage; exit 2; }
  local cmd="$1"; shift
  case "${cmd}" in
    auth-check) cmd_auth_check "$@" ;;
    provision)  cmd_provision "$@" ;;
    setup)     cmd_setup "$@" ;;
    train)     cmd_train "$@" ;;
    sweep)     cmd_sweep "$@" ;;
    status)    cmd_status "$@" ;;
    stop)      cmd_stop "$@" ;;
    -h|--help) usage ;;
    *) die "unknown command: ${cmd} (run --help)" ;;
  esac
}

main "$@"
