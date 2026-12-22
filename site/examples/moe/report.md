# Mixture-of-Experts vs Quantization for Inference Cost

*How do mixture-of-experts LLMs cut inference cost? Compare with quantization too.*

**Confidence:** medium

## Answer

- Mixture-of-experts cuts per-token inference compute by activating only a routed subset of experts—Mixtral 8x7B uses 13B of 47B parameters—while retaining a large total parameter footprint and communication/serving overheads.
- The two target different bottlenecks and can be combined—QMoE compresses a trillion-parameter MoE—but reported gains are not directly comparable because models, baselines and hardware differ.
- Quantization lowers weight and activation precision, reducing memory footprint and bandwidth demand; GPTQ reports negligible accuracy degradation at 3–4 bits with around 3.25x A100 speedup.

## How sparse routing cuts the arithmetic per token

Mixture-of-experts changes which parameters run for each input. Instead of reusing the whole network for every example, an MoE selects different parameters per example, producing a sparsely activated model with a very large parameter count but constant computational cost ([Switch Transformers](https://arxiv.org/abs/2101.03961)). In a transformer, that selection happens layer by layer. Mixtral 8x7B has eight feed-forward experts in each layer, and a router selects two of them for each token ([Mixtral](https://arxiv.org/abs/2401.04088)). Each token therefore has access to 47B parameters but only 13B active parameters are used during inference ([Mixtral](https://arxiv.org/abs/2401.04088)). The saving is in the work performed for that token: only the routed experts process it. Mixtral’s quality result is what makes the trade notable—it matches or outperforms Llama 2 70B and GPT-3.5 across the evaluated benchmarks despite the much smaller active parameter count ([Mixtral](https://arxiv.org/abs/2401.04088)).

That does not make the model small: the 47B parameters remain part of the model even though only 13B are active per token ([Mixtral](https://arxiv.org/abs/2401.04088)). The routing and serving path also adds costs. More experts improve sample efficiency and pretraining speedup, but with diminishing gains especially after 256 or 512 experts, and more VRAM is needed for inference ([Hugging Face](https://huggingface.co/blog/moe)). Raising the capacity factor improves quality but increases communication costs and activation memory ([Hugging Face](https://huggingface.co/blog/moe)). MoE adoption more generally has been hindered by complexity, communication costs and training instability ([Switch Transformers](https://arxiv.org/abs/2101.03961)). Systems work can change the serving picture: DeepSpeed-MoE reports up to 4.5x faster and 9x cheaper inference than quality-equivalent dense models ([DeepSpeed-MoE](https://arxiv.org/abs/2201.05596)). Those are “up to” results from a particular stack, not a universal MoE speedup.

The evidence is clearer on active compute than on memory bandwidth. It establishes fewer active parameters and a much larger total parameter footprint ([Mixtral](https://arxiv.org/abs/2401.04088), [QMoE](https://huggingface.co/papers/2310.16795)); it does not directly quantify MoE’s inference memory-bandwidth savings or its communication cost. That matters because quantization attacks those bytes directly.

## What quantization changes

Quantization reduces the precision of a model’s weights and activations ([NVIDIA](https://developer.nvidia.com/blog/mastering-llm-techniques-inference-optimization/)). Lower precision lowers the memory footprint, so a larger model can fit on the same hardware, and it moves more parameters over the same bandwidth, which can accelerate bandwidth-limited models ([NVIDIA](https://developer.nvidia.com/blog/mastering-llm-techniques-inference-optimization/)). This is a different lever from routing. LLM execution is frequently memory-bandwidth bound, particularly on the weights ([NVIDIA](https://developer.nvidia.com/blog/mastering-llm-techniques-inference-optimization/)), so reducing bytes per parameter can raise throughput even when the arithmetic is unchanged.

GPTQ illustrates the weight-only version. It reduces a 175-billion-parameter GPT model’s weights to 3 or 4 bits per weight with negligible accuracy degradation relative to the uncompressed baseline ([GPTQ](https://arxiv.org/abs/2210.17323)). It reports end-to-end inference speedups over FP16 of around 3.25x on NVIDIA A100 and around 4.5x on NVIDIA A6000 ([GPTQ](https://arxiv.org/abs/2210.17323)). The GPU dependence is part of the result. AWQ, a hardware-friendly low-bit weight-only method, protects only 1% salient weights identified from activation distributions; its TinyChat runtime delivers more than 3x speedup over the Hugging Face FP16 implementation on both desktop and mobile GPUs ([AWQ](https://arxiv.org/abs/2306.00978)). Different quantization methods and kernels therefore produce different deployment outcomes.

Quantization also applies beyond weights. With large context windows, KV-cache activations become the dominant contributor to memory consumption during inference ([KVQuant](https://arxiv.org/abs/2401.18079)). KVQuant reports less than 0.1 perplexity degradation with 3-bit KV-cache quantization on Wikitext-2 and C4 ([KVQuant](https://arxiv.org/abs/2401.18079)). KIVI, a tuning-free 2-bit KV-cache method, reduces peak memory by 2.6x including model weight, enables up to 4x larger batch size, and brings 2.35x to 3.47x throughput on a real LLM inference workload ([KIVI](https://arxiv.org/abs/2402.02750)). At the systems end, existing INT4 methods can suffer 20% to 90% runtime overhead when dequantizing weights or partial sums on GPUs, which limits large-batch cloud serving; QServe reports reducing the dollar cost of LLM serving by 3x ([QServe](https://arxiv.org/abs/2405.04532)). Low precision alone is not a throughput guarantee.

## Comparing the two on deployment dimensions

| Dimension | MoE | Quantization |
|---|---|---|
| Primary saving | Arithmetic per token: Mixtral activates 13B of 47B parameters ([Mixtral](https://arxiv.org/abs/2401.04088)) | Precision of weights and activations, so bytes stored and moved fall ([NVIDIA](https://developer.nvidia.com/blog/mastering-llm-techniques-inference-optimization/)) |
| Memory | Total expert set remains; more experts need more VRAM ([Hugging Face](https://huggingface.co/blog/moe)) | Shrinks weights and KV cache; KIVI reports 2.6x less peak memory ([KIVI](https://arxiv.org/abs/2402.02750)) |
| Reported speed or cost | Up to 4.5x faster and 9x cheaper than quality-equivalent dense ([DeepSpeed-MoE](https://arxiv.org/abs/2201.05596)) | GPTQ ~3.25x on A100 and ~4.5x on A6000 vs FP16 ([GPTQ](https://arxiv.org/abs/2210.17323)); QServe 3x lower serving dollar cost ([QServe](https://arxiv.org/abs/2405.04532)) |
| Quality evidence | Mixtral matches or outperforms Llama 2 70B and GPT-3.5 on evaluated benchmarks ([Mixtral](https://arxiv.org/abs/2401.04088)) | GPTQ negligible degradation at 3–4 bits ([GPTQ](https://arxiv.org/abs/2210.17323)); QMoE minor loss at 0.8 bits ([QMoE](https://huggingface.co/papers/2310.16795)) |
| Main deployment risk | Communication, complexity, capacity-factor activation memory, total VRAM ([Switch Transformers](https://arxiv.org/abs/2101.03961), [Hugging Face](https://huggingface.co/blog/moe)) | Dequantization overhead and kernel/hardware dependence ([QServe](https://arxiv.org/abs/2405.04532)) |

The comparison is not a ranking. DeepSpeed-MoE’s speed and cost figures compare an MoE with a quality-equivalent dense model ([DeepSpeed-MoE](https://arxiv.org/abs/2201.05596)); GPTQ’s compare a quantized model with the same model in FP16 ([GPTQ](https://arxiv.org/abs/2210.17323)); QMoE’s compare a compressed MoE with uncompressed execution ([QMoE](https://huggingface.co/papers/2310.16795)). Different baselines, models and GPU sets mean a 4.5x MoE result and a 4.5x quantization result are not the same measurement. No finding here is a controlled head-to-head of an MoE and a quantized equivalent on the same hardware, batch size, context and quality metric, so the evidence does not support a universal “MoE is faster” or “quantization is better” conclusion.

## Combining them

The mechanisms are combinable because they act on different costs. QMoE compresses SwitchTransformer-c2048, a 1.6-trillion-parameter MoE that requires 3.2TB of accelerator memory to run efficiently, to less than 160GB at 0.8 bits per parameter with minor accuracy loss ([QMoE](https://huggingface.co/papers/2310.16795)). The compressed model executes on 4x NVIDIA A6000 or 8x NVIDIA 3090 GPUs at less than 5% runtime overhead relative to ideal uncompressed inference ([QMoE](https://huggingface.co/papers/2310.16795)). Mixtral’s routing reduces the work per token ([Mixtral](https://arxiv.org/abs/2401.04088)); QMoE’s compression reduces the bytes stored and moved for the full expert set ([QMoE](https://huggingface.co/papers/2310.16795)). The combination is what makes a trillion-parameter MoE fit affordable hardware, not evidence that either technique dominates the other.

## Limits

The unresolved comparison is a same-hardware, same-batch, same-context benchmark that reports latency, throughput, memory and dollar cost for an MoE, its quantized version and a dense quantized baseline at matched quality. The findings also leave MoE’s communication and memory-bandwidth costs unquantified, and the hardware evidence is specific to DeepSpeed, GPTQ, AWQ, QServe and QMoE rather than a current cross-platform survey. Those gaps qualify any deployment choice; they do not show that either approach fails.

## Citations (11)

1. [\[2101.03961\] Switch Transformers: Scaling to Trillion Parameter Models with Simple and Efficient Sparsity](https://arxiv.org/abs/2101.03961) — arxiv.org
2. [\[2201.05596\] DeepSpeed-MoE: Advancing Mixture-of-Experts Inference and Training to Power Next-Generation AI Scale](https://arxiv.org/abs/2201.05596) — arxiv.org
3. [\[2210.17323\] GPTQ: Accurate Post-Training Quantization for Generative Pre-trained Transformers](https://arxiv.org/abs/2210.17323) — arxiv.org
4. [\[2306.00978\] AWQ: Activation-aware Weight Quantization for LLM Compression and Acceleration](https://arxiv.org/abs/2306.00978) — arxiv.org
5. [\[2401.04088\] Mixtral of Experts](https://arxiv.org/abs/2401.04088) — arxiv.org
6. [\[2401.18079\] KVQuant: Towards 10 Million Context Length LLM Inference with KV Cache Quantization](https://arxiv.org/abs/2401.18079) — arxiv.org
7. [\[2402.02750\] KIVI: A Tuning-Free Asymmetric 2bit Quantization for KV Cache](https://arxiv.org/abs/2402.02750) — arxiv.org
8. [\[2405.04532\] QServe: W4A8KV4 Quantization and System Co-design for Efficient LLM Serving](https://arxiv.org/abs/2405.04532) — arxiv.org
9. [Mastering LLM Techniques: Inference Optimization | NVIDIA Technical Blog](https://developer.nvidia.com/blog/mastering-llm-techniques-inference-optimization/) — developer.nvidia.com
10. [Mixture of Experts Explained](https://huggingface.co/blog/moe) — huggingface.co
11. [Paper page - QMoE: Practical Sub-1-Bit Compression of Trillion-Parameter Models](https://huggingface.co/papers/2310.16795) — huggingface.co


**Model:** deepseek/deepseek-v4.1-flash-1017 via openrouter.ai
