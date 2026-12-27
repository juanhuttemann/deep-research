# Mixture-of-Experts Inference Cost and Quantization

*How Do Mixture-of-Experts LLMs Cut Inference Cost?*

**Confidence:** medium

**Read as:**

- Asked of the plan: **compare with quantization too**

## Answer

- MoE LLMs cut per-token compute by routing each token through a top-k subset of experts, letting them store many parameters while keeping a fixed compute budget per token.
- Serving optimizations can reduce memory and latency through expert caching/prefetching, offloading, pruning and sparse speculative skipping, though batching activates over 50% to nearly 100% of experts and cache misses can dominate.
- Quantization cuts memory by allocating expert-wise mixed bit-widths and can accelerate inference with minimal accuracy degradation, a memory-side lever distinct from sparse routing's per-token compute saving.

## Routing sets a per-token compute budget

A mixture-of-experts Transformer adds routers that selectively activate experts inside its layers [Sparse Models](http://arxiv.org/abs/2602.08621v1). That selective activation is the source of the compute saving, especially in models with very large parameter counts [Sparse Models](http://arxiv.org/abs/2602.08621v1), and the architecture remains competitive in quality [Sparse Models](http://arxiv.org/abs/2602.08621v1). Sparse MoE can therefore scale parameter capacity while holding a fixed compute budget per token [Smoothing top-k](http://arxiv.org/abs/2610.11575v3). The routing decision is made independently for each token [ProMoE](https://arxiv.org/html/2410.22134v1), and traditional MoE training fixes the top-k choice [Smoothing top-k](http://arxiv.org/abs/2610.11575v3). A token’s expert-layer work is the selected subset; the rest of the expert pool is not executed for that token. The pool still has to be stored: MoE LLMs carry substantial memory overhead from massive expert parameters [GEMQ](https://proceedings.mlr.press/v306/deng26t.html). That split—sparse activation, large resident footprint—frames the other levers.

## The serving bill is set by expert footprint and movement

Per-token sparsity does not survive batching unchanged. When several tokens are processed together, as in a prompt or a batch of requests, a larger portion of experts is activated: over 50% to nearly 100%, depending on the number of tokens [ProMoE](https://arxiv.org/html/2410.22134v1). A batch therefore touches a broad expert working set even though each token uses few experts. Serving cost then depends heavily on where those experts reside and how quickly missing ones can be brought in.

Caching frequently accessed expert parameters in GPU memory has been proposed to minimize offloading cost [ProMoE](https://arxiv.org/html/2410.22134v1). The weakness is reactivity: a miss is handled only when the expert is accessed, so computation waits while the expert is loaded [ProMoE](https://arxiv.org/html/2410.22134v1). With 50% of experts cached in deepseek-moe, loading missing experts occupied over 60% of total inference time [ProMoE](https://arxiv.org/html/2410.22134v1). ProMoE instead prefetches experts into the GPU cache from prediction results and coordinates that prefetching with inference [ProMoE](https://arxiv.org/html/2410.22134v1). MoE-Infinity is an offloading system for personal machines with limited GPU memory [MoE-Infinity](https://arxiv.org/html/2401.14361v3); its sparsity-aware expert cache accounts for the sparse activation patterns of individual requests [MoE-Infinity](https://arxiv.org/html/2401.14361v3).

## Pruning, skipping and speculation reduce the executed path

Compression can reduce the stored expert set rather than just move it. FlexMoE converts a pretrained MoE into a multi-budget family of smaller deployable subnetworks by post-training expert pruning [FlexMoE](http://arxiv.org/abs/2606.27866v2). On Qwen2-57B-A14B it retains ~99.8% of base performance while pruning 50% of routed-expert parameters, even without recovery fine-tuning [FlexMoE](http://arxiv.org/abs/2606.27866v2), and the pruned subnetworks deliver memory reduction and end-to-end throughput gains, with runtime budget switching enabled by kernel co-design [FlexMoE](http://arxiv.org/abs/2606.27866v2). RIVET reduces decode work through self-speculative decoding: it builds training-free sparse draft paths by skipping low-impact FFN layers, assigning per-layer expert budgets from router statistics, and selecting active experts from router scores [RIVET](http://arxiv.org/abs/2612.01990v1). It reports up to 1.55× speedup over vanilla MoE autoregressive decoding and retains a larger fraction of its batch-one speedup as batch size increases [RIVET](http://arxiv.org/abs/2612.01990v1). On MoE diffusion LLMs, Dynamic Expert Sharing reports over 55% fewer unique expert activations, up to 38% lower latency, and 99% of vanilla accuracy [DES](http://arxiv.org/abs/2602.00879v2).

## Quantization cuts bits, not participation

Quantization acts on precision. MoE LLMs’ memory overhead comes from massive expert parameters [GEMQ](https://proceedings.mlr.press/v306/deng26t.html), and mixed-precision quantization mitigates that cost by allocating expert-wise bit-widths according to importance, approaching the accuracy-memory Pareto frontier and enabling extreme low-bit quantization [GEMQ](https://proceedings.mlr.press/v306/deng26t.html). GEMQ uses a global linear-programming formulation that captures model-wide expert importance from quantization-error analysis, plus router fine-tuning to adapt routing to quantized experts [GEMQ](https://proceedings.mlr.press/v306/deng26t.html). Its experiments report significantly reduced memory and faster inference with minimal accuracy degradation [GEMQ](https://proceedings.mlr.press/v306/deng26t.html). The routing adaptation matters because existing layer-wise methods overlook router shifts caused by quantization, leading to suboptimal allocation and routing [GEMQ](https://proceedings.mlr.press/v306/deng26t.html).

Quantization therefore lowers the cost of storing a weight and can speed up its use; sparse routing reduces how many experts a token visits. The two need not be alternatives. FORGE’s procedural weight generation is agnostic to the bit width at which weights are stored, so it can compose with quantization [FORGE](http://arxiv.org/abs/2610.16890v1); it estimates higher throughput and lower per-user decode latency at short context, while its downstream accuracy falls below a model fine-tuned without the layer replacement, with the replacement ratio controlling that trade-off [FORGE](http://arxiv.org/abs/2610.16890v1). MoQAE applies the MoE idea in the opposite direction: it treats bit-width configurations as experts and routes tokens to a configuration for long-context KV-cache quantization [MoQAE](http://arxiv.org/abs/2506.07533v1). It reports better efficiency and effectiveness than KV-cache quantization baselines [MoQAE](http://arxiv.org/abs/2506.07533v1), but its subject is the KV cache rather than expert weights, so it does not size expert-level quantization against routing.

| Lever | What it targets | Main effect | Reported result | Scope or caveat |
|---|---|---|---|---|
| Sparse routing | expert selection per token | lower activated compute | fixed compute budget with large parameter capacity [Smoothing top-k](http://arxiv.org/abs/2610.11575v3) | batching activates over 50% to nearly 100% of experts [ProMoE](https://arxiv.org/html/2410.22134v1) |
| Expert caching, prefetching, offloading | where experts reside | less loading latency; lower GPU-memory need | ProMoE prefetch; MoE-Infinity offload [ProMoE](https://arxiv.org/html/2410.22134v1) [MoE-Infinity](https://arxiv.org/html/2401.14361v3) | reactive misses can dominate: 50% cache still leaves >60% of inference time in loading [ProMoE](https://arxiv.org/html/2410.22134v1) |
| Expert pruning, layer skipping, speculative drafts | stored experts or executed steps | less memory and work | FlexMoE 50% pruned, ~99.8%; RIVET up to 1.55× [FlexMoE](http://arxiv.org/abs/2606.27866v2) [RIVET](http://arxiv.org/abs/2612.01990v1) | FlexMoE result is on Qwen2-57B-A14B; RIVET is decoding-focused |
| Expert-level mixed-precision quantization | bits per expert weight | less weight memory; possible speedup | GEMQ reports memory and speed gains [GEMQ](https://proceedings.mlr.press/v306/deng26t.html) | router shift must be handled [GEMQ](https://proceedings.mlr.press/v306/deng26t.html) |

A same-model, same-hardware head-to-head comparison of routing, caching, pruning and expert-level quantization at a common accuracy target is not established by these findings, so a quantitative ranking is open. GEMQ’s memory and speed benefits are reported qualitatively in the retrieved account, leaving its advantage over serving optimizations unsized. MoQAE’s evidence concerns KV-cache quantization, not expert-weight quantization. The monetary reading of “inference cost” also remains open: the findings give no dollar or energy cost per token. A benchmark on one model and GPU at a fixed accuracy target would settle the ranking; pricing or energy measurements would settle the monetary question.

**Fact-check:** 33 supported

## Citations (10)

1. [\[2506.07533v1\] MoQAE: Mixed-Precision Quantization for Long-Context LLM Inference via Mixture of Quantization-Aware Experts](http://arxiv.org/abs/2506.07533v1) — arxiv.org
2. [\[2602.00879v2\] Dynamic Expert Sharing: Decoupling Memory from Parallelism in Mixture-of-Experts Diffusion LLMs](http://arxiv.org/abs/2602.00879v2) — arxiv.org
3. [\[2602.08621v1\] Sparse Models, Sparse Safety: Unsafe Routes in Mixture-of-Experts LLMs](http://arxiv.org/abs/2602.08621v1) — arxiv.org
4. [\[2606.27866v2\] FlexMoE: Learning One-for-All Multi-Budget Expert Pruning for Flexible MoE Deployment](http://arxiv.org/abs/2606.27866v2) — arxiv.org
5. [\[2610.11575v3\] Smoothing the Top-k Exposure Boundary for Sparse Mixture-of-Experts](http://arxiv.org/abs/2610.11575v3) — arxiv.org
6. [\[2610.16890v1\] FORGE: Procedural Weight Generation for Sparse MoE Inference](http://arxiv.org/abs/2610.16890v1) — arxiv.org
7. [\[2612.01990v1\] RIVET: Router-Informed, Verifier-Guided Expert Tailoring for MoE Self-Speculative Decoding](http://arxiv.org/abs/2612.01990v1) — arxiv.org
8. [MoE-Infinity: Efficient MoE Inference on Personal Machines with Sparsity-Aware Expert Cache](https://arxiv.org/html/2401.14361v3) — arxiv.org
9. [ProMoE: Fast MoE-based LLM Serving using Proactive Caching](https://arxiv.org/html/2410.22134v1) — arxiv.org
10. [GEMQ: Global Expert-Level Mixed-Precision Quantization for MoE LLMs](https://proceedings.mlr.press/v306/deng26t.html) — proceedings.mlr.press


**Model:** deepseek/deepseek-v4.1-flash-1017 via openrouter.ai

