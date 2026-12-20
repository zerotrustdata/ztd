# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.

# Run from this directory. PY can point at any interpreter that has the locked packages.
PY ?= .venv/bin/python

# CUDA-only packages that the CPU render server never imports. Leaving them out saves several GB.
RENDER_SKIP := flashinfer-python llvmlite numba nvidia-cuda-cccl nvidia-cuda-crt nvidia-cuda-nvcc \
  nvidia-cuda-nvrtc nvidia-cuda-runtime nvidia-cudnn-frontend nvidia-cutlass-dsl \
  nvidia-cutlass-dsl-libs-base nvidia-cutlass-dsl-libs-core nvidia-cutlass-dsl-libs-cu12 \
  nvidia-cutlass-dsl-libs-cu13 nvidia-ml-py nvidia-nvvm tilelang tokenspeed-mla tokenspeed-triton \
  torch-c-dlpack-ext torchcodec triton nccl-extensions nccl4py pynvvideocodec cuda-bindings \
  cuda-core instanttensor

.PHONY: setup-cpu setup-gpu test test-fast golden mask sweep smoke gate

setup-cpu:  ## CPU box: tests, parity checks, smoke runs
	uv sync --locked --extra cpu --extra render $(addprefix --no-install-package ,$(RENDER_SKIP))

setup-gpu:  ## GPU box (Linux or WSL2): everything
	uv sync --locked --extra gpu

test:  ## all tests, including parity against a real vLLM server
	$(PY) -m pytest -q

test-fast:  ## leaves out the tests that start vLLM; not enough before a training run
	$(PY) -m pytest -q -m "not serving"

golden:  ## rewrite the golden token files; review the diff
	$(PY) -m pytest -q tests/tokenization/test_golden.py --update-golden

mask:  ## make mask MODEL=qwen3-4b DATA=path/to/rows.jsonl ROW=0
	$(PY) -m scripts.show_mask --model $(MODEL) --data $(DATA) --row $(or $(ROW),0)

sweep:  ## learning rate x warmup x optimizer on a small subset; make sweep SWEEP=other.yaml
	$(PY) -m scripts.sweep --config $(or $(SWEEP),configs/sweep.yaml)

smoke:  ## SFT, then preference, then GRPO: 20 steps each on 50 toy rows, each stage starting from the last
	rm -rf runs/smoke
	$(PY) -m scripts.toy_data
	$(PY) -m src.sft --config configs/train/smoke-sft.yaml
	$(PY) -m src.pref --config configs/train/smoke-pref.yaml
	$(PY) -m src.grpo --config configs/train/smoke-grpo.yaml

gate:  ## run the Phase-0 eval gate: make gate RUN=runs/pref [GATE=configs/gate.yaml] [BASELINE=base]
	$(PY) -m eval.gate --config $(or $(GATE),configs/gate.yaml) --run $(or $(RUN),runs/pref) $(if $(BASELINE),--baseline $(BASELINE),)
