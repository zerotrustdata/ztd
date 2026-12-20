# Optimizers and learning rates

Use AdamW. The learning rate matters far more than the choice of optimizer, so spend your time there.

## Defaults

These are starting points for the configs in `configs/train/`. Sweep before a long run.

| | SFT | Preference (DPO, SimPO) | GRPO |
| --- | --- | --- | --- |
| Optimizer | `adamw` | `adamw` | `adamw` |
| LR, LoRA | 2e-4 (try 5e-5 to 4e-4) | 5e-6 (try 1e-6 to 2e-5) | 1e-5 (try 3e-6 to 3e-5) |
| LR, full fine-tuning | 2e-5 (try 5e-6 to 5e-5) | 5e-7 (try 1e-7 to 1e-6) | 1e-6 (try 3e-7 to 3e-6) |
| Schedule | cosine | cosine | constant |
| Warmup | 5% of steps | 10% of steps | 20 steps |
| Weight decay | 0 | 0 | 0 |
| Gradient clipping | 1.0 | 1.0 | 1.0 |

Where the numbers come from:

- **SFT.** TRL's default for full fine-tuning is 2e-5. LoRA takes about ten times the full
  fine-tuning rate [1].
- **Preference.** Tülu 3 used 5e-7 for DPO [5]. The SimPO authors searched 3e-7 to 1e-6, and report that
  1e-5 can make a fully fine-tuned model incoherent and that high rates cost it structured output such as
  JSON [6]. Ten times 5e-7 gives 5e-6 for LoRA.
- **GRPO.** DeepSeekMath [7] and DAPO [8] both used 1e-6. TRL's LoRA guide pairs 1e-6 for full
  fine-tuning with 1e-5 for LoRA [2].

The factor of ten is an average over many runs [1], not a law. It was higher, about 15, for runs under 100
steps.

Full fine-tuning does not fit on the 16 GB card for any model in `configs/models.yaml` except
`smollm2-135m`. Qwen3-4B's fp32 weights alone take 16 GB.

## LoRA rank and learning rate

LoRA output is scaled by `alpha / r`. With `alpha` held at 32, the best learning rate moved by less than a
factor of two between rank 4 and rank 512 [1]. So:

- **To change the rank, change `r`, keep `alpha: 32`, and keep the learning rate.**
- Changing `alpha` changes the size of every update, much like changing the learning rate. Change one of
  them, not both.
- At rank 1 the best learning rate is lower [1].

Rank 16 is the default because it fits easily next to a 4-bit E4B model. If training loss stalls above what
you expect, raise the rank: a dataset can hold more than a small adapter can store. GRPO needs less rank than
SFT, since each episode carries so little information [2]. Keep the rank the same across stages, though,
because each stage continues the adapter of the one before and the shapes must match.

Adapters go on every attention and MLP layer. Attention-only LoRA does worse, even at the same number of
parameters [1]. LoRA also falls behind full fine-tuning at large batch sizes [1]; TRL's guide advises an
effective batch below 32 [2].

## The other settings

**Warmup.** Adam's first steps rest on poor estimates of the gradient's scale, and a short warmup keeps them
small. `warmup_steps` below 1 is a share of all steps; 1 or more is a number of steps. The LoRA study used no
warmup at all [1], DPO used 150 steps [4], and DAPO used 20 rollout steps [8]. If the sweep shows no
difference, leave it at the default.

**Schedule.** Cosine ends on small steps, which settles a run with a known length. GRPO gets a constant rate
because it has no natural end: you stop when the eval stops improving.

**Weight decay.** Zero. On LoRA it pulls `A` and `B` toward zero, which means back to the base model. It
is a regularizer to add if held-out loss rises while training loss falls, and fewer steps is the better first
answer to that. This is my reasoning, not a published result.

**Gradient clipping.** 1.0 is a guard against rare bad batches. `grad_norm` in `metrics.jsonl` is the value
before clipping. If its median is above 1, every step is being clipped and the guard has become a second
learning-rate control: raise `max_grad_norm`.

**Precision.** Trainable weights stay in fp32. TRL casts QLoRA adapters to bf16, where a weight near 0.01 can
only change in steps of about 6e-5. Updates at preference and GRPO learning rates would round to nothing.
`keep_trainable_fp32` in `src/common.py` undoes the cast.

**A loss that is not a number stops the run** with exit code 1. The transformers default replaces NaN with the
average of earlier losses in the log, which hides it. The kit turns that off.

## The optimizers

Pick one with `optim: <name>`, or `--set optim=<name>` on the command line. Each is a file in
`configs/optim/`.

| Name | State per trainable weight | Use it when |
| --- | --- | --- |
| `adamw` | 8 bytes | Always, unless a row below applies |
| `adamw_8bit` | about 2 bytes | Full fine-tuning runs out of VRAM |
| `adamw_paged` | 8 bytes, can move to host RAM | Full fine-tuning runs out of VRAM only at peaks |
| `muon` | 4 bytes | You have swept it against `adamw` on your own data and it won |

For LoRA the memory savings are not worth having. Rank 16 on Gemma 4 E4B trains 34.9 million weights:
279 MB of AdamW state, against 70 MB in 8 bits. `adamw_8bit` and `adamw_paged` need bitsandbytes, which is
in the `gpu` extra only.

### Muon

Muon makes each update's directions equally strong, so no single direction dominates. It is defined for 2-D
hidden-layer weights only; the PyTorch docs send biases and embeddings to AdamW.

**In this kit Muon trains LoRA matrices only**, and `src/optim.py` refuses anything else. The models here were
mostly pretrained with Adam-style optimizers, and fully fine-tuning such a model with Muon makes it worse. LoRA
softens that mismatch [9].

Evidence for Muon on LoRA, all from 2026:

- It matched Adam on math and beat it on code and commonsense at low to moderate rank, learned faster early,
  and got worse at high rank [9].
- A second study found the winner depends on the model and the benchmark. Muon's clearest wins were on a model
  that had been pretrained with Muon [10].
- A third tuned both learning rates properly and found the two within 0.008 in loss up to batch size 256 [11].

It is worth trying for SFT at rank 64 or below, and when steps are expensive. It is not worth it for full
fine-tuning, for high ranks, or for preference and GRPO runs, where I found no published evidence either way.

Two things differ from AdamW in practice:

- `adjust_lr_fn: match_rms_adamw` scales each update to about the size an AdamW step would have. That makes
  learning rates comparable, not equal. Sweep them separately.
- The size of a Muon step does not depend on the size of the gradient, so clipping does little. A learning rate
  that is too high will not show up as clipped gradients.

`torch.optim.Muon` treats `A` and `B` as two separate matrices. The papers also test variants that work on the
product `BA`; PyTorch does not ship those.

## Running a sweep

```bash
make sweep
```

This reads `configs/sweep.yaml`: learning rate x warmup x optimizer, starting from `configs/train/sft.yaml`, on
a fixed sample of your training data. Every trial has the same seed, rows and number of steps. The report
goes to `runs/sweep/report.md`, and each trial keeps its full `metrics.jsonl` and console output.

How to read it:

1. Sort by held-out loss, which the report already does. Training loss on a few hundred rows mostly measures
   memorizing.
2. Treat small gaps as ties. To see how big the noise is, add `seed: [42, 43, 44]` to the grid.
3. If the best value sits at the end of its range, the report says so. Widen the range and run again.
4. Between ties, take the lower learning rate. A short sweep favors high rates, because it ends before they do
   harm.
5. Confirm on the real run with `make gate`. Held-out loss only stands in for what you care about.

The sweep covers SFT only. Preference loss does not track quality well enough to rank trials by it, and GRPO
has no loss worth ranking. For those stages, change the learning rate by hand and compare gate results.

## Sources

| # | Source | Date | Read |
| --- | --- | --- | --- |
| 1 | Schulman et al., "LoRA Without Regret", [thinkingmachines.ai/blog/lora](https://thinkingmachines.ai/blog/lora/) | 2025-09-29 | in full |
| 2 | TRL docs, "LoRA Without Regret", v1.20.0 | 2026 | in full |
| 3 | TRL 1.20.0, transformers 5.18.0 and PyTorch 2.14.0 source (defaults, Muon) | 2026 | the parts used |
| 4 | Rafailov et al., "Direct Preference Optimization", [arXiv 2305.18290](https://arxiv.org/abs/2305.18290) | 2023-05 | hyperparameters |
| 5 | Lambert et al., "Tülu 3", [arXiv 2411.15124](https://arxiv.org/abs/2411.15124) | 2024-11 | DPO sections |
| 6 | SimPO README, [github.com/princeton-nlp/SimPO](https://github.com/princeton-nlp/SimPO) | read 2026-12 | in full |
| 7 | Shao et al., "DeepSeekMath", [arXiv 2402.03300](https://arxiv.org/abs/2402.03300) | 2024-02, v3 2024-04 | GRPO settings |
| 8 | Yu et al., "DAPO", [arXiv 2503.14476](https://arxiv.org/abs/2503.14476) | 2025-03 | training settings |
| 9 | Qu et al., "Can Muon Fine-tune Adam-Pretrained Models?", [arXiv 2605.10468](https://arxiv.org/abs/2605.10468) | 2026-05 | results |
| 10 | "Approximate Muon with low-rank adapters", [arXiv 2608.14492](https://arxiv.org/abs/2608.14492) | 2026-08 | results |
| 11 | "Does Muon's Pretraining Advantage Over Adam Survive Fine-Tuning?", [OPT-ML 2026](https://opt-ml.org/papers/2026/paper204.pdf) | 2026 | excerpt only |
